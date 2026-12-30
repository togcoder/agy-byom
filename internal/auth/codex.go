package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Codex CLI OAuth ("Sign in with ChatGPT" as used by the official Codex CLI).
// Unlike SIWC subscription sharing, this flow works on Free/Plus/Pro accounts
// and talks to the ChatGPT backend (chatgpt.com/backend-api/codex) instead of
// the metered api.openai.com. Parameters mirror the official codex_cli_rs
// client (see also decolua/9router's codex provider).
const (
	AuthModeCodex = "codex"
	AuthModeSIWC  = "siwc"

	CodexOAuthClientID  = "app_EMoamEEZ73f0CkXaXp7hrann"
	CodexCallbackAddr   = "127.0.0.1:1455"
	CodexRedirectURI    = "http://localhost:1455/auth/callback"
	DefaultCodexBaseURL = "https://chatgpt.com/backend-api/codex"
	CodexCLIVersion     = "0.177.3"
	CodexOriginator     = "codex_cli_rs"
)

// firstNonEmpty returns the first non-empty string (JWT claim fallbacks).
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// normalizeAuthMode maps legacy rows (no mode stored) to SIWC and validates
// explicit values. Empty input defaults to codex for new sign-ins.
func normalizeAuthMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case AuthModeCodex:
		return AuthModeCodex
	case AuthModeSIWC:
		return AuthModeSIWC
	case "":
		return AuthModeSIWC // legacy stored accounts predate dual-mode
	default:
		return AuthModeSIWC
	}
}

// TokenInfo carries everything callers need to reach the right backend with
// the right headers for one account.
type TokenInfo struct {
	AccessToken      string
	ChatGPTAccountID string
	AuthMode         string // codex | siwc
	Account          AccountSummary
}

// TokenForAccount returns a valid access token plus routing metadata for
// accountID (or the active account when empty), refreshing near expiry.
func (m *SIWCManager) TokenForAccount(ctx context.Context, accountID string) (TokenInfo, error) {
	return m.tokenForAccount(ctx, accountID, false)
}

// RefreshTokenForAccount forces a refresh (after an upstream 401) unless a
// concurrent caller already rotated the token away from staleToken.
func (m *SIWCManager) RefreshTokenForAccount(ctx context.Context, accountID, staleToken string) (TokenInfo, error) {
	return m.tokenForAccount(ctx, accountID, true, staleToken)
}

// ChatGPTModelInfo is the normalized, secret-free model metadata surfaced to
// CLI/API/UI for both Codex backend and SIWC /models responses.
type ChatGPTModelInfo struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	ContextWindow    int      `json:"contextWindow,omitempty"`
	MaxTokens        int      `json:"maxTokens,omitempty"`
	Reasoning        bool     `json:"reasoning"`
	ReasoningEfforts []string `json:"reasoningEfforts,omitempty"`
	DefaultEffort    string   `json:"defaultEffort,omitempty"`
	Inputs           []string `json:"inputs,omitempty"`
}

// ApplyCodexHeaders stamps the headers the ChatGPT Codex backend expects from
// the official CLI. accountID/sessionID may be empty (header then omitted).
func ApplyCodexHeaders(req *http.Request, accountID, sessionID string) {
	ver := ResolveCodexCLIVersion()
	req.Header.Set("originator", CodexOriginator)
	req.Header.Set("User-Agent", CodexOriginator+"/"+ver)
	req.Header.Set("version", ver)
	if sessionID != "" {
		req.Header.Set("session_id", sessionID)
	}
	if accountID != "" {
		req.Header.Set("ChatGPT-Account-ID", accountID)
	}
}

type openAIJWTClaims struct {
	Subject          string
	Email            string
	Name             string
	ChatGPTAccountID string
	PlanType         string
	ExpUnix          int64
}

