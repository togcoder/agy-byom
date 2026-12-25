package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// M2: saveKiro must return write failures instead of dropping them; the
// refreshed in-memory credential stays usable either way.
// failKiroWrites makes kiroWriteFile fail until the returned restore runs.
func failKiroWrites() func() {
	old := kiroWriteFile
	kiroWriteFile = func(string, []byte, os.FileMode) error {
		return errors.New("access is denied")
	}
	return func() { kiroWriteFile = old }
}

func TestSaveKiroReturnsWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) (kiroCred, func())
	}{
		{
			name: "ide_file_write_fails",
			setup: func(t *testing.T) (kiroCred, func()) {
				dir := t.TempDir()
				path := filepath.Join(dir, "kiro-auth-token.json")
				if err := os.WriteFile(path, []byte(`{"accessToken":"old","refreshToken":"old-rt","expiresAt":"2020-01-01T00:00:00Z"}`), 0o600); err != nil {
					t.Fatal(err)
				}
				return kiroCred{method: "social", idePath: path}, failKiroWrites()
			},
		},
		{
			name: "cli_exec_fails",
			setup: func(t *testing.T) (kiroCred, func()) {
				oldQuery, oldExec := kiroSQLiteQuery, kiroSQLiteExec
				kiroSQLiteQuery = func(context.Context, string, string) ([][2]string, error) {
					return [][2]string{{"key", `{"access_token":"old"}`}}, nil
				}
				kiroSQLiteExec = func(context.Context, string, string) error {
					return errors.New("database is locked")
				}
				return kiroCred{method: "social", dbKey: "kiro-auth"}, func() {
					kiroSQLiteQuery, kiroSQLiteExec = oldQuery, oldExec
				}
			},
		},
		{
			name: "cli_query_fails",
			setup: func(t *testing.T) (kiroCred, func()) {
				oldQuery := kiroSQLiteQuery
				kiroSQLiteQuery = func(context.Context, string, string) ([][2]string, error) {
					return nil, errors.New("sqlite3 is not installed")
				}
				return kiroCred{method: "social", dbKey: "kiro-auth"}, func() { kiroSQLiteQuery = oldQuery }
			},
		},
		{
			name: "cli_row_gone",
			setup: func(t *testing.T) (kiroCred, func()) {
				oldQuery := kiroSQLiteQuery
				kiroSQLiteQuery = func(context.Context, string, string) ([][2]string, error) {
					return nil, nil
				}
				return kiroCred{method: "social", dbKey: "kiro-auth"}, func() { kiroSQLiteQuery = oldQuery }
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, restore := tc.setup(t)
			defer restore()
			c.access, c.refresh = "new-access", "new-refresh"
			c.expires = time.Now().Add(time.Hour)

			err := saveKiro(context.Background(), c)
			if err == nil {
				t.Fatal("write failure was swallowed")
			}
			// The error must not carry token values.
			for _, secret := range []string{c.access, c.refresh} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaks a token value: %v", err)
				}
			}
		})
	}
}

// M2: KiroAuthFor serves the refreshed token even when persisting failed, and
// surfaces the failure via SaveError instead of failing the request.
func TestKiroAuthForServesTokenWhenSaveFails(t *testing.T) {
	dir := t.TempDir()
	savedPath := filepath.Join(dir, "kiro-auth-token.json")
	raw, _ := json.Marshal(kiroSaved{
		AccessToken: "old-access", RefreshToken: "old-refresh",
		ExpiresAt:  time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano),
		AuthMethod: "social", Provider: "Google", Region: "us-east-1",
		ProfileArn: "arn:aws:codewhisperer:us-east-1:1:profile/ABC",
	})
	if err := os.WriteFile(savedPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"accessToken":"new-access","refreshToken":"new-refresh","expiresIn":3600}`)
	}))
	defer srv.Close()
	oldURL := kiroRefreshURL
	kiroRefreshURL = func(string) string { return srv.URL }
	defer func() { kiroRefreshURL = oldURL }()

	oldPath := kiroAccountPath
	kiroAccountPath = savedPath
	defer func() { kiroAccountPath = oldPath }()
	clearKiroAuthCache()
	defer clearKiroAuthCache()

	// Make persistence fail after the token file was read.
	defer failKiroWrites()()

	a, err := KiroAuthFor(context.Background(), "", false)
	if err != nil {
		t.Fatalf("refreshed token must still be served: %v", err)
	}
	if a.Token != "new-access" {
		t.Fatal("expected the refreshed access token")
	}
	if a.SaveError == "" {
		t.Fatal("save failure not surfaced on KiroAuth.SaveError")
	}
	if strings.Contains(a.SaveError, "new-access") || strings.Contains(a.SaveError, "new-refresh") {
		t.Fatal("SaveError leaks token values")
	}
}

// sqlLiteral must escape single quotes by doubling them (SQLite standard).
func TestSQLLiteralEscapesSingleQuotes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"it's", "it''s"},
		{"a'b'c", "a''b''c"},
		{"'", "''"},
		{`x'; DROP TABLE auth_kv; --`, `x''; DROP TABLE auth_kv; --`},
	} {
		if got := sqlLiteral(tc.in); got != tc.want {
			t.Errorf("sqlLiteral(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSaveKiroSelectsKeyAndValue(t *testing.T) {
	oldQuery, oldExec := kiroSQLiteQuery, kiroSQLiteExec
	defer func() { kiroSQLiteQuery, kiroSQLiteExec = oldQuery, oldExec }()

	var gotQuery, gotExec string
	kiroSQLiteQuery = func(_ context.Context, _ string, query string) ([][2]string, error) {
		gotQuery = query
		if !strings.Contains(query, "SELECT key, value FROM auth_kv") {
			return nil, nil
		}
		return [][2]string{{"kirocli:social:token", `{"access_token":"old","refresh_token":"old-rt"}`}}, nil
	}
	kiroSQLiteExec = func(_ context.Context, _ string, stmt string) error {
		gotExec = stmt
		return nil
	}

	err := saveKiro(context.Background(), kiroCred{
		method:  "social",
		dbKey:   "kirocli:social:token",
		access:  "new-access",
		refresh: "new-refresh",
		expires: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("saveKiro failed: %v (query=%q)", err, gotQuery)
	}
	if !strings.Contains(gotQuery, "SELECT key, value FROM auth_kv") {
		t.Fatalf("saveKiro query must select both key and value for 0x1f separator parsing, got: %q", gotQuery)
	}
	if !strings.Contains(gotExec, "UPDATE auth_kv SET value = ") || !strings.Contains(gotExec, "new-access") {
		t.Fatalf("unexpected UPDATE statement: %q", gotExec)
	}
}
