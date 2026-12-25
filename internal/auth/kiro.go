package auth

// Kiro subscription credentials, ported from magpie's provider/kiro.go.
//
// A Kiro subscription is used through Kiro's own API, the one kiro-cli talks
// to, with the sign-in kiro-cli or the Kiro IDE already holds: kiro-cli keeps
// its tokens in its SQLite database, the IDE in ~/.aws/sso/cache. A Kiro API
// key (ksk_…), for those who have one instead of a sign-in, is kept as the
// provider's key.
//
// This package stays dependency-free: kiro-cli's database is read and written
// through the system `sqlite3` binary (present on macOS and most Linux
// systems). The IDE's JSON file is read and written directly.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	kiroDesktopUA        = "Kiro-Desktop/0.2.13 (darwin; arm64)"
	kiroBuilderIDStart   = "https://view.awsapps.com/start"
	kiroBuilderIDProfile = "arn:aws:codewhisperer:us-east-1:638616132270:profile/AAAACCCCXXXX"
)

// KiroAuth is what a call to Kiro's API is made with.
type KiroAuth struct {
	Token     string
	TokenType string // the tokentype header: API_KEY, EXTERNAL_IDP, or none
	Profile   string // the profile ARN
	Region    string // where the account's API is
	Method    string // how it signed in: API key, IAM Identity Center, AWS Builder ID, Google, GitHub, Company IdP
	// SaveError is set when a refreshed token could not be persisted back to
	// kiro-cli's database or the IDE's token file. The token itself is valid
	// and the request is served, but the next process start will reuse the
	// rotated refresh token and fail; the warning names no token values.
	SaveError string
}

// Header sets the headers that say who is calling.
func (a KiroAuth) Header(h http.Header) {
	h.Set("Authorization", "Bearer "+a.Token)
	if a.TokenType != "" {
		h.Set("tokentype", a.TokenType)
	}
}

// kiroCred is a sign-in, as it was read.
type kiroCred struct {
	access, refresh string
	expires         time.Time // zero when it doesn't say
	region          string    // where it signed in, for refreshing
	profile         string    // the profile ARN, when the sign-in names it
	method          string    // social | idc | external-idp | apikey
	provider        string    // Google, Github, BuilderId, Enterprise
	clientID        string    // idc, external-idp
	clientSecret    string    // idc
	tokenURL        string    // external-idp
	builderID       bool      // an AWS Builder ID sign-in, which has no profile of its own

	dbKey   string // the auth_kv row it came from
	idePath string // or the IDE's file
}

func (c kiroCred) fresh() bool {
	return c.method == "apikey" || c.expires.IsZero() || time.Until(c.expires) > 2*time.Minute
}

// kiroCLIDB is kiro-cli's database, where its sign-in is kept.
func kiroCLIDB() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		dir := os.Getenv("APPDATA")
		if dir == "" {
			dir = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(dir, "kiro-cli", "data.sqlite3")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "kiro-cli", "data.sqlite3")
	}
	return filepath.Join(home, ".local", "share", "kiro-cli", "data.sqlite3")
}

// kiroIDEDir is where the Kiro IDE keeps its sign-in.
func kiroIDEDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".aws", "sso", "cache")
}

var kiroSQLiteQuery = func(ctx context.Context, db, query string) ([][2]string, error) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return nil, errors.New("sqlite3 is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sqlite3", "-readonly", "-separator", string(rune(0x1f)), db, query)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var rows [][2]string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, string(rune(0x1f)), 2)
		if len(parts) == 2 {
			rows = append(rows, [2]string{parts[0], parts[1]})
		}
	}
	return rows, nil
}

