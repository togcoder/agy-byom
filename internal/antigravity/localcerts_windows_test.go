//go:build windows

package antigravity

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadPlatformSystemCABundleWindows(t *testing.T) {
	raw := readPlatformSystemCABundle()
	if len(raw) == 0 {
		t.Fatal("expected non-empty Windows ROOT CA bundle from CryptoAPI")
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("Windows CA bundle must not contain UTF-8 BOM")
	}

	ders := parsePEMCertificates(raw)
	if len(ders) == 0 {
		t.Fatal("expected at least one PEM certificate in Windows ROOT CA bundle")
	}

	seen := make(map[string]bool, len(ders))
	now := time.Now()
	for i, der := range ders {
		fp := certFingerprint(der)
		if seen[fp] {
			t.Fatalf("duplicate certificate fingerprint at index %d: %s", i, fp)
		}
		seen[fp] = true

		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("certificate %d failed to parse: %v", i, err)
		}
		if !cert.NotAfter.After(now) {
			t.Fatalf("certificate %d (%s) is expired: NotAfter=%v", i, cert.Subject, cert.NotAfter)
		}
	}
}

func TestEnsureLocalCertsGeneratesBundleOnWindowsWithoutSSLCertFile(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	certsDir := filepath.Join(t.TempDir(), "certs")
	paths, err := EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}
	if paths.BundlePath == "" {
		t.Fatal("expected EnsureLocalCerts to generate ca-bundle.pem on Windows via CryptoAPI")
	}
	bundleRaw, err := os.ReadFile(paths.BundlePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(bundleRaw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("ca-bundle.pem must not contain UTF-8 BOM")
	}
	caRaw, err := os.ReadFile(paths.CACert)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(bundleRaw, caRaw) {
		t.Fatal("ca-bundle.pem missing local CA")
	}
	block, _ := pem.Decode(caRaw)
	if block == nil {
		t.Fatal("invalid local CA PEM")
	}
	caFP := certFingerprint(block.Bytes)
	ders := parsePEMCertificates(bundleRaw)
	if len(ders) < 2 {
		t.Fatalf("expected system roots + local CA in ca-bundle.pem, got %d certs", len(ders))
	}
	foundLocal := false
	for _, der := range ders {
		if certFingerprint(der) == caFP {
			foundLocal = true
			break
		}
	}
	if !foundLocal {
		t.Fatal("local CA fingerprint not found in ca-bundle.pem")
	}
}