// extractOpenAIJWTClaims decodes the JWT payload for metadata only (account
// id, plan, email, expiry). The signature is NOT verified here — these claims
// never grant access; the token itself was issued over verified TLS OAuth.
func extractOpenAIJWTClaims(token string) openAIJWTClaims {
	var out openAIJWTClaims
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return out
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return out
	}
	var claims struct {
		Sub   string  `json:"sub"`
		Email string  `json:"email"`
		Name  string  `json:"name"`
		Exp   float64 `json:"exp"`
		Auth  struct {
			ChatGPTAccountID string `json:"chatgpt_account_id"`
			ChatGPTPlanType  string `json:"chatgpt_plan_type"`
		} `json:"https://api.openai.com/auth"`
		Profile struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		} `json:"https://api.openai.com/profile"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return out
	}
	out.Subject = claims.Sub
	out.Email = claims.Email
	if out.Email == "" {
		out.Email = claims.Profile.Email
	}
	out.Name = claims.Name
	if out.Name == "" {
		out.Name = claims.Profile.Name
	}
	out.ChatGPTAccountID = claims.Auth.ChatGPTAccountID
	out.PlanType = claims.Auth.ChatGPTPlanType
	out.ExpUnix = int64(claims.Exp)
	return out
}

// ParseChatGPTModels normalizes both model list shapes:
//   - Codex backend: {"models":[{slug, display_name, visibility, context_window,
//     default_reasoning_level, supported_reasoning_efforts, input_modalities}]}
//   - OpenAI /v1/models: {"data":[{id, display_name?, name?}]} (gpt-/o3/o4/codex only)
func ParseChatGPTModels(raw []byte) ([]ChatGPTModelInfo, error) {
	var doc struct {
		Models []struct {
			Slug                      string          `json:"slug"`
			ID                        string          `json:"id"`
			DisplayName               string          `json:"display_name"`
			Name                      string          `json:"name"`
			Visibility                string          `json:"visibility"`
			ContextWindow             int             `json:"context_window"`
			MaxOutputTokens           int             `json:"max_output_tokens"`
			MaxTokens                 int             `json:"max_tokens"`
			DefaultReasoningLevel     string          `json:"default_reasoning_level"`
			SupportedReasoningEfforts json.RawMessage `json:"supported_reasoning_efforts"`
			SupportedReasoningLevels  json.RawMessage `json:"supported_reasoning_levels"`
			InputModalities           []string        `json:"input_modalities"`
		} `json:"models"`
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("invalid /models JSON from ChatGPT")
	}

	seen := map[string]bool{}
	out := make([]ChatGPTModelInfo, 0, len(doc.Models)+len(doc.Data))
	for _, m := range doc.Models {
		vis := strings.ToLower(strings.TrimSpace(m.Visibility))
		if vis == "hide" || vis == "hidden" {
			continue
		}
		id := strings.TrimSpace(m.Slug)
		if id == "" {
			id = strings.TrimSpace(m.ID)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = strings.TrimSpace(m.Name)
		}
		if name == "" {
			name = id
		}
		maxOut := m.MaxOutputTokens
		if maxOut == 0 {
			maxOut = m.MaxTokens
		}
		info := ChatGPTModelInfo{
			ID:            id,
			Name:          name,
			ContextWindow: m.ContextWindow,
			MaxTokens:     maxOut,
			DefaultEffort: strings.ToLower(strings.TrimSpace(m.DefaultReasoningLevel)),
		}
		info.ReasoningEfforts = parseReasoningEfforts(m.SupportedReasoningEfforts)
		if len(info.ReasoningEfforts) == 0 {
			// Live Codex backend names the field supported_reasoning_levels.
			info.ReasoningEfforts = parseReasoningEfforts(m.SupportedReasoningLevels)
		}
		info.Reasoning = len(info.ReasoningEfforts) > 0 || info.DefaultEffort != ""
		if info.DefaultEffort == "" && len(info.ReasoningEfforts) > 0 {
			info.DefaultEffort = info.ReasoningEfforts[len(info.ReasoningEfforts)-1]
		}
		for _, mod := range m.InputModalities {
			mod = strings.ToLower(strings.TrimSpace(mod))
			if mod == "text" || mod == "image" || mod == "audio" || mod == "video" {
				info.Inputs = append(info.Inputs, mod)
			}
		}
		if len(info.Inputs) == 0 {
			info.Inputs = []string{"text", "image"}
		}
		out = append(out, info)
	}
	for _, m := range doc.Data {
		id := strings.TrimSpace(m.ID)
		low := strings.ToLower(id)
		if id == "" || seen[id] {
			continue
		}
		if !(strings.HasPrefix(low, "gpt-") || strings.HasPrefix(low, "o3") || strings.HasPrefix(low, "o4") || strings.Contains(low, "codex")) {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = strings.TrimSpace(m.Name)
		}
		if name == "" {
			name = id
		}
		out = append(out, ChatGPTModelInfo{ID: id, Name: name, Reasoning: true, Inputs: []string{"text", "image"}})
	}
	return out, nil
}

// parseReasoningEfforts accepts ["low","medium"] or [{"effort":"low"},…].
func parseReasoningEfforts(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var strs []string
	if json.Unmarshal(raw, &strs) == nil {
		var out []string
		for _, s := range strs {
			if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	var objs []struct {
		Effort string `json:"effort"`
	}
	if json.Unmarshal(raw, &objs) == nil {
		var out []string
		for _, o := range objs {
			if s := strings.ToLower(strings.TrimSpace(o.Effort)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// ImportCodexAuthFile imports an existing Codex CLI login (~/.codex/auth.json)
// into the vault. path=="" resolves to the default location; the HTTP API only
// ever passes "" (never a client-supplied path).
func (m *SIWCManager) ImportCodexAuthFile(path string) (AccountSummary, error) {
	if strings.TrimSpace(path) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return AccountSummary{}, fmt.Errorf("resolve home directory: %w", err)
		}
		path = filepath.Join(home, ".codex", "auth.json")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AccountSummary{}, fmt.Errorf("no Codex CLI login found at %s; run `codex login` first or use Sign in (Codex OAuth) instead", path)
		}
		return AccountSummary{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return AccountSummary{}, fmt.Errorf("refusing symlink Codex auth file: %s", path)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return AccountSummary{}, fmt.Errorf("unexpected Codex auth file at %s", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return AccountSummary{}, err
	}
	var doc struct {
		AuthMode     string `json:"auth_mode"`
		OpenAIAPIKey string `json:"OPENAI_API_KEY"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		AccountID    string `json:"account_id"`
		LastRefresh  string `json:"last_refresh"`
		Tokens       *struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			IDToken      string `json:"id_token"`
			AccountID    string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return AccountSummary{}, fmt.Errorf("parse Codex auth file: %w", err)
	}
	accessToken, refreshToken, idToken, accountID := doc.AccessToken, doc.RefreshToken, doc.IDToken, doc.AccountID
	if doc.Tokens != nil {
		if doc.Tokens.AccessToken != "" {
			accessToken = doc.Tokens.AccessToken
		}
		if doc.Tokens.RefreshToken != "" {
			refreshToken = doc.Tokens.RefreshToken
		}
		if doc.Tokens.IDToken != "" {
			idToken = doc.Tokens.IDToken
		}
		if doc.Tokens.AccountID != "" {
			accountID = doc.Tokens.AccountID
		}
	}
	if strings.TrimSpace(accessToken) == "" {
		if strings.TrimSpace(doc.OpenAIAPIKey) != "" {
			return AccountSummary{}, errors.New("found API key mode in ~/.codex/auth.json (no ChatGPT OAuth tokens); click Sign in (Codex OAuth) instead, or add the key via `agy-byom add-provider --preset openai-responses --api-key-env OPENAI_API_KEY --sync`")
		}
		return AccountSummary{}, errors.New("no ChatGPT OAuth access token in Codex auth file; run `codex login` first or use Sign in (Codex OAuth)")
	}

	claims := extractOpenAIJWTClaims(accessToken)
	idClaims := extractOpenAIJWTClaims(idToken)
	subject := firstNonEmpty(claims.Subject, idClaims.Subject)
	email := firstNonEmpty(claims.Email, idClaims.Email)
	name := firstNonEmpty(claims.Name, idClaims.Name)
	accountID = firstNonEmpty(accountID, claims.ChatGPTAccountID, idClaims.ChatGPTAccountID)
	plan := firstNonEmpty(claims.PlanType, idClaims.PlanType)
	// Never store the raw token as Subject: a later refresh may return an
	// id_token with the real sub and the mismatch check would then fail.
	// Hash the best stable identity we have for the row ID only.
	hashKey := firstNonEmpty(subject, accountID, email, accessToken)
	nowMs := m.now().UnixMilli()
	expiresAt := nowMs + int64((55 * time.Minute).Milliseconds())
	if exp := claims.ExpUnix; exp > 0 {
		expiresAt = exp * 1000
	} else if idClaims.ExpUnix > 0 {
		expiresAt = idClaims.ExpUnix * 1000
	}

	acc := Account{
		ID:               "chatgpt-codex-" + subjectHash(hashKey)[:10],
		Email:            email,
		Name:             name,
		Subject:          subject,
		ClientID:         CodexOAuthClientID,
		AuthMode:         AuthModeCodex,
		ChatGPTAccountID: accountID,
		PlanType:         plan,
		Status:           "connected",
		Scopes:           []string{"openid", "profile", "email", "offline_access"},
		SharingEnabled:   true, // Codex backend uses the subscription directly
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		ExpiresAt:        expiresAt,
		UpdatedAt:        m.now().UTC(),
	}

	release, err := m.lockStore(context.Background())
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
		if (subject != "" && accounts[i].Subject == subject) || accounts[i].ID == acc.ID {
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

// FetchModels lists the models available to one ChatGPT account on its proper
// backend (Codex: chatgpt.com/backend-api/codex/models; SIWC: resource /models),
// retrying once through a forced refresh on 401.
func (m *SIWCManager) FetchModels(ctx context.Context, accountID string) ([]ChatGPTModelInfo, AccountSummary, error) {
	var ti TokenInfo
	var err error
	if accountID == "" {
		// Pool mode: pick any enabled, non-cooling account.
		ti, err = m.SelectPoolCandidate(ctx, "", "", nil)
	} else {
		ti, err = m.TokenForAccount(ctx, accountID)
	}
	if err != nil {
		return nil, AccountSummary{}, err
	}
	endpoint := strings.TrimRight(m.resourceURL, "/") + "/models"
	if ti.AuthMode == AuthModeCodex {
		endpoint = strings.TrimRight(m.codexBaseURL, "/") + "/models?client_version=" + ResolveCodexCLIVersion()
	}

	fetch := func(token string) (int, []byte, error) {
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if rerr != nil {
			return 0, nil, rerr
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if ti.AuthMode == AuthModeCodex {
			ApplyCodexHeaders(req, ti.ChatGPTAccountID, "")
		}
		resp, derr := m.httpClient.Do(req)
		if derr != nil {
			return 0, nil, fmt.Errorf("fetch ChatGPT models: %w", derr)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		return resp.StatusCode, body, nil
	}

	status, body, err := fetch(ti.AccessToken)
	if err != nil {
		return nil, ti.Account, err
	}
	if status == http.StatusUnauthorized {
		ti, err = m.RefreshTokenForAccount(ctx, ti.Account.ID, ti.AccessToken)
		if err != nil {
			return nil, ti.Account, err
		}
		status, body, err = fetch(ti.AccessToken)
		if err != nil {
			return nil, ti.Account, err
		}
	}
	if status >= 400 {
		return nil, ti.Account, FormatSIWCError(status, body)
	}
	models, err := ParseChatGPTModels(body)
	if err != nil {
		return nil, ti.Account, err
	}
	return models, ti.Account, nil
}