var kiroSQLiteExec = func(ctx context.Context, db, statement string) error {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return errors.New("sqlite3 is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "sqlite3", db, statement).Run()
}

// readKiroCLI reads kiro-cli's sign-in: with Google or GitHub, with AWS
// (Builder ID, IAM Identity Center), or with a company's own identity
// provider.
func readKiroCLI() (kiroCred, bool) {
	path := kiroCLIDB()
	if _, err := os.Stat(path); err != nil {
		return kiroCred{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	rows, err := kiroSQLiteQuery(ctx, path,
		`SELECT key, value FROM auth_kv WHERE key IN ('kirocli:social:token','kirocli:odic:token','kirocli:external-idp:token','kirocli:odic:device-registration')`)
	if err != nil {
		return kiroCred{}, false
	}
	vals := map[string]string{}
	for _, row := range rows {
		vals[row[0]] = row[1]
	}
	decode := func(key string) map[string]any {
		raw, ok := vals[key]
		if !ok {
			return nil
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil {
			return nil
		}
		return m
	}
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	for _, kind := range []string{"social", "odic", "external-idp"} {
		key := "kirocli:" + kind + ":token"
		m := decode(key)
		if m == nil || str(m, "access_token") == "" {
			continue
		}
		c := kiroCred{access: str(m, "access_token"), refresh: str(m, "refresh_token"), region: str(m, "region"),
			profile: str(m, "profile_arn"), provider: str(m, "provider"), dbKey: key}
		c.expires, _ = time.Parse(time.RFC3339Nano, str(m, "expires_at"))
		switch kind {
		case "social":
			c.method = "social"
		case "odic":
			c.method = "idc"
			c.builderID = str(m, "start_url") == "" || str(m, "start_url") == kiroBuilderIDStart
			if reg := decode("kirocli:odic:device-registration"); reg != nil {
				c.clientID, c.clientSecret = str(reg, "client_id"), str(reg, "client_secret")
			}
		default:
			c.method = "external-idp"
			c.clientID, c.tokenURL = str(m, "client_id"), str(m, "token_endpoint")
			if c.tokenURL == "" && str(m, "issuer_url") != "" {
				c.tokenURL = strings.TrimSuffix(str(m, "issuer_url"), "/") + "/v1/token"
			}
		}
		if c.region == "" {
			c.region = "us-east-1"
		}
		return c, true
	}
	return kiroCred{}, false
}

// readKiroIDE reads the Kiro IDE's sign-in.
func readKiroIDE() (kiroCred, bool) {
	path := filepath.Join(kiroIDEDir(), "kiro-auth-token.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return kiroCred{}, false
	}
	var t struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		ExpiresAt    string `json:"expiresAt"`
		Region       string `json:"region"`
		ClientIDHash string `json:"clientIdHash"`
		AuthMethod   string `json:"authMethod"`
		Provider     string `json:"provider"`
		ProfileArn   string `json:"profileArn"`
	}
	if json.Unmarshal(b, &t) != nil || t.AccessToken == "" {
		return kiroCred{}, false
	}
	c := kiroCred{access: t.AccessToken, refresh: t.RefreshToken, region: t.Region, profile: t.ProfileArn, method: "idc", idePath: path,
		provider: t.Provider, builderID: strings.EqualFold(t.Provider, "BuilderId")}
	c.expires, _ = time.Parse(time.RFC3339Nano, t.ExpiresAt)
	if c.region == "" {
		c.region = "us-east-1"
	}
	if t.ClientIDHash != "" {
		var reg struct {
			ClientID     string `json:"clientId"`
			ClientSecret string `json:"clientSecret"`
		}
		if b, err := os.ReadFile(filepath.Join(kiroIDEDir(), t.ClientIDHash+".json")); err == nil && json.Unmarshal(b, &reg) == nil {
			c.clientID, c.clientSecret = reg.ClientID, reg.ClientSecret
		}
	}
	if strings.EqualFold(t.AuthMethod, "social") || c.clientID == "" {
		c.method = "social"
	}
	return c, true
}

// readKiroAt is one account's sign-in: the key saved on the provider,
// agy-byom's own sign-in, or, with neither, Kiro's own: kiro-cli's, else the
// IDE's.
func readKiroAt(key string) (kiroCred, bool) {
	if key != "" {
		return kiroCred{access: key, method: "apikey", region: "us-east-1"}, true
	}
	if c, ok := readKiroSaved(); ok {
		return c, true
	}
	if c, ok := readKiroCLI(); ok {
		return c, true
	}
	return readKiroIDE()
}

// clearKiroAuthCache forgets every cached sign-in, after one changed.
func clearKiroAuthCache() {
	kiroAuthCache.Lock()
	kiroAuthCache.m = nil
	kiroAuthCache.Unlock()
}

// kiroAuthCache is each account's sign-in as last used, by key.
var kiroAuthCache struct {
	sync.Mutex
	m map[string]kiroCred
}

// KiroAuthFor is a Kiro account's credentials: those of the key saved on the
// provider, or of Kiro's own sign-in when it is "". A token about to expire is
// refreshed first; stale, after Kiro turned one down, refreshes it now.
func KiroAuthFor(ctx context.Context, key string, stale bool) (KiroAuth, error) {
	kiroAuthCache.Lock()
	defer kiroAuthCache.Unlock()
	id := key
	// what its owner holds now: it may have refreshed it or signed out since
	read, ok := readKiroAt(key)
	if !ok {
		delete(kiroAuthCache.m, id)
		return KiroAuth{}, errors.New("Kiro isn't signed in: use Connect → Kiro Sign-in in BYOM Studio, run `kiro-cli login`, or save a Kiro API key (ksk_…) on the provider")
	}
	if kiroAuthCache.m == nil {
		kiroAuthCache.m = map[string]kiroCred{}
	}
	c, cached := kiroAuthCache.m[id]
	saveErr := ""
	if !cached || read.access != c.access || !c.fresh() || stale {
		if read.profile == "" && read.access == c.access {
			read.profile = c.profile
		}
		if stale && read.access != c.access && read.fresh() {
			stale = false // the owner refreshed it already
		}
		c = read
		if !c.fresh() || stale {
			if c.method == "apikey" {
				return KiroAuth{}, errors.New("Kiro turned down the API key saved on the provider")
			}
			var err error
			if c, err = refreshKiro(ctx, c); err != nil {
				return KiroAuth{}, err
			}
			// The refreshed token is valid even when persisting it failed:
			// serve this request, but surface the failure (Kiro auth state /
			// provider test shows SaveError) instead of silently losing it.
			if serr := saveKiro(ctx, c); serr != nil {
				log.Printf("[kiro] warning: refreshed sign-in could not be saved back: %v; the next restart may require signing in again", serr)
				saveErr = "Refreshed Kiro token could not be saved back to kiro-cli/the IDE; sign in again if the next restart reports an expired session."
			}
		}
		kiroAuthCache.m[id] = c
	}
	if c.profile == "" {
		p, err := kiroProfile(ctx, c)
		if err != nil {
			return KiroAuth{}, err
		}
		c.profile = p
		kiroAuthCache.m[id] = c
	}
	a := KiroAuth{Token: c.access, Profile: c.profile, Region: kiroRegion(c.profile, c.region), SaveError: saveErr}
	switch {
	case c.method == "apikey":
		a.TokenType = "API_KEY"
		a.Method = "API key"
	case c.method == "external-idp":
		a.TokenType = "EXTERNAL_IDP"
		a.Method = "Company IdP"
	case c.method == "idc" && c.builderID:
		a.Method = "AWS Builder ID"
	case c.method == "idc":
		a.Method = "IAM Identity Center"
	case c.provider != "":
		a.Method = c.provider
	default:
		a.Method = "Social sign-in"
	}
	return a, nil
}

// kiroRegion is where the account's API is: the region its profile is in,
// else the nearest of Kiro's two to where it signed in.
func kiroRegion(profile, signedIn string) string {
	if parts := strings.Split(profile, ":"); len(parts) > 4 && parts[3] != "" {
		return parts[3]
	}
	if strings.HasPrefix(signedIn, "eu-") {
		return "eu-central-1"
	}
	return "us-east-1"
}

// kiroRefreshURL is where a sign-in with Google or GitHub is refreshed; a
// var so tests can answer it.
var kiroRefreshURL = func(region string) string {
	return "https://prod." + region + ".auth.desktop.kiro.dev/refreshToken"
}

// kiroHTTP is the client used for sign-in/management calls. The gateway
// swaps in its outbound transport (SetKiroTransport) so server.proxyUrl
// applies here too.
var (
	kiroHTTPMu sync.RWMutex
	kiroHTTP   = &http.Client{Timeout: 30 * time.Second}
)

// SetKiroTransport routes Kiro sign-in, refresh and management calls through
// rt. nil restores the default transport.
func SetKiroTransport(rt http.RoundTripper) {
	kiroHTTPMu.Lock()
	kiroHTTP = &http.Client{Timeout: 30 * time.Second, Transport: rt}
	kiroHTTPMu.Unlock()
}

func kiroClient() *http.Client {
	kiroHTTPMu.RLock()
	defer kiroHTTPMu.RUnlock()
	return kiroHTTP
}

// refreshKiro refreshes a sign-in's token and keeps the new one where the old
// one was.
func refreshKiro(ctx context.Context, c kiroCred) (kiroCred, error) {
	if c.refresh == "" {
		return c, errors.New("Kiro's sign-in has expired; sign in again with `kiro-cli login` or the Kiro IDE")
	}
	var access, refresh string
	var expiresIn int
	switch c.method {
	case "social":
		var out struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresIn    int    `json:"expiresIn"`
			ProfileArn   string `json:"profileArn"`
		}
		body, _ := json.Marshal(map[string]string{"refreshToken": c.refresh})
		if err := kiroPost(ctx, kiroRefreshURL(c.region), "application/json", body, map[string]string{"User-Agent": kiroDesktopUA}, &out); err != nil {
			return c, err
		}
		access, refresh, expiresIn = out.AccessToken, out.RefreshToken, out.ExpiresIn
		if out.ProfileArn != "" {
			c.profile = out.ProfileArn
		}
	case "idc":
		var out struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresIn    int    `json:"expiresIn"`
		}
		body, _ := json.Marshal(map[string]string{"clientId": c.clientID, "clientSecret": c.clientSecret,
			"refreshToken": c.refresh, "grantType": "refresh_token"})
		if err := kiroPost(ctx, "https://oidc."+c.region+".amazonaws.com/token", "application/json", body, nil, &out); err != nil {
			return c, err
		}
		access, refresh, expiresIn = out.AccessToken, out.RefreshToken, out.ExpiresIn
	case "external-idp":
		if c.tokenURL == "" {
			return c, errors.New("Kiro's sign-in has expired; sign in again with `kiro-cli login`")
		}
		var out struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int    `json:"expires_in"`
		}
		form := url.Values{"grant_type": {"refresh_token"}, "client_id": {c.clientID}, "refresh_token": {c.refresh}}
		if err := kiroPost(ctx, c.tokenURL, "application/x-www-form-urlencoded", []byte(form.Encode()), nil, &out); err != nil {
			return c, err
		}
		access, refresh, expiresIn = out.AccessToken, out.RefreshToken, out.ExpiresIn
	default:
		return c, errors.New("Kiro's sign-in has expired")
	}
	if access == "" {
		return c, errors.New("Kiro's sign-in has expired; sign in again with `kiro-cli login` or the Kiro IDE")
	}
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	c.access, c.expires = access, time.Now().Add(time.Duration(expiresIn)*time.Second)
	if refresh != "" {
		c.refresh = refresh
	}
	return c, nil
}

