package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// unsignedJWT builds a metadata-only JWT (extractOpenAIJWTClaims never checks
// signatures). Tests that need a verified ID token use signTestJWT instead.
func unsignedJWT(claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT"})
	pl, _ := json.Marshal(claims)
	return base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pl) + ".c2ln"
}

type codexTestIssuer struct {
	srv          *httptest.Server
	privKey      *rsa.PrivateKey
	mu           sync.Mutex
	exchangeForm url.Values
	refreshForm  url.Values
	refreshCount int
	// refreshIDSub, when set, makes refresh responses include a signed ID
	// token with this subject (missing-subject import safety test).
	refreshIDSub string
}

func (f *codexTestIssuer) signJWT(claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	pl, _ := json.Marshal(claims)
	body := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pl)
	sum := sha256.Sum256([]byte(body))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.privKey, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return body + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func newCodexTestIssuer(t *testing.T) *codexTestIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	f := &codexTestIssuer{privKey: key}
	nB64 := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())

	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 f.srv.URL,
				"authorization_endpoint": f.srv.URL + "/oauth/authorize",
				"token_endpoint":         f.srv.URL + "/oauth/token",
				"jwks_uri":               f.srv.URL + "/jwks.json",
			})
		case "/jwks.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1", "n": nB64, "e": eB64,
				}},
			})
		case "/oauth/token":
			_ = r.ParseForm()
			now := time.Now().Unix()
			f.mu.Lock()
			defer f.mu.Unlock()
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				f.exchangeForm = r.Form
				// Account id / plan live in the ID token here (9router shape);
				// the access token carries only sub + exp.
				idTok := f.signJWT(map[string]any{
					"iss": f.srv.URL, "sub": "codex-user-1", "aud": CodexOAuthClientID,
					"email": "free@example.com", "name": "Free User",
					"iat": now, "exp": now + 3600,
					"https://api.openai.com/auth": map[string]any{
						"chatgpt_account_id": "acct_id_token",
						"chatgpt_plan_type":  "free",
					},
				})
				accessToken := unsignedJWT(map[string]any{
					"sub": "codex-user-1", "exp": now + 3600,
				})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": accessToken, "refresh_token": "rt_codex_1",
					"id_token": idTok, "token_type": "Bearer", "expires_in": 3600,
				})
			case "refresh_token":
				f.refreshForm = r.Form
				f.refreshCount++
				resp := map[string]any{
					"access_token":  "at_codex_refreshed",
					"refresh_token": "rt_codex_2",
					"token_type":    "Bearer",
					"expires_in":    3600,
				}
				if f.refreshIDSub != "" {
					resp["id_token"] = f.signJWT(map[string]any{
						"iss": f.srv.URL, "sub": f.refreshIDSub, "aud": CodexOAuthClientID,
						"iat": now, "exp": now + 3600,
					})
				}
				_ = json.NewEncoder(w).Encode(resp)
			default:
				http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestCodexSignInFlow(t *testing.T) {
	issuer := newCodexTestIssuer(t)
	mgr := NewSIWCManager(filepath.Join(t.TempDir(), "chatgpt.json"), issuer.srv.Client())
	mgr.SetIssuerForTest(issuer.srv.URL)
	mgr.SetCodexCallbackAddrForTest("127.0.0.1:0")

	var authorizeQuery url.Values
	summary, err := mgr.StartSignInWithMode(context.Background(), "", false, AuthModeCodex, func(authURL string) error {
		u, perr := url.Parse(authURL)
		if perr != nil {
			return perr
		}
		authorizeQuery = u.Query()
		cb := q2callback(u.Query())
		go func() {
			resp, gerr := http.Get(cb)
			if gerr == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("StartSignInWithMode(codex): %v", err)
	}

	// Authorize params must mirror the official Codex CLI client.
	if got := authorizeQuery.Get("client_id"); got != CodexOAuthClientID {
		t.Fatalf("client_id = %q", got)
	}
	if authorizeQuery.Get("resource") != "" || authorizeQuery.Get("nonce") != "" || authorizeQuery.Get("ext_agent_host_id") != "" {
		t.Fatalf("codex authorize must not send resource/nonce/ext_agent_host_id: %v", authorizeQuery)
	}
	if authorizeQuery.Get("id_token_add_organizations") != "true" ||
		authorizeQuery.Get("codex_cli_simplified_flow") != "true" ||
		authorizeQuery.Get("originator") != CodexOriginator {
		t.Fatalf("missing codex flow params: %v", authorizeQuery)
	}
	if authorizeQuery.Get("scope") != "openid profile email offline_access" {
		t.Fatalf("scope = %q", authorizeQuery.Get("scope"))
	}
	if authorizeQuery.Get("code_challenge_method") != "S256" || authorizeQuery.Get("code_challenge") == "" {
		t.Fatalf("missing PKCE: %v", authorizeQuery)
	}

	// Token exchange must omit resource and use the fixed Codex client id.
	issuer.mu.Lock()
	form := issuer.exchangeForm
	issuer.mu.Unlock()
	if form.Get("resource") != "" {
		t.Fatalf("codex token exchange must not send resource: %v", form)
	}
	if form.Get("client_id") != CodexOAuthClientID || form.Get("code_verifier") == "" {
		t.Fatalf("bad exchange form: %v", form)
	}

	if summary.AuthMode != AuthModeCodex || !summary.Active || !summary.SharingEnabled {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if summary.Email != "free@example.com" || summary.PlanType != "free" {
		t.Fatalf("claims not extracted from id_token: %+v", summary)
	}
	if !strings.HasPrefix(summary.ID, "chatgpt-codex-") {
		t.Fatalf("unexpected account id: %q", summary.ID)
	}

	ti, err := mgr.TokenForAccount(context.Background(), summary.ID)
	if err != nil {
		t.Fatalf("TokenForAccount: %v", err)
	}
	if ti.AuthMode != AuthModeCodex || ti.ChatGPTAccountID != "acct_id_token" {
		t.Fatalf("TokenInfo missing codex routing metadata: %+v", ti)
	}

	// Force a refresh: it must omit resource too.
	ti2, err := mgr.RefreshTokenForAccount(context.Background(), summary.ID, ti.AccessToken)
	if err != nil {
		t.Fatalf("RefreshTokenForAccount: %v", err)
	}
	if ti2.AccessToken != "at_codex_refreshed" {
		t.Fatalf("refresh token = %q", ti2.AccessToken)
	}
	issuer.mu.Lock()
	rform := issuer.refreshForm
	issuer.mu.Unlock()
	if rform.Get("resource") != "" || rform.Get("client_id") != CodexOAuthClientID {
		t.Fatalf("bad codex refresh form: %v", rform)
	}
}

func q2callback(q url.Values) string {
	return q.Get("redirect_uri") + "?code=codex_code_1&state=" + url.QueryEscape(q.Get("state"))
}

// Access-token fallback: when the token response has no id_token, subject and
// account metadata come from the access token claims.
func TestCodexSignInAccessTokenFallback(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	_ = key
	var issuerURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 issuerURL,
				"authorization_endpoint": issuerURL + "/oauth/authorize",
				"token_endpoint":         issuerURL + "/oauth/token",
				"jwks_uri":               issuerURL + "/jwks.json",
			})
		case "/oauth/token":
			now := time.Now().Unix()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": unsignedJWT(map[string]any{
					"sub": "codex-user-2", "exp": now + 3600,
					"https://api.openai.com/auth": map[string]any{
						"chatgpt_account_id": "acct_access_token",
						"chatgpt_plan_type":  "plus",
					},
					"https://api.openai.com/profile": map[string]any{"email": "plus@example.com"},
				}),
				"refresh_token": "rt_x",
				// No id_token, no expires_in: both must be tolerated.
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	issuerURL = srv.URL

	mgr := NewSIWCManager(filepath.Join(t.TempDir(), "chatgpt.json"), srv.Client())
	mgr.SetIssuerForTest(issuerURL)
	mgr.SetCodexCallbackAddrForTest("127.0.0.1:0")
	summary, err := mgr.StartSignInWithMode(context.Background(), "", false, AuthModeCodex, func(authURL string) error {
		u, _ := url.Parse(authURL)
		go func() {
			resp, gerr := http.Get(q2callback(u.Query()))
			if gerr == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("codex sign-in without id_token: %v", err)
	}
	if summary.Email != "plus@example.com" || summary.PlanType != "plus" {
		t.Fatalf("access-token claims not used: %+v", summary)
	}
	ti, err := mgr.TokenForAccount(context.Background(), "")
	if err != nil || ti.ChatGPTAccountID != "acct_access_token" {
		t.Fatalf("TokenInfo: %+v err=%v", ti, err)
	}
	if ti.Account.ExpiresAt <= time.Now().UnixMilli() {
		t.Fatalf("expiry not inferred from JWT exp: %+v", ti.Account)
	}
}

func writeCodexAuthFile(t *testing.T, dir string, doc map[string]any) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "auth.json")
	raw, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write auth file: %v", err)
	}
	return path
}

