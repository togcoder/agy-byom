package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

type kiroSignInEnv struct {
	mgr       *KiroSignIn
	browser   *http.Client
	challenge *string
}

func setupKiroSignIn(t *testing.T) kiroSignInEnv {
	t.Helper()
	dir := t.TempDir()
	oldPath, oldAuth, oldOIDC, oldMgmt, oldPorts := kiroAccountPath, kiroAuthService, kiroOIDC, kiroManagementURL, kiroCallbackPorts
	kiroAccountPath = filepath.Join(dir, "kiro", "kiro-auth-token.json")
	kiroCallbackPorts = []int{0}
	clearKiroAuthCache()
	var challenge string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		str := func(k string) string { s, _ := in[k].(string); return s }
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth/token"):
			sum := sha256.Sum256([]byte(str("code_verifier")))
			if str("code") != "gcode" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge ||
				!strings.HasPrefix(str("redirect_uri"), "http://localhost:") || !strings.HasPrefix(r.Header.Get("User-Agent"), "KiroIDE-") {
				t.Errorf("social token request %v", in)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "social-at", "refreshToken": "social-rt",
				"profileArn": "arn:aws:codewhisperer:us-east-1:1:profile/P", "expiresIn": 3600})
		case strings.HasSuffix(r.URL.Path, "/client/register"):
			if in["issuerUrl"] != "https://view.awsapps.com/start" || in["clientType"] != "public" {
				t.Errorf("register %v", in)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"clientId": "cid", "clientSecret": "csecret"})
		case strings.HasSuffix(r.URL.Path, "/token"):
			sum := sha256.Sum256([]byte(str("codeVerifier")))
			if str("grantType") != "authorization_code" || str("code") != "awscode" || str("clientId") != "cid" ||
				base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || !strings.HasPrefix(str("redirectUri"), "http://127.0.0.1:") {
				t.Errorf("aws token request %v", in)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "idc-at", "refreshToken": "idc-rt", "expiresIn": 3600})
		case strings.HasSuffix(r.URL.Path, "/Get-Usage-Limits"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subscriptionInfo": map[string]string{"subscriptionTitle": "Kiro Pro"},
				"userInfo":         map[string]string{"email": "me@example.com"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() {
		srv.Close()
		kiroAccountPath, kiroAuthService, kiroOIDC, kiroManagementURL, kiroCallbackPorts = oldPath, oldAuth, oldOIDC, oldMgmt, oldPorts
		clearKiroAuthCache()
	})
	kiroAuthService = srv.URL
	kiroOIDC = func(string) string { return srv.URL }
	kiroManagementURL = func(string) string { return srv.URL + "/" }
	m := NewKiroSignIn()
	// The callback comes back to "localhost", whose lookup depends on this
	// machine's hosts file and resolver and can take seconds under load. Dial
	// loopback directly; the Host header the callback checks stays "localhost".
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, strings.Replace(addr, "localhost:", "127.0.0.1:", 1))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return kiroSignInEnv{mgr: m, challenge: &challenge, browser: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (e kiroSignInEnv) start(t *testing.T) (*url.URL, KiroSignInStatus) {
	t.Helper()
	st, err := e.mgr.Start()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(st.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/signin" || u.Query().Get("redirect_from") != "KiroIDE" || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("sign-in page = %s", st.URL)
	}
	*e.challenge = u.Query().Get("code_challenge")
	return u, st
}

func TestKiroSignInWithGoogle(t *testing.T) {
	env := setupKiroSignIn(t)
	u, _ := env.start(t)
	q := u.Query()
	res, err := env.browser.Get(q.Get("redirect_uri") + "/oauth/callback?login_option=google&code=gcode&state=" + url.QueryEscape(q.Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	st := env.mgr.Status()
	if st.State != "done" || !st.SignedIn || st.User != "me@example.com" || st.Plan != "Kiro Pro" {
		t.Fatalf("status = %+v", st)
	}
	c, ok := readKiroSaved()
	if !ok || c.access != "social-at" || c.refresh != "social-rt" || c.method != "social" ||
		c.profile != "arn:aws:codewhisperer:us-east-1:1:profile/P" || !c.fresh() {
		t.Fatalf("saved = %+v ok=%v", c, ok)
	}
}

func TestKiroSignInWithBuilderID(t *testing.T) {
	env := setupKiroSignIn(t)
	u, _ := env.start(t)
	q := u.Query()
	res, err := env.browser.Get(q.Get("redirect_uri") + "/signin/callback?login_option=builderid&issuer_url=" +
		url.QueryEscape("https://view.awsapps.com/start") + "&idc_region=us-east-1&state=" + url.QueryEscape(q.Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusFound || loc.Path != "/authorize" {
		t.Fatalf("on to AWS: %d %v %v", res.StatusCode, loc, err)
	}
	a := loc.Query()
	if a.Get("client_id") != "cid" || !strings.Contains(a.Get("scopes"), "codewhisperer:conversations") ||
		!strings.HasSuffix(a.Get("redirect_uri"), "/oauth/callback") {
		t.Fatalf("authorize = %s", loc)
	}
	*env.challenge = a.Get("code_challenge")
	// a stranger's answer doesn't end it
	res, err = env.browser.Get(a.Get("redirect_uri") + "?code=awscode&state=nope")
	if err == nil {
		res.Body.Close()
	}
	if st := env.mgr.Status(); st.State != "waiting" {
		t.Fatalf("stranger ended it: %+v", st)
	}
	res, err = env.browser.Get(a.Get("redirect_uri") + "?code=awscode&state=" + url.QueryEscape(a.Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	st := env.mgr.Status()
	if st.State != "done" || !st.SignedIn {
		t.Fatalf("status = %+v", st)
	}
	c, ok := readKiroSaved()
	if !ok || c.access != "idc-at" || c.method != "idc" || c.clientID != "cid" || c.clientSecret != "csecret" || c.region != "us-east-1" {
		t.Fatalf("saved = %+v ok=%v", c, ok)
	}
}

func TestKiroSignInExternalIdPRefused(t *testing.T) {
	env := setupKiroSignIn(t)
	u, _ := env.start(t)
	q := u.Query()
	res, err := env.browser.Get(q.Get("redirect_uri") + "/oauth/callback?login_option=external_idp&state=" + url.QueryEscape(q.Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	st := env.mgr.Status()
	if st.State != "failed" || !strings.Contains(st.Error, "kiro-cli login") {
		t.Fatalf("status = %+v", st)
	}
}