// saveKiro writes a refreshed token back where it was read from. A failure
// is returned (never token values in the message): the in-memory token stays
// valid, but the caller must warn — the old refresh token on disk was rotated
// upstream and will be rejected after the next restart.
func saveKiro(ctx context.Context, c kiroCred) error {
	expires := c.expires.UTC().Format(time.RFC3339Nano)
	switch {
	case c.dbKey != "":
		rows, err := kiroSQLiteQuery(ctx, kiroCLIDB(), `SELECT key, value FROM auth_kv WHERE key = '`+sqlLiteral(c.dbKey)+`'`)
		if err != nil {
			return fmt.Errorf("read kiro-cli sign-in row: %w", err)
		}
		if len(rows) == 0 {
			return errors.New("kiro-cli sign-in row no longer exists")
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(rows[0][1]), &m); err != nil {
			return fmt.Errorf("parse kiro-cli sign-in row: %w", err)
		}
		m["access_token"], m["refresh_token"], m["expires_at"] = c.access, c.refresh, expires
		if c.profile != "" && c.method == "social" {
			m["profile_arn"] = c.profile
		}
		b, _ := json.Marshal(m)
		if err := kiroSQLiteExec(ctx, kiroCLIDB(),
			`UPDATE auth_kv SET value = '`+sqlLiteral(string(b))+`' WHERE key = '`+sqlLiteral(c.dbKey)+`';`); err != nil {
			return fmt.Errorf("update kiro-cli sign-in: %w", err)
		}
	case c.idePath != "":
		b, err := os.ReadFile(c.idePath)
		if err != nil {
			return fmt.Errorf("read Kiro token file: %w", err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("parse Kiro token file: %w", err)
		}
		m["accessToken"], m["refreshToken"], m["expiresAt"] = c.access, c.refresh, expires
		out, _ := json.MarshalIndent(m, "", "  ")
		if err := kiroWriteFile(c.idePath, out, 0o600); err != nil {
			return fmt.Errorf("write Kiro token file: %w", err)
		}
	}
	return nil
}

// kiroWriteFile persists a refreshed Kiro token file; tests swap it to force a
// write failure portably (directory permission bits do not block writes on
// Windows).
var kiroWriteFile = writeFileAtomic

func sqlLiteral(s string) string { return strings.ReplaceAll(s, "'", "''") }

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".kiro-auth-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// kiroPost posts to a sign-in endpoint.
func kiroPost(ctx context.Context, u, contentType string, body []byte, headers map[string]string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := kiroClient().Do(req)
	if err != nil {
		return fmt.Errorf("refreshing Kiro's sign-in: %w", err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		if res.StatusCode == 400 || res.StatusCode == 401 || res.StatusCode == 403 {
			return errors.New("Kiro's sign-in has expired; sign in again with `kiro-cli login` or the Kiro IDE")
		}
		return fmt.Errorf("refreshing Kiro's sign-in: %s", res.Status)
	}
	return json.Unmarshal(b, dst)
}

// kiroManagementURL is where Kiro's management API is in a region; a var so
// tests can answer it.
var kiroManagementURL = func(region string) string {
	return "https://management." + region + ".kiro.dev/"
}

// kiroManagement calls Kiro's management API: GET with a query, or POST with
// a JSON body when body is set.
func kiroManagement(ctx context.Context, region string, a KiroAuth, method string, q url.Values, body any, dst any) error {
	u := kiroManagementURL(region) + method
	verb := http.MethodGet
	var rd io.Reader
	if body != nil {
		verb = http.MethodPost
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, verb, u, rd)
	if err != nil {
		return err
	}
	a.Header(req.Header)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := kiroClient().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode/100 != 2 {
		return &kiroStatusError{status: res.StatusCode, body: string(b)}
	}
	return json.Unmarshal(b, dst)
}

type kiroStatusError struct {
	status int
	body   string
}

func (e *kiroStatusError) Error() string {
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(e.body), &m) == nil && m.Message != "" {
		return fmt.Sprintf("Kiro: %s (%d)", m.Message, e.status)
	}
	return "Kiro: " + http.StatusText(e.status)
}

// kiroProfile finds the profile a sign-in that doesn't name one uses: an API
// key's own, Builder ID's, or the first Kiro lists in either of its regions.
func kiroProfile(ctx context.Context, c kiroCred) (string, error) {
	if c.method == "apikey" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, kiroManagementURL("us-east-1"), strings.NewReader("{}"))
		if err != nil {
			return "", err
		}
		KiroAuth{Token: c.access, TokenType: "API_KEY"}.Header(req.Header)
		req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		req.Header.Set("X-Amz-Target", "AmazonCodeWhispererService.GetProfile")
		res, err := kiroClient().Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if res.StatusCode/100 != 2 {
			return "", fmt.Errorf("Kiro didn't take the API key: %s", res.Status)
		}
		var out struct {
			Profile struct {
				Arn string `json:"arn"`
			} `json:"profile"`
		}
		if json.Unmarshal(b, &out) != nil || out.Profile.Arn == "" {
			return "", errors.New("Kiro didn't say which profile the API key is for")
		}
		return out.Profile.Arn, nil
	}
	if c.builderID {
		return kiroBuilderIDProfile, nil
	}
	tt := ""
	if c.method == "external-idp" {
		tt = "EXTERNAL_IDP"
	}
	a := KiroAuth{Token: c.access, TokenType: tt}
	var last error
	for _, region := range []string{"us-east-1", "eu-central-1"} {
		var out struct {
			Profiles []struct {
				Arn string `json:"arn"`
			} `json:"profiles"`
		}
		if err := kiroManagement(ctx, region, a, "List-Available-Profiles", nil, map[string]any{}, &out); err != nil {
			// a Builder ID sign-in the token didn't say was one
			var se *kiroStatusError
			if c.method == "idc" && errors.As(err, &se) && se.status == http.StatusForbidden && strings.Contains(se.body, "Builder ID") {
				return kiroBuilderIDProfile, nil
			}
			last = err
			continue
		}
		for _, p := range out.Profiles {
			if p.Arn != "" {
				return p.Arn, nil
			}
		}
	}
	if last == nil {
		last = errors.New("Kiro has no profile for this sign-in")
	}
	return "", last
}