func TestImportCodexAuthFileNestedAndFlat(t *testing.T) {
	now := time.Now().Unix()
	at := unsignedJWT(map[string]any{
		"sub": "import-user", "exp": now + 3600,
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct_nested", "chatgpt_plan_type": "free",
		},
		"https://api.openai.com/profile": map[string]any{"email": "nested@example.com"},
	})
	dir := t.TempDir()
	mgr := NewSIWCManager(filepath.Join(dir, "chatgpt.json"), nil)

	nested := writeCodexAuthFile(t, dir, map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"access_token": at, "refresh_token": "rt_nested", "account_id": "acct_nested",
		},
	})
	acc, err := mgr.ImportCodexAuthFile(nested)
	if err != nil {
		t.Fatalf("import nested: %v", err)
	}
	if acc.AuthMode != AuthModeCodex || acc.Email != "nested@example.com" || acc.PlanType != "free" || !acc.Active {
		t.Fatalf("nested import summary: %+v", acc)
	}

	// Flat shape with the same subject must upsert, not duplicate.
	flat := writeCodexAuthFile(t, filepath.Join(dir, "flat"), map[string]any{
		"access_token": at, "refresh_token": "rt_flat", "account_id": "acct_nested",
	})
	acc2, err := mgr.ImportCodexAuthFile(flat)
	if err != nil {
		t.Fatalf("import flat: %v", err)
	}
	if acc2.ID != acc.ID {
		t.Fatalf("flat import created a duplicate row: %q vs %q", acc2.ID, acc.ID)
	}
	list, _ := mgr.List()
	if len(list) != 1 {
		t.Fatalf("expected 1 account after upsert, got %d", len(list))
	}
}

