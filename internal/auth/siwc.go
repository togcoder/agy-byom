package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"agy-byom/internal/filelock"
)

const (
	DefaultSIWCIssuer      = "https://auth.openai.com"
	DefaultSIWCResourceURL = "https://api.openai.com/v1"
	SIWCSharingScope       = "chatgpt.tokens.use.direct"
	clockSkew              = 5 * time.Minute
)

// storeLockTimeout bounds waiting for a peer process (CLI vs gateway) that
// holds the accounts-store file lock, e.g. mid store write. On timeout
// callers get an error and never proceed unlocked. A var so tests can
// shorten the wait.
var storeLockTimeout = 30 * time.Second

var siwcGrantErrors = map[string]bool{
	"invalid_grant":             true,
	"invalid_refresh_token":     true,
	"token_expired":             true,
	"refresh_token_expired":     true,
	"refresh_token_reused":      true,
	"refresh_token_invalidated": true,
}

var siwcErrorMessages = map[string]string{
	"subscription_sharing_usage_limit_exceeded":   "ChatGPT subscription sharing limit reached; it does not fall back to API billing.",
	"subscription_sharing_user_not_eligible":      "This ChatGPT account or workspace is not eligible for subscription sharing.",
	"subscription_sharing_unsupported_capability": "This request uses a capability not supported by ChatGPT subscription sharing.",
	"subscription_sharing_route_not_supported":    "This endpoint does not support ChatGPT subscription sharing.",
	"subscription_sharing_invalid_user":           "Unable to verify ChatGPT subscription; please sign in again.",
	"subscription_sharing_usage_unavailable":      "ChatGPT subscription usage service is temporarily unavailable.",
	"subscription_sharing_user_unavailable":       "ChatGPT account is temporarily unavailable.",
	"chatpass_v2_scope_not_authorized":            "Please re-authorize and allow subscription sharing.",
	"chatpass_v2_invalid_authorization_context":   "Please re-authorize and allow subscription sharing.",
	"access_denied":   "ChatGPT authorization was cancelled or denied.",
	"model_not_found": "This model is unavailable on your ChatGPT plan.",
}

type Account struct {
	ID                string    `json:"id"`
	Email             string    `json:"email,omitempty"`
	Name              string    `json:"name,omitempty"`
	Subject           string    `json:"subject"`
	ClientID          string    `json:"clientId"`
	HostID            string    `json:"hostId,omitempty"`
	AuthMode          string    `json:"authMode,omitempty"` // codex | siwc (empty = legacy siwc)
	ChatGPTAccountID  string    `json:"chatgptAccountId,omitempty"`
	PlanType          string    `json:"planType,omitempty"`
	Status            string    `json:"status"` // connected, reauth_required, disconnected
	Scopes            []string  `json:"scopes,omitempty"`
	SharingEnabled    bool      `json:"sharingEnabled"`
	Active            bool      `json:"active"`
	Disabled          bool      `json:"disabled,omitempty"`
	Priority          int       `json:"priority,omitempty"`
	AccessToken       string    `json:"accessToken,omitempty"`
	RefreshToken      string    `json:"refreshToken,omitempty"`
	ExpiresAt         int64     `json:"expiresAt,omitempty"` // unix ms
	EarliestRefreshAt int64     `json:"earliestRefreshAt,omitempty"`
	UpdatedAt         time.Time `json:"updatedAt,omitempty"`
}

// AccountSummary is the public, secret-free view returned by API/CLI/UI.
type AccountSummary struct {
	ID             string    `json:"id"`
	Email          string    `json:"email,omitempty"`
	Name           string    `json:"name,omitempty"`
	AuthMode       string    `json:"authMode,omitempty"`
	PlanType       string    `json:"planType,omitempty"`
	Status         string    `json:"status"`
	SharingEnabled bool      `json:"sharingEnabled"`
	Active         bool      `json:"active"`
	Disabled       bool      `json:"disabled,omitempty"`
	Priority       int       `json:"priority,omitempty"`
	CooldownUntil  int64     `json:"cooldownUntil,omitempty"` // unix ms; earliest lock expiry
	CooldownReason string    `json:"cooldownReason,omitempty"`
	LastErrorCode  int       `json:"lastErrorCode,omitempty"`
	RequestCount   int64     `json:"requestCount,omitempty"`
	ExpiresAt      int64     `json:"expiresAt,omitempty"`
	UpdatedAt      time.Time `json:"updatedAt,omitempty"`
}

type accountStoreFile struct {
	Version  int        `json:"version"`
	Accounts []Account  `json:"accounts"`
	Pool     PoolConfig `json:"pool,omitempty"`
}

type oidcMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	RevocationEndpoint    string `json:"revocation_endpoint,omitempty"`
}

type jwkKey struct {
	Kty    string   `json:"kty"`
	Alg    string   `json:"alg"`
	Use    string   `json:"use"`
	KeyOps []string `json:"key_ops"`
	Kid    string   `json:"kid"`
	N      string   `json:"n"`
	E      string   `json:"e"`
}

type jwksDoc struct {
	Keys []jwkKey `json:"keys"`
}

// SIWCManager handles OpenAI "Sign in with ChatGPT" PKCE OAuth, JWKS verification,
// token refresh, and 0600 multi-account persistence.
type SIWCManager struct {
	mu          sync.Mutex
	path        string
	issuer      string
	resourceURL string
	httpClient  *http.Client
	now         func() time.Time

	// Lock order (always outer → inner, never the reverse):
	//   refreshLocks[id] (per-account refresh mutex)
	//   → per-account refresh file lock (cross-process; one lock file per
	//     account, named <store>.refresh-<sha256(accountID)[:16]>.lock)
	//   → store file lock (cross-process, via lockStore; depth-counted so
	//     same-process callers join an existing hold instead of blocking)
	//   → m.mu (short critical sections; never held across I/O or network).
	// m.mu may also be taken alone for read-only snapshots. storeLockMu
	// guards only the depth counter. The per-account refresh file lock is
	// held across the token exchange, so two processes can never spend the
	// same refresh token, while the store file lock is held only for the
	// short read/merge/write sections — a slow exchange for account A
	// therefore never delays account B (H4, round 2).
	storeLockMu      sync.Mutex
	storeLockDepth   int
	storeLockRelease func()
	refreshLocksMu   sync.Mutex
	refreshLocks     map[string]*sync.Mutex

	// In-memory pool state (cooldowns, round-robin cursor, counters).
	poolMu    sync.Mutex
	poolState map[string]*accountPoolState

	codexBaseURL      string
	codexUsageURL     string
	codexCallbackAddr string
	sendHostID        bool // SIWC ext_agent_host_id; agy-lab omits it by default

	usageMu    sync.Mutex
	usageCache map[string]cachedAccountUsage

	metaMu   sync.Mutex
	metadata *oidcMetadata
	jwks     *jwksDoc

	browserOpener func(string) error // nil → OpenExternalURL; overridden in tests

	// storeWriteFailHook, when set, is called before every store write and
	// its error aborts the write. Test-only seam (nil in production).
	storeWriteFailHook func() error

	loginMu     sync.Mutex
	loginCancel context.CancelFunc
	signInOwned bool // BeginSignIn owns the reserved slot until StartSignIn takes over
	signInState SignInStatus
}

// SignInStatus is the pollable state of the (at most one) sign-in flow.
// Status is one of: idle, starting, pending, success, error, cancelled.
type SignInStatus struct {
	Status    string          `json:"status"`
	LoginURL  string          `json:"loginUrl,omitempty"`
	Error     string          `json:"error,omitempty"`
	Account   *AccountSummary `json:"account,omitempty"`
	StartedAt time.Time       `json:"startedAt,omitempty"`
	UpdatedAt time.Time       `json:"updatedAt,omitempty"`
}