// KiroAccount is what a signed-in Kiro subscription shows: who it is, its
// plan, and the credit allowance the plan renews.
type KiroAccount struct {
	Email        string     `json:"email"`
	Plan         string     `json:"plan"`
	Method       string     `json:"method"`
	CreditsUsed  float64    `json:"creditsUsed"`
	CreditsLimit float64    `json:"creditsLimit"`
	Unit         string     `json:"unit"`
	ResetsAt     *time.Time `json:"resetsAt,omitempty"`
}

// KiroUsage asks Kiro for the account's live credit usage. key is the
// provider's Kiro API key, or "" for agy-byom's own sign-in.
func KiroUsage(ctx context.Context, key string) (KiroAccount, error) {
	a, err := KiroAuthFor(ctx, key, false)
	if err != nil {
		return KiroAccount{}, err
	}
	var out struct {
		SubscriptionInfo struct {
			Title string `json:"subscriptionTitle"`
		} `json:"subscriptionInfo"`
		UserInfo struct {
			Email string `json:"email"`
		} `json:"userInfo"`
		Usage []struct {
			DisplayName  string  `json:"displayName"`
			DisplayNameP string  `json:"displayNamePlural"`
			ResourceType string  `json:"resourceType"`
			Used         float64 `json:"currentUsageWithPrecision"`
			Limit        float64 `json:"usageLimitWithPrecision"`
			NextReset    float64 `json:"nextDateReset"`
		} `json:"usageBreakdownList"`
		NextReset float64 `json:"nextDateReset"`
	}
	q := url.Values{"origin": {"KIRO_CLI"}, "profileArn": {a.Profile}, "resourceType": {"CREDIT"}, "isEmailRequired": {"true"}}
	if err := kiroManagement(ctx, a.Region, a, "Get-Usage-Limits", q, nil, &out); err != nil {
		return KiroAccount{}, err
	}
	acct := KiroAccount{Email: out.UserInfo.Email, Plan: kiroPlanName(out.SubscriptionInfo.Title), Method: a.Method,
		Unit: "credits", ResetsAt: kiroResetTime(out.NextReset)}
	best := -1
	for i, u := range out.Usage {
		if u.Limit <= 0 {
			continue
		}
		if best < 0 || strings.EqualFold(u.ResourceType, "CREDIT") {
			best = i
		}
		if strings.EqualFold(u.ResourceType, "CREDIT") {
			break
		}
	}
	if best >= 0 {
		u := out.Usage[best]
		acct.CreditsUsed, acct.CreditsLimit = u.Used, u.Limit
		if u.NextReset > 0 {
			acct.ResetsAt = kiroResetTime(u.NextReset)
		}
		if unit := strings.TrimSpace(u.DisplayNameP); unit != "" {
			acct.Unit = strings.ToLower(unit)
		}
	}
	return acct, nil
}