func TestImportCodexAuthFileAPIKeyOnly(t *testing.T) {
	dir := t.TempDir()
	mgr := NewSIWCManager(filepath.Join(dir, "chatgpt.json"), nil)
	path := writeCodexAuthFile(t, dir, map[string]any{
		"auth_mode": "apikey", "OPENAI_API_KEY": "sk-test-123",
	})
	_, err := mgr.ImportCodexAuthFile(path)
	if err == nil || !strings.Contains(err.Error(), "API key mode") || !strings.Contains(err.Error(), "Sign in") {
		t.Fatalf("expected actionable API-key-mode error, got %v", err)
	}
	if strings.Contains(err.Error(), "sk-test-123") {
		t.Fatalf("error leaks the API key: %v", err)
	}
}

func TestImportCodexAuthFileSymlinkRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on Windows")
	}
	dir := t.TempDir()
	mgr := NewSIWCManager(filepath.Join(dir, "chatgpt.json"), nil)
	target := writeCodexAuthFile(t, dir, map[string]any{"access_token": "x"})
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := mgr.ImportCodexAuthFile(link); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
}

// An import whose tokens carry no sub must survive a later refresh that
// returns a signed id_token with the real subject (no mismatch failure).
func TestImportCodexMissingSubjectRefreshSafety(t *testing.T) {
	issuer := newCodexTestIssuer(t)
	issuer.refreshIDSub = "real-subject-42"
	dir := t.TempDir()
	mgr := NewSIWCManager(filepath.Join(dir, "chatgpt.json"), issuer.srv.Client())
	mgr.SetIssuerForTest(issuer.srv.URL)

	path := writeCodexAuthFile(t, dir, map[string]any{
		"access_token": "opaque-token-no-jwt", "refresh_token": "rt_opaque", "account_id": "acct_opaque",
	})
	acc, err := mgr.ImportCodexAuthFile(path)
	if err != nil {
		t.Fatalf("import opaque: %v", err)
	}
	// Force refresh (staleToken empty → always refresh).
	ti, err := mgr.RefreshTokenForAccount(context.Background(), acc.ID, "")
	if err != nil {
		t.Fatalf("refresh after missing-subject import must succeed: %v", err)
	}
	if ti.AccessToken != "at_codex_refreshed" {
		t.Fatalf("unexpected refreshed token: %q", ti.AccessToken)
	}
}