// SignInStatus returns a snapshot of the current or most recent sign-in flow.
func (m *SIWCManager) SignInStatus() SignInStatus {
	m.loginMu.Lock()
	defer m.loginMu.Unlock()
	st := m.signInState
	if st.Status == "" {
		st.Status = "idle"
	}
	return st
}

// BeginSignIn starts the PKCE flow in the background and returns immediately
// with status "starting". The authorization URL appears in SignInStatus as soon
// as it is built (status "pending"); completion transitions to "success" or
// "error"/"cancelled". The flow is owned by the manager, not by any HTTP
// request, so it survives client disconnects and proxy timeouts.
func (m *SIWCManager) BeginSignIn(existingID string, reconsent bool, openBrowser func(string) error) (SignInStatus, error) {
	return m.BeginSignInWithMode(existingID, reconsent, AuthModeSIWC, openBrowser)
}

// BeginSignInWithMode is BeginSignIn with an explicit OAuth mode: "codex"
// (Codex CLI OAuth, works on Free/Plus/Pro) or "siwc" (subscription sharing).
func (m *SIWCManager) BeginSignInWithMode(existingID string, reconsent bool, mode string, openBrowser func(string) error) (SignInStatus, error) {
	mode = normalizeSignInMode(mode)
	m.loginMu.Lock()
	if m.loginCancel != nil {
		m.loginMu.Unlock()
		return SignInStatus{}, errors.New("a ChatGPT sign-in flow is already in progress")
	}
	// Reserve the slot synchronously so a second BeginSignIn cannot race in
	// before the goroutine's StartSignIn registers its cancel func.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	m.loginCancel = cancel
	m.signInOwned = true
	now := m.now().UTC()
	m.signInState = SignInStatus{Status: "starting", StartedAt: now, UpdatedAt: now}
	// Snapshot now: the flow below may finish before this function returns.
	started := m.signInState
	m.loginMu.Unlock()

	go func() {
		acc, err := m.StartSignInWithMode(ctx, existingID, reconsent, mode, openBrowser, func(authURL string) {
			m.loginMu.Lock()
			m.signInState.Status = "pending"
			m.signInState.LoginURL = authURL
			m.signInState.UpdatedAt = m.now().UTC()
			m.loginMu.Unlock()
		})
		cancel()
		m.loginMu.Lock()
		m.signInState.LoginURL = ""
		m.signInState.UpdatedAt = m.now().UTC()
		switch {
		case err == nil:
			m.signInState.Status = "success"
			m.signInState.Error = ""
			m.signInState.Account = &acc
		case m.signInState.Status == "cancelling":
			m.signInState.Status = "cancelled"
			m.signInState.Error = "ChatGPT sign-in was cancelled"
		case ctx.Err() != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded):
			// The flow context died but StartSignIn returned a domain error
			// (e.g. openBrowser failed just as the user cancelled): the domain
			// error is more useful than a generic cancellation message.
			m.signInState.Status = "error"
			m.signInState.Error = err.Error()
		case ctx.Err() != nil:
			m.signInState.Status = "cancelled"
			m.signInState.Error = "ChatGPT sign-in was cancelled or timed out"
		default:
			m.signInState.Status = "error"
			m.signInState.Error = err.Error()
		}
		m.loginMu.Unlock()
	}()
	return started, nil
}

func NewSIWCManager(storagePath string, httpClient *http.Client) *SIWCManager {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &SIWCManager{
		path:              storagePath,
		issuer:            DefaultSIWCIssuer,
		resourceURL:       DefaultSIWCResourceURL,
		codexBaseURL:      DefaultCodexBaseURL,
		codexCallbackAddr: CodexCallbackAddr,
		httpClient:        httpClient,
		now:               time.Now,
		refreshLocks:      make(map[string]*sync.Mutex),
		poolState:         make(map[string]*accountPoolState),
	}
}

func DefaultChatGPTAccountsPath(configDir string) string {
	return filepath.Join(configDir, "chatgpt-accounts.json")
}

// ResourceURL returns the OAuth resource / API base URL this manager targets
// (the public constant in production; overridable in tests).
func (m *SIWCManager) ResourceURL() string { return m.resourceURL }

// CodexBaseURL returns the ChatGPT Codex backend base URL.
func (m *SIWCManager) CodexBaseURL() string { return m.codexBaseURL }

// CodexResponsesURL returns the Codex backend /responses endpoint.
func (m *SIWCManager) CodexResponsesURL() string {
	return strings.TrimRight(m.codexBaseURL, "/") + "/responses"
}

func (m *SIWCManager) List() ([]AccountSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	accounts, err := m.readLocked()
	if err != nil {
		return nil, err
	}
	out := make([]AccountSummary, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, m.summarizeWithPool(a))
	}
	return out, nil
}

func (m *SIWCManager) ActiveAccount() (AccountSummary, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	accounts, err := m.readLocked()
	if err != nil {
		return AccountSummary{}, false, err
	}
	for _, a := range accounts {
		if a.Active {
			return m.summarizeWithPool(a), true, nil
		}
	}
	return AccountSummary{}, false, nil
}

func (m *SIWCManager) CancelSignIn() bool {
	m.loginMu.Lock()
	cancel := m.loginCancel
	if cancel != nil && (m.signInState.Status == "starting" || m.signInState.Status == "pending") {
		// Mark immediately so observers (and test openers) see the cancellation
		// without waiting for the flow goroutine to unwind.
		m.signInState.Status = "cancelling"
		m.signInState.UpdatedAt = m.now().UTC()
	}
	m.loginMu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

func (m *SIWCManager) Activate(id string) ([]AccountSummary, error) {
	if err := m.updateStore(func(doc accountStoreFile) (accountStoreFile, error) {
		found := false
		for i := range doc.Accounts {
			if doc.Accounts[i].ID == id {
				doc.Accounts[i].Active = true
				found = true
			} else {
				doc.Accounts[i].Active = false
			}
		}
		if !found {
			return doc, fmt.Errorf("ChatGPT account %q not found", id)
		}
		return doc, nil
	}); err != nil {
		return nil, err
	}
	return m.List()
}

func (m *SIWCManager) Remove(ctx context.Context, id string) ([]AccountSummary, error) {
	var target *Account
	var kept []Account
	if err := m.updateStore(func(doc accountStoreFile) (accountStoreFile, error) {
		target = nil
		kept = nil
		for i := range doc.Accounts {
			if doc.Accounts[i].ID == id {
				cp := doc.Accounts[i]
				target = &cp
				continue
			}
			kept = append(kept, doc.Accounts[i])
		}
		if target == nil {
			return doc, fmt.Errorf("ChatGPT account %q not found", id)
		}
		if target.Active && len(kept) > 0 {
			kept[0].Active = true
		}
		doc.Accounts = kept
		return doc, nil
	}); err != nil {
		return nil, err
	}

	m.poolMu.Lock()
	delete(m.poolState, id)
	m.poolMu.Unlock()

	if target.RefreshToken != "" && target.ClientID != "" {
		_ = m.revokeBestEffort(ctx, target.ClientID, target.RefreshToken)
	}
	out := make([]AccountSummary, 0, len(kept))
	for _, a := range kept {
		out = append(out, m.summarizeWithPool(a))
	}
	return out, nil
}

// StartSignIn opens a loopback callback listener on 127.0.0.1, launches the browser
// to OpenAI's authorization endpoint with PKCE, waits for callback, verifies the
// RS256 ID token against JWKS, and persists the account securely. onAuthURL (when
// non-nil) receives the authorization URL as soon as it is built, before the
// callback wait, so async callers can surface it to the user immediately.
func (m *SIWCManager) StartSignIn(ctx context.Context, existingID string, reconsent bool, openBrowser func(string) error, onAuthURL ...func(string)) (AccountSummary, error) {
	return m.StartSignInWithMode(ctx, existingID, reconsent, AuthModeSIWC, openBrowser, onAuthURL...)
}

// StartSignInWithMode runs the full browser OAuth flow in the given mode.
func (m *SIWCManager) StartSignInWithMode(ctx context.Context, existingID string, reconsent bool, mode string, openBrowser func(string) error, onAuthURL ...func(string)) (AccountSummary, error) {
	mode = normalizeSignInMode(mode)
	m.loginMu.Lock()
	if m.signInOwned {
		// BeginSignIn reserved the slot but its goroutine has not taken over
		// yet; hand it the same context instead of registering a second one.
		m.signInOwned = false
		m.loginMu.Unlock()
		return m.runSignIn(ctx, existingID, reconsent, mode, openBrowser, onAuthURL, m.loginCancel)
	}
	if m.loginCancel != nil {
		m.loginMu.Unlock()
		return AccountSummary{}, errors.New("a ChatGPT sign-in flow is already in progress")
	}
	// Standalone (CLI) callers create a fresh flow context here.
	loginCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	m.loginCancel = cancel
	m.loginMu.Unlock()
	return m.runSignIn(loginCtx, existingID, reconsent, mode, openBrowser, onAuthURL, cancel)
}

// normalizeSignInMode defaults new sign-ins to codex (works on Free accounts).
func normalizeSignInMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case AuthModeSIWC:
		return AuthModeSIWC
	default:
		return AuthModeCodex
	}
}