func kiroResetTime(sec float64) *time.Time {
	if sec <= 0 {
		return nil
	}
	t := time.Unix(int64(sec), 0).UTC()
	return &t
}

// KiroModel is one of the models Kiro lists for the account.
type KiroModel struct {
	ID      string
	Name    string
	Inputs  []string
	Context int
	Output  int
	Default bool
}

// KiroModels asks Kiro for the account's models, the default first.
func KiroModels(ctx context.Context, a KiroAuth) ([]KiroModel, error) {
	var out struct {
		Models []struct {
			ID          string   `json:"modelId"`
			Name        string   `json:"modelName"`
			Inputs      []string `json:"supportedInputTypes"`
			TokenLimits struct {
				Input  int `json:"maxInputTokens"`
				Output int `json:"maxOutputTokens"`
			} `json:"tokenLimits"`
		} `json:"models"`
		Default struct {
			ID string `json:"modelId"`
		} `json:"defaultModel"`
	}
	q := url.Values{"origin": {"KIRO_CLI"}, "profileArn": {a.Profile}}
	if err := kiroManagement(ctx, a.Region, a, "List-Available-Models", q, nil, &out); err != nil {
		return nil, err
	}
	var models []KiroModel
	for _, m := range out.Models {
		if m.ID == "" {
			continue
		}
		name := m.Name
		if name == "" || name == m.ID {
			name = m.ID
			if m.ID == "auto" {
				name = "Auto"
			}
		}
		models = append(models, KiroModel{ID: m.ID, Name: name, Inputs: m.Inputs,
			Context: m.TokenLimits.Input, Output: m.TokenLimits.Output, Default: m.ID == out.Default.ID})
	}
	if len(models) == 0 {
		return nil, errors.New("Kiro listed no models")
	}
	// the default first
	for i, m := range models {
		if m.Default && i > 0 {
			models = append([]KiroModel{m}, append(models[:i], models[i+1:]...)...)
			break
		}
	}
	return models, nil
}