func TestParseChatGPTModels(t *testing.T) {
	raw := []byte(`{
		"models": [
			{"slug":"gpt-5.3-codex","display_name":"GPT-5.3 Codex","visibility":"list","context_window":272000,
			 "default_reasoning_level":"medium","supported_reasoning_efforts":["low","medium","high","xhigh"],
			 "input_modalities":["text","image"]},
			{"slug":"gpt-5.2","display_name":"GPT-5.2","context_window":400000,
			 "supported_reasoning_efforts":[{"effort":"low"},{"effort":"high"}]},
			{"slug":"gpt-6-luna","display_name":"GPT-6 Luna","context_window":272000,"max_output_tokens":64000,
			 "default_reasoning_level":"medium",
			 "supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}],
			 "input_modalities":["text","image"]},
			{"slug":"hidden-model","visibility":"hide"},
			{"slug":"hidden-model-2","visibility":"hidden"},
			{"slug":"gpt-5.3-codex","display_name":"duplicate"}
		],
		"data": [
			{"id":"gpt-5.2","display_name":"dup from data"},
			{"id":"o3-mini"},
			{"id":"text-embedding-3-large"},
			{"id":"gpt-4o-mini","name":"GPT-4o mini"}
		]
	}`)
	models, err := ParseChatGPTModels(raw)
	if err != nil {
		t.Fatalf("ParseChatGPTModels: %v", err)
	}
	byID := map[string]ChatGPTModelInfo{}
	for _, m := range models {
		if _, dup := byID[m.ID]; dup {
			t.Fatalf("duplicate id %q", m.ID)
		}
		byID[m.ID] = m
	}
	if len(models) != 5 { // codex, gpt-5.2, gpt-6-luna, o3-mini, gpt-4o-mini
		t.Fatalf("unexpected model count %d: %+v", len(models), models)
	}
	codex := byID["gpt-5.3-codex"]
	if codex.Name != "GPT-5.3 Codex" || codex.ContextWindow != 272000 || codex.DefaultEffort != "medium" || !codex.Reasoning {
		t.Fatalf("codex model metadata: %+v", codex)
	}
	if strings.Join(codex.ReasoningEfforts, ",") != "low,medium,high,xhigh" {
		t.Fatalf("efforts: %v", codex.ReasoningEfforts)
	}
	g52 := byID["gpt-5.2"]
	if strings.Join(g52.ReasoningEfforts, ",") != "low,high" || g52.DefaultEffort != "high" {
		t.Fatalf("object-form efforts: %+v", g52)
	}
	luna := byID["gpt-6-luna"]
	if luna.MaxTokens != 64000 {
		t.Fatalf("max_output_tokens: got %d, want 64000", luna.MaxTokens)
	}
	if strings.Join(luna.ReasoningEfforts, ",") != "low,medium,high,xhigh,max" || luna.DefaultEffort != "medium" {
		t.Fatalf("supported_reasoning_levels fallback: %+v", luna)
	}
	if _, ok := byID["hidden-model"]; ok {
		t.Fatal("hidden model not filtered")
	}
	if _, ok := byID["hidden-model-2"]; ok {
		t.Fatal("hidden model (hidden) not filtered")
	}
	if _, ok := byID["text-embedding-3-large"]; ok {
		t.Fatal("non-chat data[] model not filtered")
	}
	if _, ok := byID["o3-mini"]; !ok {
		t.Fatal("o3 model missing")
	}
	if _, err := ParseChatGPTModels([]byte("not json")); err == nil {
		t.Fatal("expected parse error for invalid JSON")
	}
}