func (m *SIWCManager) runSignIn(loginCtx context.Context, existingID string, reconsent bool, mode string, openBrowser func(string) error, onAuthURL []func(string), cancel context.CancelFunc) (AccountSummary, error) {
	defer func() {
		cancel()
		m.loginMu.Lock()
		m.loginCancel = nil
		m.signInOwned = false
		m.loginMu.Unlock()
	}()

	meta, err := m.discover(loginCtx)
	if err != nil {
		return AccountSummary{}, err
	}

	var existing *Account
	if existingID != "" {
		m.mu.Lock()
		accounts, rerr := m.readLocked()
		m.mu.Unlock()
		if rerr != nil {
			return AccountSummary{}, rerr
		}
		for i := range accounts {
			if accounts[i].ID == existingID {
				cp := accounts[i]
				existing = &cp
				break
			}
		}
		if existing == nil {
			return AccountSummary{}, fmt.Errorf("ChatGPT account %q not found", existingID)
		}
	}

	state, err := randomBase64URL(32)
	if err != nil {
		return AccountSummary{}, err
	}
	nonce, err := randomBase64URL(32)
	if err != nil {
		return AccountSummary{}, err
	}
	verifier, err := randomBase64URL(32)
	if err != nil {
		return AccountSummary{}, err
	}
	uuid, err := randomUUIDv4()
	if err != nil {
		return AccountSummary{}, err
	}
	hostID := "urn:uuid:" + uuid
	previousClientID := ""
	if existing != nil {
		if existing.HostID != "" {
			hostID = existing.HostID
		}
		previousClientID = existing.ClientID
	}

	isCodex := mode == AuthModeCodex
	listenAddr := "127.0.0.1:0"
	if isCodex {
		listenAddr = m.codexCallbackAddr
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		if isCodex {
			return AccountSummary{}, fmt.Errorf("cannot listen on %s for the Codex OAuth callback (another Codex CLI / 9router login may be running): %w — stop it and retry, or import an existing login via `agy-byom chatgpt import-codex`", listenAddr, err)
		}
		return AccountSummary{}, fmt.Errorf("listen loopback callback: %w", err)
	}
	defer ln.Close()

	type cbResult struct {
		code     string
		clientID string
		err      error
	}
	cbCh := make(chan cbResult, 1)
	var once sync.Once
	callbackHost := ln.Addr().String()
	// The Codex CLI registers http://localhost:1455/... so the browser hits
	// Host "localhost:1455" while we listen on 127.0.0.1:1455: accept both.
	_, callbackPort, _ := net.SplitHostPort(callbackHost)
	hostOK := func(host string) bool {
		if host == callbackHost {
			return true
		}
		if !isCodex {
			return false
		}
		h, p, err := net.SplitHostPort(host)
		return err == nil && p == callbackPort && (h == "localhost" || h == "127.0.0.1" || h == "[::1]")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != http.MethodGet || !hostOK(r.Host) {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		states := q["state"]
		if len(states) != 1 || subtle.ConstantTimeCompare([]byte(states[0]), []byte(state)) != 1 {
			http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>agy-byom — ChatGPT Sign-In</title><body style="font-family:system-ui;padding:2rem;background:#0b1020;color:#e2e8f0"><h2>Authorization received</h2><p>You can close this tab and return to <strong>agy-byom</strong> / Antigravity.</p><script>history.replaceState(null,"","/auth/complete")</script></body>`)
		once.Do(func() {
			if errCode := q.Get("error"); errCode != "" {
				cbCh <- cbResult{err: FormatCallbackError(errCode, q.Get("error_description"))}
				return
			}
			code := q.Get("code")
			if code == "" {
				cbCh <- cbResult{err: errors.New("ChatGPT authorization callback returned no code")}
				return
			}
			if isCodex {
				cbCh <- cbResult{code: code, clientID: CodexOAuthClientID}
				return
			}
			cid := q.Get("client_id")
			if cid == "" {
				cid = previousClientID
			}
			if cid == "" || cid == "dynamic_agent_client" || (previousClientID != "" && previousClientID != cid) {
				cbCh <- cbResult{err: errors.New("ChatGPT did not complete dynamic client registration")}
				return
			}
			cbCh <- cbResult{code: code, clientID: cid}
		})
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		_ = srv.Serve(ln)
	}()
	// Tie server lifetime to the flow context: Shutdown alone does not close
	// idle keep-alive connections, so a cancelled sign-in could otherwise
	// block in the deferred Shutdown for its full grace period.
	go func() {
		<-loginCtx.Done()
		_ = srv.Close()
	}()
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	redirectURI := fmt.Sprintf("http://%s/auth/callback", callbackHost)
	if isCodex && callbackHost == CodexCallbackAddr {
		redirectURI = CodexRedirectURI
	}
	authURL, err := url.Parse(meta.AuthorizationEndpoint)
	if err != nil {
		return AccountSummary{}, err
	}
	v := url.Values{}
	if isCodex {
		v.Set("client_id", CodexOAuthClientID)
		v.Set("response_type", "code")
		v.Set("redirect_uri", redirectURI)
		v.Set("scope", "openid profile email offline_access")
		v.Set("state", state)
		v.Set("code_challenge_method", "S256")
		v.Set("code_challenge", s256Challenge(verifier))
		v.Set("id_token_add_organizations", "true")
		v.Set("codex_cli_simplified_flow", "true")
		v.Set("originator", CodexOriginator)
	} else {
		clientIDParam := previousClientID
		if clientIDParam == "" {
			clientIDParam = "dynamic_agent_client"
			v.Set("agent_name_hint", "agy-byom")
		}
		v.Set("client_id", clientIDParam)
		v.Set("response_type", "code")
		v.Set("redirect_uri", redirectURI)
		v.Set("scope", "openid profile email offline_access resource.invoke "+SIWCSharingScope)
		v.Set("resource", m.resourceURL)
		v.Set("state", state)
		v.Set("nonce", nonce)
		v.Set("code_challenge_method", "S256")
		v.Set("code_challenge", s256Challenge(verifier))
		if m.sendHostID {
			v.Set("ext_agent_host_id", hostID)
		}
	}
	if existing != nil && existing.Email != "" {
		v.Set("login_hint", existing.Email)
	}
	if reconsent {
		v.Set("prompt", "consent")
	}
	authURL.RawQuery = v.Encode()

	if openBrowser == nil {
		openBrowser = m.browserOpener
	}
	if openBrowser == nil {
		openBrowser = OpenExternalURL
	}
	authURLStr := authURL.String()
	if len(onAuthURL) > 0 && onAuthURL[0] != nil {
		onAuthURL[0](authURLStr)
	}
	// A missing browser (headless box, SSH session, systemd --user service)
	// must not kill the flow: the callback server is already listening, and the
	// URL has been handed to onAuthURL / SignInStatus.LoginURL for a manual
	// sign-in from another machine's browser.
	if err := openBrowser(authURLStr); err != nil {
		log.Printf("[siwc] could not open a browser for ChatGPT sign-in (%v); open this URL manually to finish signing in: %s", err, authURLStr)
	}

	var res cbResult
	select {
	case <-loginCtx.Done():
		return AccountSummary{}, fmt.Errorf("ChatGPT sign-in timed out or was cancelled: %w", loginCtx.Err())
	case res = <-cbCh:
	}
	if res.err != nil {
		return AccountSummary{}, res.err
	}

	exchangeForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {res.code},
		"client_id":     {res.clientID},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	}
	if !isCodex {
		exchangeForm.Set("resource", m.resourceURL)
	}
	tokData, err := m.exchangeTokens(loginCtx, exchangeForm)
	if err != nil {
		return AccountSummary{}, err
	}

	// The Codex simplified flow does not send a nonce; PKCE + state protect
	// the exchange, and the ID token is still fully JWKS-verified.
	expectedNonce := nonce
	if isCodex {
		expectedNonce = ""
	}
	subject, email, name, err := m.verifyIDToken(loginCtx, tokData.IDToken, res.clientID, expectedNonce, m.now())
	if err != nil {
		if !isCodex || tokData.IDToken != "" {
			return AccountSummary{}, err
		}
		// Codex responses may omit id_token: fall back to access-token claims
		// (metadata only; the token came from the verified TLS token endpoint).
		claims := extractOpenAIJWTClaims(tokData.AccessToken)
		if claims.Subject == "" {
			return AccountSummary{}, err
		}
		subject, email, name = claims.Subject, claims.Email, claims.Name
	}
	if existing != nil && existing.Subject != "" && existing.Subject != subject {
		return AccountSummary{}, errors.New("signed-in ChatGPT account does not match the existing row")
	}

	scopes := strings.Fields(tokData.Scope)
	sharing := slices.Contains(scopes, SIWCSharingScope)
	nowMs := m.now().UnixMilli()

	acc := Account{
		ID:                "chatgpt-" + subjectHash(subject)[:10],
		Email:             email,
		Name:              name,
		Subject:           subject,
		ClientID:          res.clientID,
		HostID:            hostID,
		AuthMode:          mode,
		Status:            "connected",
		Scopes:            scopes,
		SharingEnabled:    sharing,
		AccessToken:       tokData.AccessToken,
		RefreshToken:      tokData.RefreshToken,
		ExpiresAt:         nowMs + int64(tokData.ExpiresIn)*1000,
		EarliestRefreshAt: int64(tokData.EarliestRefreshAt),
		UpdatedAt:         m.now().UTC(),
	}
	if isCodex {
		// Account id / plan may live in the access token or the ID token
		// (9router reads the ID token; some responses only fill the access
		// token) — take whichever is non-empty.
		claims := extractOpenAIJWTClaims(tokData.AccessToken)
		idClaims := extractOpenAIJWTClaims(tokData.IDToken)
		acc.ID = "chatgpt-codex-" + subjectHash(subject)[:10]
		acc.ChatGPTAccountID = firstNonEmpty(claims.ChatGPTAccountID, idClaims.ChatGPTAccountID)
		acc.PlanType = firstNonEmpty(claims.PlanType, idClaims.PlanType)
		acc.Email = firstNonEmpty(acc.Email, claims.Email, idClaims.Email)
		acc.Name = firstNonEmpty(acc.Name, claims.Name, idClaims.Name)
		acc.SharingEnabled = true // Codex backend uses the subscription directly
		if len(acc.Scopes) == 0 {
			acc.Scopes = []string{"openid", "profile", "email", "offline_access"}
		}
		exp := claims.ExpUnix
		if exp == 0 {
			exp = idClaims.ExpUnix
		}
		if tokData.ExpiresIn <= 0 && exp > 0 {
			acc.ExpiresAt = exp * 1000
		}
	}
	if existing != nil {
		acc.ID = existing.ID
	}

	release, err := m.lockStore(loginCtx)
	if err != nil {
		return AccountSummary{}, err
	}
	defer release()
	m.mu.Lock()
	defer m.mu.Unlock()
	accounts, err := m.readLocked()
	if err != nil {
		return AccountSummary{}, err
	}
	hasActive := false
	updated := false
	maxPriority := 0
	for i := range accounts {
		if accounts[i].Active {
			hasActive = true
		}
		if accounts[i].Priority > maxPriority {
			maxPriority = accounts[i].Priority
		}
		if accounts[i].Subject == subject || accounts[i].ID == acc.ID {
			acc.ID = accounts[i].ID
			acc.Active = accounts[i].Active
			acc.Disabled = accounts[i].Disabled
			acc.Priority = accounts[i].Priority
			accounts[i] = acc
			updated = true
		}
	}
	if !updated {
		acc.Active = !hasActive
		acc.Priority = maxPriority + 1
		accounts = append(accounts, acc)
	}
	if err := m.writeLocked(accounts); err != nil {
		return AccountSummary{}, err
	}
	return m.summarizeWithPool(acc), nil
}

// AccessToken returns a valid Bearer access token for accountID (or the active
// account when accountID is empty), refreshing automatically when near expiry.
func (m *SIWCManager) AccessToken(ctx context.Context, accountID string) (string, AccountSummary, error) {
	ti, err := m.tokenForAccount(ctx, accountID, false)
	return ti.AccessToken, ti.Account, err
}

// RefreshAccessToken forces a refresh-token exchange even when the cached
// access token has not reached its local expiry window. Used after an upstream
// 401 (token revoked or invalidated server-side before its stated expiry).
// If another goroutine already rotated the token while we waited on refreshMu,
// the fresh cached token is returned without a second network refresh.
func (m *SIWCManager) RefreshAccessToken(ctx context.Context, accountID, staleToken string) (string, AccountSummary, error) {
	ti, err := m.tokenForAccount(ctx, accountID, true, staleToken)
	return ti.AccessToken, ti.Account, err
}

func (m *SIWCManager) tokenInfo(acc Account) TokenInfo {
	return TokenInfo{
		AccessToken:      acc.AccessToken,
		ChatGPTAccountID: acc.ChatGPTAccountID,
		AuthMode:         normalizeAuthMode(acc.AuthMode),
		Account:          m.summarizeWithPool(acc),
	}
}

// lockAccountRefresh returns the refresh mutex for one account, creating it on
// first use. Keyed per account so a slow refresh of account A never blocks
// account B's requests.
func (m *SIWCManager) lockAccountRefresh(id string) *sync.Mutex {
	if id == "" {
		id = "__default__"
	}
	m.refreshLocksMu.Lock()
	defer m.refreshLocksMu.Unlock()
	if m.refreshLocks == nil {
		m.refreshLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := m.refreshLocks[id]
	if !ok {
		mu = &sync.Mutex{}
		m.refreshLocks[id] = mu
	}
	return mu
}

func (m *SIWCManager) tokenForAccount(ctx context.Context, accountID string, force bool, staleToken ...string) (TokenInfo, error) {
	// Resolve the target account first (cheap, under m.mu), then take only
	// that account's refresh lock for the potentially slow network exchange.
	m.mu.Lock()
	accounts, err := m.readLocked()
	m.mu.Unlock()
	if err != nil {
		return TokenInfo{}, err
	}
	idx := -1
	if accountID != "" {
		for i := range accounts {
			if accounts[i].ID == accountID {
				idx = i
				break
			}
		}
	} else {
		// No pinned account: active enabled → first enabled → active → first.
		for i := range accounts {
			if accounts[i].Active && !accounts[i].Disabled {
				idx = i
				break
			}
		}
		if idx < 0 {
			for i := range accounts {
				if !accounts[i].Disabled {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			for i := range accounts {
				if accounts[i].Active {
					idx = i
					break
				}
			}
		}
		if idx < 0 && len(accounts) > 0 {
			idx = 0
		}
	}
	if idx < 0 {
		return TokenInfo{}, errors.New("no connected ChatGPT account found; sign in from BYOM Studio or `agy-byom chatgpt login`")
	}
	targetID := accounts[idx].ID

	refreshMu := m.lockAccountRefresh(targetID)
	refreshMu.Lock()
	defer refreshMu.Unlock()

	// Re-read under the refresh lock: account flags may have changed while we
	// waited (removed, disabled, re-authenticated by another goroutine).
	m.mu.Lock()
	accounts, err = m.readLocked()
	m.mu.Unlock()
	if err != nil {
		return TokenInfo{}, err
	}
	idx = -1
	for i := range accounts {
		if accounts[i].ID == targetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return TokenInfo{}, fmt.Errorf("ChatGPT account %q not found", targetID)
	}

	acc := accounts[idx]
	if acc.Status == "reauth_required" || acc.AccessToken == "" {
		return m.tokenInfo(acc), errors.New("ChatGPT session requires re-authentication")
	}
	isCodex := normalizeAuthMode(acc.AuthMode) == AuthModeCodex
	tokenBefore := acc.AccessToken

	// Cheap pre-check before the store lock: skip the exchange (and taking
	// the file lock) when the cached token is still serviceable.
	if !m.needsRefresh(acc, force, staleToken) {
		return m.tokenInfo(acc), nil
	}
	if acc.RefreshToken == "" {
		if acc.ExpiresAt > m.now().UnixMilli() {
			return m.tokenInfo(acc), nil
		}
		return m.tokenInfo(acc), errors.New("ChatGPT access token expired and no refresh token is available")
	}

	// Cross-process exclusion for the token exchange is per ACCOUNT: a slow
	// exchange for account A must never delay account B. The lock file name
	// carries only a truncated SHA-256 of the account ID, never the raw ID.
	releaseRefresh, err := m.lockAccountRefreshFile(ctx, targetID)
	if err != nil {
		return TokenInfo{}, err
	}
	defer releaseRefresh()

	// Re-read the account under the store lock (short section, released
	// before the network exchange): a peer process may have rotated the
	// token while we waited for the per-account lock.
	acc, err = m.readAccountLocked(ctx, targetID)
	if err != nil {
		return TokenInfo{}, err
	}
	if acc.Status == "reauth_required" || acc.AccessToken == "" {
		return m.tokenInfo(acc), errors.New("ChatGPT session requires re-authentication")
	}
	nowMs := m.now().UnixMilli()
	if acc.AccessToken != tokenBefore && acc.ExpiresAt > nowMs+int64((5*time.Minute).Milliseconds()) {
		// A peer process refreshed while we waited for the per-account lock.
		return m.tokenInfo(acc), nil
	}
	if !m.needsRefresh(acc, force, staleToken) {
		return m.tokenInfo(acc), nil
	}
	if acc.RefreshToken == "" {
		if acc.ExpiresAt > nowMs {
			return m.tokenInfo(acc), nil
		}
		return m.tokenInfo(acc), errors.New("ChatGPT access token expired and no refresh token is available")
	}

	refreshForm := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {acc.ClientID},
		"refresh_token": {acc.RefreshToken},
	}
	if !isCodex {
		refreshForm.Set("resource", m.resourceURL)
	}
	// The exchange runs holding only the per-account lock, so it is bounded
	// in time: a hung upstream must not pin the account lock forever.
	exchangeCtx, cancelExchange := context.WithTimeout(ctx, m.exchangeTimeout())
	tokData, err := m.exchangeTokens(exchangeCtx, refreshForm)
	cancelExchange()
	if err != nil {
		var se *SIWCError
		if errors.As(err, &se) && siwcGrantErrors[se.Code] {
			acc.Status = "reauth_required"
			acc.AccessToken = ""
			acc.RefreshToken = ""
			acc.Scopes = nil
			acc.SharingEnabled = false
			acc.UpdatedAt = m.now().UTC()
			// Persisting the reauth state must not fail silently: the
			// caller only sees the grant error, so surface the write
			// failure too (account ID only, never token values).
			if _, perr := m.writeBackRefreshed(ctx, acc); perr != nil {
				log.Printf("[siwc] warning: could not persist reauth state for account %s: %v", acc.ID, perr)
				err = errors.Join(err, perr)
			}
		}
		return m.tokenInfo(acc), err
	}

	if tokData.IDToken != "" {
		// Verification gets its own budget: it must not inherit an
		// exhausted exchange deadline, otherwise a rotated token would be
		// thrown away without being persisted.
		verifyCtx, cancelVerify := context.WithTimeout(ctx, m.exchangeTimeout())
		sub, email, name, verr := m.verifyIDToken(verifyCtx, tokData.IDToken, acc.ClientID, "", m.now())
		cancelVerify()
		if verr != nil {
			return m.tokenInfo(acc), verr
		}
		if acc.Subject != "" && acc.Subject != sub {
			return m.tokenInfo(acc), errors.New("refreshed ChatGPT token subject mismatch")
		}
		if email != "" {
			acc.Email = email
		}
		if name != "" {
			acc.Name = name
		}
	}
	if tokData.Scope != "" {
		acc.Scopes = strings.Fields(tokData.Scope)
		if !isCodex {
			acc.SharingEnabled = slices.Contains(acc.Scopes, SIWCSharingScope)
		}
	}
	acc.AccessToken = tokData.AccessToken
	if tokData.RefreshToken != "" {
		acc.RefreshToken = tokData.RefreshToken
	}
	expiresIn := tokData.ExpiresIn
	if isCodex {
		claims := extractOpenAIJWTClaims(tokData.AccessToken)
		idClaims := extractOpenAIJWTClaims(tokData.IDToken)
		if id := firstNonEmpty(claims.ChatGPTAccountID, idClaims.ChatGPTAccountID); id != "" {
			acc.ChatGPTAccountID = id
		}
		if plan := firstNonEmpty(claims.PlanType, idClaims.PlanType); plan != "" {
			acc.PlanType = plan
		}
		if expiresIn <= 0 {
			exp := claims.ExpUnix
			if exp == 0 {
				exp = idClaims.ExpUnix
			}
			if exp > m.now().Unix() {
				expiresIn = int(exp - m.now().Unix())
			} else {
				expiresIn = 3600
			}
		}
	}
	acc.ExpiresAt = m.now().UnixMilli() + int64(expiresIn)*1000
	acc.EarliestRefreshAt = int64(tokData.EarliestRefreshAt)
	acc.Status = "connected"
	acc.UpdatedAt = m.now().UTC()

	// Write the rotated token back under the store lock (short section).
	// The upstream refresh token is already spent at this point, so a lost
	// write-back would leave the store holding a dead token: retry once,
	// then warn loudly instead of failing silently.
	out, werr := m.writeBackRefreshed(ctx, acc)
	if werr != nil {
		out, werr = m.writeBackRefreshed(ctx, acc)
	}
	if werr != nil {
		log.Printf("[siwc] WARNING: account %s: refresh token rotated but the new token was not persisted: %v; the next refresh will need a new sign-in", acc.ID, werr)
	}
	return m.tokenInfo(out), werr
}

// readAccountLocked re-reads one account from the store under the store
// file lock (a short critical section, never across network I/O).
func (m *SIWCManager) readAccountLocked(ctx context.Context, accountID string) (Account, error) {
	release, err := m.lockStore(ctx)
	if err != nil {
		return Account{}, err
	}
	defer release()
	m.mu.Lock()
	defer m.mu.Unlock()
	accounts, err := m.readLocked()
	if err != nil {
		return Account{}, err
	}
	for i := range accounts {
		if accounts[i].ID == accountID {
			return accounts[i], nil
		}
	}
	return Account{}, fmt.Errorf("ChatGPT account %q not found", accountID)
}

// writeBackRefreshed merges the refresh-owned fields of acc into the
// stored account and writes the store back, re-reading the store under the
// store file lock first (so a concurrent writer is never overwritten with a
// stale snapshot). It returns the merged record even when the write fails,
// so the caller can still serve the freshly rotated token; read and write
// failures are joined into the returned error.
//
// An account that is no longer in the store is not an error: there is
// nothing left to update.
func (m *SIWCManager) writeBackRefreshed(ctx context.Context, acc Account) (Account, error) {
	// The refresh token was already rotated upstream, so the write-back must
	// not be cancelled by a disconnecting client: it would leave the store
	// holding the spent token. The store lock's own bounded wait applies.
	release, err := m.lockStore(context.WithoutCancel(ctx))
	if err != nil {
		return acc, err
	}
	defer release()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := acc
	var errs []error
	fresh, rerr := m.readLocked()
	if rerr != nil {
		errs = append(errs, fmt.Errorf("read accounts store: %w", rerr))
		return out, errors.Join(errs...)
	}
	for i := range fresh {
		if fresh[i].ID != acc.ID {
			continue
		}
		fresh[i] = mergeRefreshedAccount(fresh[i], acc)
		out = fresh[i]
		if werr := m.writeLocked(fresh); werr != nil {
			errs = append(errs, fmt.Errorf("write accounts store: %w", werr))
		}
		return out, errors.Join(errs...)
	}
	return out, nil
}

type tokenResponse struct {
	AccessToken       string          `json:"access_token"`
	RefreshToken      string          `json:"refresh_token"`
	IDToken           string          `json:"id_token"`
	TokenType         string          `json:"token_type"`
	ExpiresIn         int             `json:"expires_in"`
	EarliestRefreshAt flexTimestampMs `json:"earliest_refresh_at"`
	Scope             string          `json:"scope"`
}

// flexTimestampMs accepts earliest_refresh_at as unix seconds, unix
// milliseconds, or an RFC3339 string (OpenAI has shipped all three), and
// normalizes to unix milliseconds. null/absent → 0.
type flexTimestampMs int64

func (f *flexTimestampMs) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		str = strings.TrimSpace(str)
		if str == "" {
			*f = 0
			return nil
		}
		if t, err := time.Parse(time.RFC3339Nano, str); err == nil {
			*f = flexTimestampMs(t.UnixMilli())
			return nil
		}
		// Numeric string (seconds or ms).
		s = str
	}
	var n json.Number
	if err := json.Unmarshal([]byte(s), &n); err != nil {
		// Unknown shape: do not fail the whole token response over metadata.
		*f = 0
		return nil
	}
	if fl, err := n.Float64(); err == nil {
		v := int64(fl)
		if v > 0 && v < 1e12 { // seconds → ms
			v *= 1000
		}
		*f = flexTimestampMs(v)
		return nil
	}
	*f = 0
	return nil
}

func (m *SIWCManager) discover(ctx context.Context) (*oidcMetadata, error) {
	m.metaMu.Lock()
	cached := m.metadata
	m.metaMu.Unlock()
	if cached != nil {
		return cached, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(m.issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch ChatGPT OIDC config: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, FormatSIWCError(resp.StatusCode, body)
	}
	var meta oidcMetadata
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, fmt.Errorf("parse ChatGPT OIDC config: %w", err)
	}
	if meta.Issuer != m.issuer {
		return nil, errors.New("ChatGPT OIDC issuer mismatch")
	}
	issuerURL, _ := url.Parse(m.issuer)
	endpoints := []string{meta.AuthorizationEndpoint, meta.TokenEndpoint, meta.JWKSURI}
	if strings.TrimSpace(meta.RevocationEndpoint) != "" {
		endpoints = append(endpoints, meta.RevocationEndpoint)
	}
	for _, rawEndpoint := range endpoints {
		u, uerr := url.Parse(rawEndpoint)
		if uerr != nil || u.Scheme != issuerURL.Scheme || !strings.EqualFold(u.Host, issuerURL.Host) {
			return nil, fmt.Errorf("untrusted ChatGPT OIDC endpoint %q", rawEndpoint)
		}
	}
	m.metaMu.Lock()
	m.metadata = &meta
	m.metaMu.Unlock()
	return &meta, nil
}

func (m *SIWCManager) exchangeTokens(ctx context.Context, form url.Values) (*tokenResponse, error) {
	meta, err := m.discover(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ChatGPT token exchange failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		// Honest diagnostics: surface the real HTTP status + OAuth error code
		// instead of masking everything as "session expired or revoked".
		return nil, FormatTokenExchangeError(resp.StatusCode, body)
	}
	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return nil, errors.New("ChatGPT returned an incomplete token response")
	}
	if tok.TokenType != "" && !strings.EqualFold(tok.TokenType, "bearer") {
		return nil, errors.New("ChatGPT returned an unsupported token type")
	}
	if tok.ExpiresIn <= 0 {
		// Codex refresh responses may omit expires_in: derive from JWT exp.
		if claims := extractOpenAIJWTClaims(tok.AccessToken); claims.ExpUnix > m.now().Unix() {
			tok.ExpiresIn = int(claims.ExpUnix - m.now().Unix())
		} else {
			tok.ExpiresIn = 3600
		}
	}
	return &tok, nil
}

func (m *SIWCManager) revokeBestEffort(ctx context.Context, clientID, refreshToken string) error {
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	meta, err := m.discover(rctx)
	if err != nil || meta.RevocationEndpoint == "" {
		return err
	}
	form := url.Values{"client_id": {clientID}, "token": {refreshToken}, "token_type_hint": {"refresh_token"}}
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, meta.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.httpClient.Do(req)
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (m *SIWCManager) verifyIDToken(ctx context.Context, idToken, clientID, expectedNonce string, now time.Time) (string, string, string, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return "", "", "", errors.New("invalid ChatGPT ID token format")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", "", errors.New("invalid ChatGPT ID token header")
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", "", errors.New("invalid ChatGPT ID token claims")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", "", "", errors.New("invalid ChatGPT ID token signature")
	}

	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil || hdr.Alg != "RS256" {
		return "", "", "", errors.New("unsupported ChatGPT ID token algorithm")
	}

	pubKey, err := m.findJWKSKey(ctx, hdr.Kid)
	if err != nil {
		return "", "", "", err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return "", "", "", errors.New("ChatGPT ID token signature verification failed")
	}

	var claims struct {
		Iss   string  `json:"iss"`
		Sub   string  `json:"sub"`
		Aud   any     `json:"aud"`
		Azp   string  `json:"azp"`
		Nonce string  `json:"nonce"`
		Email string  `json:"email"`
		Name  string  `json:"name"`
		Iat   float64 `json:"iat"`
		Exp   float64 `json:"exp"`
		Nbf   float64 `json:"nbf"`
	}
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return "", "", "", errors.New("invalid ChatGPT ID token claims JSON")
	}
	if claims.Iss != m.issuer || claims.Sub == "" {
		return "", "", "", errors.New("ChatGPT ID token issuer/subject mismatch")
	}
	if !audienceIncludes(claims.Aud, clientID) {
		return "", "", "", errors.New("ChatGPT ID token audience mismatch")
	}
	if arr, ok := claims.Aud.([]any); ok && len(arr) > 1 && claims.Azp != clientID {
		return "", "", "", errors.New("ChatGPT ID token missing matching azp for multi-audience token")
	}
	if claims.Azp != "" && claims.Azp != clientID {
		return "", "", "", errors.New("ChatGPT ID token azp mismatch")
	}
	if expectedNonce != "" && claims.Nonce != expectedNonce {
		return "", "", "", errors.New("ChatGPT ID token nonce mismatch")
	}
	sec := float64(now.Unix())
	skew := clockSkew.Seconds()
	if claims.Exp <= sec-skew || claims.Iat > sec+skew || (claims.Nbf > 0 && claims.Nbf > sec+skew) {
		return "", "", "", errors.New("ChatGPT ID token expired or system clock is skewed by more than 5 minutes")
	}
	return claims.Sub, claims.Email, claims.Name, nil
}

func (m *SIWCManager) findJWKSKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	pick := func(doc *jwksDoc) (*rsa.PublicKey, bool) {
		if doc == nil {
			return nil, false
		}
		var eligible []jwkKey
		for _, k := range doc.Keys {
			if k.Kty != "RSA" || (k.Alg != "" && k.Alg != "RS256") || (k.Use != "" && k.Use != "sig") {
				continue
			}
			if len(k.KeyOps) > 0 && !slices.Contains(k.KeyOps, "verify") {
				continue
			}
			if kid == "" || k.Kid == kid {
				eligible = append(eligible, k)
			}
		}
		if kid == "" && len(eligible) != 1 {
			return nil, false
		}
		if len(eligible) == 0 {
			return nil, false
		}
		pub, err := parseRSAPublicJWK(eligible[0])
		if err != nil {
			return nil, false
		}
		return pub, true
	}

	m.metaMu.Lock()
	cachedJWKS := m.jwks
	m.metaMu.Unlock()
	if k, ok := pick(cachedJWKS); ok {
		return k, nil
	}

	meta, err := m.discover(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, meta.JWKSURI, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch ChatGPT JWKS: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, FormatSIWCError(resp.StatusCode, body)
	}
	var doc jwksDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("parse ChatGPT JWKS: %w", err)
	}
	m.metaMu.Lock()
	m.jwks = &doc
	m.metaMu.Unlock()
	if k, ok := pick(&doc); ok {
		return k, nil
	}
	return nil, errors.New("no matching RSA signing key found in ChatGPT JWKS")
}

func parseRSAPublicJWK(k jwkKey) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil || len(nb) == 0 {
		return nil, errors.New("RSA JWK modulus invalid")
	}
	n := new(big.Int).SetBytes(nb)
	if n.BitLen() < 2048 {
		return nil, errors.New("RSA JWK modulus < 2048 bits")
	}
	eb, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil || len(eb) == 0 || len(eb) > 4 {
		return nil, errors.New("RSA JWK exponent invalid")
	}
	var e uint64
	for _, b := range eb {
		e = (e << 8) | uint64(b)
	}
	if e < 3 || e > 1<<31-1 {
		return nil, errors.New("RSA JWK exponent out of range")
	}
	return &rsa.PublicKey{N: n, E: int(e)}, nil
}

func audienceIncludes(aud any, clientID string) bool {
	switch v := aud.(type) {
	case string:
		return v == clientID
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

// mergeRefreshedAccount copies only the fields a token refresh owns from the
// refreshed record onto the freshly re-read store record. Every user- or
// sign-in-controlled field (ID, Subject, ClientID, HostID, AuthMode, Active,
// Disabled, Priority) keeps its current value, so a disable/reorder made
// while the refresh was in flight is never reverted.
//
// Copied unconditionally: Status, Scopes, SharingEnabled, AccessToken,
// RefreshToken, ExpiresAt, EarliestRefreshAt, UpdatedAt. Copied only when
// non-empty: Email, Name, ChatGPTAccountID, PlanType — the refresh path
// fills those only when the upstream response carries them, so an empty
// value must not wipe an enrichment a peer process wrote meanwhile.
//
// On the grant-error path the same list applies with the tokens already
// cleared and Status set to reauth_required.
func mergeRefreshedAccount(fresh, refreshed Account) Account {
	if refreshed.Email != "" {
		fresh.Email = refreshed.Email
	}
	if refreshed.Name != "" {
		fresh.Name = refreshed.Name
	}
	if refreshed.ChatGPTAccountID != "" {
		fresh.ChatGPTAccountID = refreshed.ChatGPTAccountID
	}
	if refreshed.PlanType != "" {
		fresh.PlanType = refreshed.PlanType
	}
	fresh.Status = refreshed.Status
	fresh.Scopes = refreshed.Scopes
	fresh.SharingEnabled = refreshed.SharingEnabled
	fresh.AccessToken = refreshed.AccessToken
	fresh.RefreshToken = refreshed.RefreshToken
	fresh.ExpiresAt = refreshed.ExpiresAt
	fresh.EarliestRefreshAt = refreshed.EarliestRefreshAt
	fresh.UpdatedAt = refreshed.UpdatedAt
	return fresh
}

// needsRefresh decides whether a token exchange is required for acc.
// A forced refresh (upstream rejected the token, e.g. a 401 before local
// expiry) bypasses the earliest_refresh_at gate; only the stale-token dedupe
// applies (a concurrent caller may already have rotated it). A non-forced
// call keeps serving the cached token while the provider forbids refreshing
// (earliest_refresh_at in the future) or it is outside the 5-minute expiry
// window — hammering the endpoint early can flag the refresh token as reused.
func (m *SIWCManager) needsRefresh(acc Account, force bool, staleToken []string) bool {
	nowMs := m.now().UnixMilli()
	if force {
		if len(staleToken) > 0 && staleToken[0] != "" && acc.AccessToken != staleToken[0] && acc.ExpiresAt > nowMs+int64((5*time.Minute).Milliseconds()) {
			return false
		}
		return true
	}
	if acc.EarliestRefreshAt > nowMs && acc.ExpiresAt > nowMs {
		return false
	}
	return acc.ExpiresAt <= nowMs+int64((5*time.Minute).Milliseconds())
}

// lockAccountRefresh takes the cross-process lock that guards one account's
// refresh-token exchange. The lock file sits next to the store and is named
// <store>.refresh-<sha256(accountID)[:16]>.lock — the raw account ID never
// appears in a file name, only a truncated SHA-256 of it. The bounded wait
// keeps a stuck peer from blocking this account forever.
//
// Lock order: this lock is taken AFTER the per-account refresh mutex and
// BEFORE the store lock (see the lock order on SIWCManager).
func (m *SIWCManager) lockAccountRefreshFile(ctx context.Context, accountID string) (func(), error) {
	sum := sha256.Sum256([]byte(accountID))
	path := fmt.Sprintf("%s.refresh-%x.lock", m.path, sum[:8])
	release, err := filelock.Acquire(ctx, path, storeLockTimeout)
	if err != nil {
		return nil, fmt.Errorf("acquire refresh lock for account %s: %w", accountID, err)
	}
	return release, nil
}

// exchangeTimeout bounds one refresh-token exchange. The exchange runs
// outside the store lock, but it still holds the per-account refresh lock,
// so it must not hang forever: cap it at 20s, or the HTTP client timeout
// when that is shorter.
func (m *SIWCManager) exchangeTimeout() time.Duration {
	const max = 20 * time.Second
	if m.httpClient != nil && m.httpClient.Timeout > 0 && m.httpClient.Timeout < max {
		return m.httpClient.Timeout
	}
	return max
}

// lockStore acquires the cross-process advisory lock guarding the accounts
// store (CLI and gateway share the same file). Same-process callers join an
// existing hold (the process already owns the flock; m.mu serializes the
// actual read→modify→write), so a user edit is never blocked behind a slow
// token exchange. Never call this while holding m.mu (see the lock order on
// SIWCManager). The returned release must be called exactly once.
func (m *SIWCManager) lockStore(ctx context.Context) (func(), error) {
	m.storeLockMu.Lock()
	if m.storeLockDepth > 0 {
		m.storeLockDepth++
		m.storeLockMu.Unlock()
		return m.unlockStore, nil
	}
	release, err := filelock.Acquire(ctx, m.path+".lock", storeLockTimeout)
	if err != nil {
		m.storeLockMu.Unlock()
		return nil, err
	}
	m.storeLockDepth = 1
	m.storeLockRelease = release
	m.storeLockMu.Unlock()
	return m.unlockStore, nil
}

func (m *SIWCManager) unlockStore() {
	m.storeLockMu.Lock()
	if m.storeLockDepth <= 0 {
		depth := m.storeLockDepth
		m.storeLockMu.Unlock()
		log.Printf("[siwc] warning: unlockStore called without a matching lockStore (depth=%d)", depth)
		return
	}
	m.storeLockDepth--
	if m.storeLockDepth > 0 {
		m.storeLockMu.Unlock()
		return
	}
	release := m.storeLockRelease
	m.storeLockRelease = nil
	m.storeLockMu.Unlock()
	release()
}

// updateStore runs one read→modify→write cycle on the store with the
// cross-process lock held and m.mu serializing the cycle; fn receives the
// document re-read inside the lock, so concurrent writers (including other
// processes) can never be overwritten with a stale snapshot. fn must not
// block on other manager locks: it runs under m.mu.
func (m *SIWCManager) updateStore(fn func(accountStoreFile) (accountStoreFile, error)) error {
	release, err := m.lockStore(context.Background())
	if err != nil {
		return err
	}
	defer release()
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, err := m.readStoreLocked()
	if err != nil {
		return err
	}
	doc, err = fn(doc)
	if err != nil {
		return err
	}
	return m.writeStoreLocked(doc)
}

func (m *SIWCManager) readLocked() ([]Account, error) {
	doc, err := m.readStoreLocked()
	return doc.Accounts, err
}

// readStoreLocked returns the whole store document (accounts + pool config).
// Callers must hold m.mu.
func (m *SIWCManager) readStoreLocked() (accountStoreFile, error) {
	info, err := os.Lstat(m.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return accountStoreFile{Version: 1}, nil
		}
		return accountStoreFile{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return accountStoreFile{}, fmt.Errorf("refusing symlink ChatGPT accounts store: %s", m.path)
	}
	raw, err := os.ReadFile(m.path)
	if err != nil {
		return accountStoreFile{}, err
	}
	var doc accountStoreFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return accountStoreFile{}, fmt.Errorf("parse ChatGPT accounts store: %w", err)
	}
	return doc, nil
}

// writeLocked persists accounts while preserving the stored pool config, so
// Activate/Remove/sign-in/refresh can never silently drop pool settings.
// The caller must hold the store file lock (lockStore) and m.mu.
func (m *SIWCManager) writeLocked(accounts []Account) error {
	doc, err := m.readStoreLocked()
	if err != nil {
		return err
	}
	doc.Version = 1
	doc.Accounts = accounts
	return m.writeStoreLocked(doc)
}

func (m *SIWCManager) writeStoreLocked(doc accountStoreFile) error {
	if m.storeWriteFailHook != nil {
		if err := m.storeWriteFailHook(); err != nil {
			return err
		}
	}
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0o700)
	}
	if info, err := os.Lstat(m.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink ChatGPT accounts store: %s", m.path)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".chatgpt-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	// Flush to disk before the atomic rename so a power loss cannot leave the
	// store truncated or missing freshly rotated refresh tokens.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, m.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func summarize(a Account) AccountSummary {
	return AccountSummary{
		ID:             a.ID,
		Email:          a.Email,
		Name:           a.Name,
		AuthMode:       normalizeAuthMode(a.AuthMode),
		PlanType:       a.PlanType,
		Status:         a.Status,
		SharingEnabled: a.SharingEnabled,
		Active:         a.Active,
		Disabled:       a.Disabled,
		Priority:       a.Priority,
		ExpiresAt:      a.ExpiresAt,
		UpdatedAt:      a.UpdatedAt,
	}
}

type SIWCError struct {
	Code    string
	Message string
}

func (e *SIWCError) Error() string { return e.Message }

func FormatSIWCError(status int, body []byte) error {
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	code := extractSIWCCode(parsed)
	code = strings.Replace(code, "subscription_sharing_v2_", "subscription_sharing_", 1)
	desc := sanitizeOAuthDescription(extractOAuthDescription(parsed))
	if siwcGrantErrors[code] {
		msg := "ChatGPT session expired or revoked; please sign in again."
		if desc != "" {
			msg += " (" + desc + ")"
		}
		return &SIWCError{Code: code, Message: msg}
	}
	if msg, ok := siwcErrorMessages[code]; ok {
		return &SIWCError{Code: code, Message: fmt.Sprintf("%s (%s)", msg, code)}
	}
	msg := fmt.Sprintf("ChatGPT request failed (HTTP %d)", status)
	if code != "" {
		msg = fmt.Sprintf("ChatGPT request failed (HTTP %d, %s)", status, code)
	}
	if desc != "" {
		msg += ": " + desc
	}
	return &SIWCError{Code: code, Message: msg}
}

// FormatCallbackError reports an error returned on the OAuth redirect itself
// (before any token exchange), keeping the real code visible.
func FormatCallbackError(code, description string) error {
	code = strings.TrimSpace(code)
	if mapped, ok := siwcErrorMessages[code]; ok {
		return &SIWCError{Code: code, Message: fmt.Sprintf("%s (%s)", mapped, code)}
	}
	msg := "ChatGPT authorization callback returned error"
	if code != "" {
		msg += " (" + code + ")"
	}
	if desc := sanitizeOAuthDescription(description); desc != "" {
		msg += ": " + desc
	}
	msg += "; please try signing in again."
	return &SIWCError{Code: code, Message: msg}
}

// FormatTokenExchangeError reports a failed code→token or refresh exchange
// with the real HTTP status and OAuth error code — never the misleading
// blanket "session expired or revoked" for a first-time sign-in.
func FormatTokenExchangeError(status int, body []byte) error {
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	code := extractSIWCCode(parsed)
	desc := sanitizeOAuthDescription(extractOAuthDescription(parsed))
	if mapped, ok := siwcErrorMessages[code]; ok {
		return &SIWCError{Code: code, Message: fmt.Sprintf("%s (%s)", mapped, code)}
	}
	msg := fmt.Sprintf("ChatGPT token exchange rejected (HTTP %d", status)
	if code != "" {
		msg += ", " + code
	}
	msg += ")"
	if desc != "" {
		msg += ": " + desc
	}
	msg += "; please try signing in again."
	return &SIWCError{Code: code, Message: msg}
}

func extractOAuthDescription(v any) string {
	cur := v
	for i := 0; i < 4; i++ {
		m, ok := cur.(map[string]any)
		if !ok {
			break
		}
		if d, ok := m["error_description"].(string); ok && strings.TrimSpace(d) != "" {
			return d
		}
		if next, exists := m["error"]; exists {
			if s, ok := next.(string); ok && s != "" {
				return ""
			}
			cur = next
			continue
		}
		if next, exists := m["detail"]; exists {
			cur = next
			continue
		}
		break
	}
	return ""
}

// sanitizeOAuthDescription strips control characters and caps length so an
// upstream description can never inject terminal escapes or flood logs.
func sanitizeOAuthDescription(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > 180 {
		s = s[:180]
	}
	return s
}

func extractSIWCCode(v any) string {
	cur := v
	for i := 0; i < 4; i++ {
		m, ok := cur.(map[string]any)
		if !ok {
			break
		}
		if next, exists := m["error"]; exists {
			cur = next
			continue
		}
		if next, exists := m["detail"]; exists {
			cur = next
			continue
		}
		if c, ok := m["code"].(string); ok {
			return c
		}
		break
	}
	if s, ok := cur.(string); ok {
		return s
	}
	return ""
}

func OpenExternalURL(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func randomBase64URL(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate secure random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomUUIDv4() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate secure random bytes: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func s256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func subjectHash(sub string) string {
	sum := sha256.Sum256([]byte(sub))
	return fmt.Sprintf("%x", sum[:])
}
