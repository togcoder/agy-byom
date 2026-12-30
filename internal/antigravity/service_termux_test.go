package antigravity

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/testenv"
)

func TestTermuxHasNoBackgroundService(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "android" {
		t.Skip("Termux only exists on Android")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PREFIX", t.TempDir())
	t.Setenv("ANDROID_ROOT", testenv.AndroidRoot(t))
	old := runServiceCmd
	t.Cleanup(func() { runServiceCmd = old })
	runServiceCmd = func(name string, args ...string) ([]byte, error) {
		t.Errorf("ran %s %v on Termux", name, args)
		return nil, nil
	}

	msg, err := InstallService("/bin/agy-byom")
	if err != nil || !strings.Contains(msg, "agy-byom serve") {
		t.Fatalf("InstallService = %q, %v", msg, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "systemd")); !os.IsNotExist(err) {
		t.Fatalf("a systemd unit was written: %v", err)
	}
	if ServiceInstalled() {
		t.Fatal("ServiceInstalled = true")
	}
	if ok, err := RestartService(); ok || err != nil {
		t.Fatalf("RestartService = %v, %v", ok, err)
	}
	if _, err := UninstallService(); err != nil {
		t.Fatal(err)
	}
}

func TestTermuxCABundleWhenEnvNamesOurOwn(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "android" {
		t.Skip("Termux only exists on Android")
	}
	prefix := t.TempDir()
	t.Setenv("PREFIX", prefix)
	t.Setenv("ANDROID_ROOT", testenv.AndroidRoot(t))
	t.Setenv("SSL_CERT_FILE", "/own/ca-bundle.pem")
	path := filepath.Join(prefix, "etc", "tls", "cert.pem")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("termux-bundle"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := systemCABundleCandidates
	t.Cleanup(func() { systemCABundleCandidates = old })
	systemCABundleCandidates = nil
	if got := string(readSystemCABundle("/own/ca-bundle.pem")); got != "termux-bundle" {
		t.Fatalf("readSystemCABundle = %q", got)
	}
}