func TestFormatTokenExchangeError(t *testing.T) {
	err := FormatTokenExchangeError(400, []byte(`{"error":"invalid_grant","error_description":"code verifier missing"}`))
	msg := err.Error()
	if !strings.Contains(msg, "token exchange rejected") || !strings.Contains(msg, "HTTP 400") || !strings.Contains(msg, "invalid_grant") {
		t.Fatalf("message must expose real status+code: %q", msg)
	}
	if strings.Contains(msg, "session expired") {
		t.Fatalf("must not mask as session expired: %q", msg)
	}
	if !strings.Contains(msg, "code verifier missing") {
		t.Fatalf("description missing: %q", msg)
	}

	// Control characters stripped, length capped at 180.
	long := strings.Repeat("x", 300)
	err = FormatTokenExchangeError(400, []byte(fmt.Sprintf(`{"error":"invalid_grant","error_description":"a\u001b[31m%s"}`, long)))
	msg = err.Error()
	if strings.ContainsRune(msg, 0x1b) {
		t.Fatalf("control chars not stripped: %q", msg)
	}
	if strings.Contains(msg, strings.Repeat("x", 181)) {
		t.Fatalf("description not truncated: %q", msg)
	}

	// Known eligibility code keeps its actionable mapping.
	err = FormatTokenExchangeError(403, []byte(`{"error":"subscription_sharing_user_not_eligible"}`))
	if !strings.Contains(err.Error(), "not eligible") {
		t.Fatalf("eligibility mapping lost: %v", err)
	}
}

func TestFormatCallbackError(t *testing.T) {
	err := FormatCallbackError("access_denied", "user cancelled")
	if !strings.Contains(err.Error(), "cancelled or denied") {
		t.Fatalf("access_denied mapping: %v", err)
	}
	err = FormatCallbackError("server_error", "boom\x00bad")
	msg := err.Error()
	if !strings.Contains(msg, "authorization callback returned error") || !strings.Contains(msg, "server_error") {
		t.Fatalf("callback error message: %q", msg)
	}
	if strings.ContainsRune(msg, 0) {
		t.Fatalf("control chars not stripped: %q", msg)
	}
}

func TestFlexTimestampMs(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{`{"earliest_refresh_at": 1760000000}`, 1760000000000},
		{`{"earliest_refresh_at": 1760000000000}`, 1760000000000},
		{`{"earliest_refresh_at": "2026-12-01T12:00:00Z"}`, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()},
		{`{"earliest_refresh_at": "1760000000"}`, 1760000000000},
		{`{"earliest_refresh_at": null}`, 0},
		{`{}`, 0},
		{`{"earliest_refresh_at": {"weird": true}}`, 0},
	}
	for _, c := range cases {
		var tok tokenResponse
		if err := json.Unmarshal([]byte(c.in), &tok); err != nil {
			t.Fatalf("unmarshal %s: %v", c.in, err)
		}
		if int64(tok.EarliestRefreshAt) != c.want {
			t.Fatalf("%s → %d, want %d", c.in, tok.EarliestRefreshAt, c.want)
		}
	}
}

