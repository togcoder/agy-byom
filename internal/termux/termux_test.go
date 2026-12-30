package termux

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agy-byom/internal/testenv"
)

func TestDetect(t *testing.T) {
	android := testenv.AndroidRoot(t)
	sdk := t.TempDir() // a desktop with ANDROID_ROOT pointing at the SDK
	for _, tc := range []struct {
		goos, prefix, androidRoot string
		want                      bool
	}{
		{"android", "/p", "", true},
		{"linux", "/p", android, true},
		{"linux", "/usr/local", sdk, false},
		{"linux", "/usr/local", "", false},
		{"linux", "", android, false},
		{"android", "", android, false},
		{"darwin", "/p", android, false},
	} {
		env := map[string]string{"PREFIX": tc.prefix, "ANDROID_ROOT": tc.androidRoot}
		if got := detect(tc.goos, func(k string) string { return env[k] }); got != tc.want {
			t.Errorf("detect(%q, %v) = %v, want %v", tc.goos, env, got, tc.want)
		}
	}
}

func TestNameservers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte("# x\nnameserver 8.8.8.8\nsearch lan\nnameserver bogus\nnameserver 2001:db8::1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []string{"8.8.8.8:53", "[2001:db8::1]:53"}
	if got := nameservers(path); !slices.Equal(got, want) {
		t.Fatalf("nameservers = %v, want %v", got, want)
	}
	if got := nameservers(path + ".missing"); got != nil {
		t.Fatalf("missing file: %v", got)
	}
}

func TestResolverDialsConfiguredServersInTurn(t *testing.T) {
	servers := []string{"127.0.0.2:5301", "127.0.0.3:5302"}
	r := resolver(servers)
	for _, want := range []string{servers[0], servers[1], servers[0]} {
		c, err := r.Dial(context.Background(), "udp", "127.0.0.1:53")
		if err != nil {
			t.Fatal(err)
		}
		got := c.RemoteAddr().String()
		c.Close()
		if got != want {
			t.Fatalf("dialed %s, want %s", got, want)
		}
	}
}

func TestSetCertFile(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(bundle, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ preset, bundle, want string }{
		{"", bundle, bundle},
		{"/mine.pem", bundle, "/mine.pem"},
		{"", bundle + ".missing", ""},
	} {
		t.Setenv("SSL_CERT_FILE", tc.preset)
		setCertFile(tc.bundle)
		if got := os.Getenv("SSL_CERT_FILE"); got != tc.want {
			t.Errorf("setCertFile(%q) with preset %q = %q, want %q", tc.bundle, tc.preset, got, tc.want)
		}
	}
}