func TestApplyCodexHeaders(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://example.com/responses", nil)
	ApplyCodexHeaders(req, "acct_1", "sess_1")
	if req.Header.Get("originator") != CodexOriginator ||
		req.Header.Get("User-Agent") != CodexOriginator+"/"+CodexCLIVersion ||
		req.Header.Get("version") != CodexCLIVersion ||
		req.Header.Get("ChatGPT-Account-ID") != "acct_1" ||
		req.Header.Get("session_id") != "sess_1" {
		t.Fatalf("headers: %v", req.Header)
	}
	req2, _ := http.NewRequest(http.MethodPost, "https://example.com/responses", nil)
	ApplyCodexHeaders(req2, "", "")
	if req2.Header.Get("ChatGPT-Account-ID") != "" || req2.Header.Get("session_id") != "" {
		t.Fatalf("empty ids must omit headers: %v", req2.Header)
	}
}

func TestFetchModelsCodexRoutingAnd401(t *testing.T) {
	issuer := newCodexTestIssuer(t)
	var mu sync.Mutex
	var gotPaths, gotAuth, gotOriginator []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotPaths = append(gotPaths, r.URL.RequestURI())
		gotAuth = append(gotAuth, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		gotOriginator = append(gotOriginator, r.Header.Get("originator"))
		n := len(gotAuth)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"token_expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"slug":"gpt-5.3-codex","display_name":"GPT-5.3 Codex","context_window":272000,"supported_reasoning_efforts":["low","medium","high"]}]}`))
	}))
	defer backend.Close()

	dir := t.TempDir()
	mgr := NewSIWCManager(filepath.Join(dir, "chatgpt.json"), issuer.srv.Client())
	mgr.SetIssuerForTest(issuer.srv.URL)
	mgr.SetCodexBaseURLForTest(backend.URL)

	at := unsignedJWT(map[string]any{
		"sub": "fetch-user", "exp": time.Now().Unix() + 3600,
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct_fetch", "chatgpt_plan_type": "free"},
	})
	path := writeCodexAuthFile(t, dir, map[string]any{"access_token": at, "refresh_token": "rt_fetch"})
	acc, err := mgr.ImportCodexAuthFile(path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	models, summary, err := mgr.FetchModels(context.Background(), acc.ID)
	if err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gpt-5.3-codex" || models[0].ContextWindow != 272000 {
		t.Fatalf("models: %+v", models)
	}
	if summary.AuthMode != AuthModeCodex {
		t.Fatalf("summary mode: %+v", summary)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotPaths) != 2 || !strings.HasPrefix(gotPaths[0], "/models?client_version=") {
		t.Fatalf("codex models endpoint: %v", gotPaths)
	}
	if gotAuth[0] != at || gotAuth[1] != "at_codex_refreshed" {
		t.Fatalf("expected stale then refreshed bearer: %v", gotAuth)
	}
	for _, o := range gotOriginator {
		if o != CodexOriginator {
			t.Fatalf("missing codex originator header: %v", gotOriginator)
		}
	}
}

func TestParseChatGPTModelsPreservesAudioAndVideoModalities(t *testing.T) {
	raw := []byte(`{"models":[{"slug":"gpt-audio-test","display_name":"GPT Audio","visibility":"list","input_modalities":["text","image","audio","video"]}]}`)
	models, err := ParseChatGPTModels(raw)
	if err != nil {
		t.Fatalf("ParseChatGPTModels: %v", err)
	}
	if len(models) != 1 || strings.Join(models[0].Inputs, ",") != "text,image,audio,video" {
		t.Fatalf("unexpected inputs: %+v", models)
	}
}
