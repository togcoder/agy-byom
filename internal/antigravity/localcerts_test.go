package antigravity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestEnsureLocalCertsCreatesValidChainAndBundle(t *testing.T) {
	dir := t.TempDir()
	// Provide a fake system CA bundle via SSL_CERT_FILE so the test works on all OSes.
	fakeSysCA := filepath.Join(dir, "sys-ca.pem")
	if err := os.WriteFile(fakeSysCA, []byte("# sys-ca-marker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", fakeSysCA)

	certsDir := filepath.Join(dir, "certs")
	paths, err := EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}
	if paths.BundlePath == "" {
		t.Fatalf("expected non-empty BundlePath")
	}

	caRaw, err := os.ReadFile(paths.CACert)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(caRaw)
	if block == nil {
		t.Fatalf("invalid CA PEM")
	}
	caCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	leafRaw, err := os.ReadFile(paths.ServerCert)
	if err != nil {
		t.Fatal(err)
	}
	leafBlock, _ := pem.Decode(leafRaw)
	if leafBlock == nil {
		t.Fatalf("invalid leaf PEM")
	}
	leafCert, err := x509.ParseCertificate(leafBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	for _, host := range []string{"127.0.0.1", "localhost"} {
		if _, err := leafCert.Verify(x509.VerifyOptions{
			Roots:     roots,
			DNSName:   host,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			t.Fatalf("verify leaf for %s: %v", host, err)
		}
	}

	if runtime.GOOS != "windows" {
		for _, k := range []string{paths.CAKey, paths.ServerKey} {
			info, err := os.Stat(k)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("expected 0600 on %s, got %v (err=%v)", k, info.Mode().Perm(), err)
			}
		}
	}

	bundleRaw, err := os.ReadFile(paths.BundlePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bundleRaw), "# sys-ca-marker") || !strings.Contains(string(bundleRaw), string(caRaw)) {
		t.Fatalf("ca-bundle.pem missing system CA or local CA")
	}

	// Second call must be idempotent (reuse existing certs).
	paths2, err := EnsureLocalCerts(certsDir)
	if err != nil {
		t.Fatalf("second EnsureLocalCerts: %v", err)
	}
	leafRaw2, _ := os.ReadFile(paths2.ServerCert)
	if string(leafRaw2) != string(leafRaw) {
		t.Fatalf("expected EnsureLocalCerts to reuse existing valid leaf cert")
	}
}

func TestReadSystemCABundleSkipsExcludedPathAndUsesWindowsFallback(t *testing.T) {
	dir := t.TempDir()
	exclude := filepath.Join(dir, "ca-bundle.pem")
	if err := os.WriteFile(exclude, []byte("self"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Setenv("SSL_CERT_FILE", strings.ToUpper(exclude))
		oldRead := readWindowsSystemCABundle
		t.Cleanup(func() { readWindowsSystemCABundle = oldRead })
		readWindowsSystemCABundle = func() []byte { return []byte("# win-roots\n") }

		got := readSystemCABundle(exclude)
		if string(got) != "# win-roots\n" {
			t.Fatalf("expected Windows fallback roots when SSL_CERT_FILE matches excludePath case-insensitively, got %q", got)
		}
	} else if !sameBundlePath(exclude, filepath.Join(dir, ".", "ca-bundle.pem")) {
		t.Fatalf("sameBundlePath should match cleaned paths")
	}
}

func TestInstallDesktopHookExportsAndScrubsSSLCertFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env.sh test")
	}
	_, cfg := isolateSyncEnv(t)
	t.Setenv("ZDOTDIR", "")
	sysCA := filepath.Join(t.TempDir(), "sys.pem")
	if err := os.WriteFile(sysCA, []byte("# sys\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", sysCA)

	st, err := InstallDesktopHook(cfg)
	if err != nil {
		t.Fatalf("InstallDesktopHook: %v", err)
	}
	raw, err := os.ReadFile(st.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `export SSL_CERT_FILE=`) || !strings.Contains(text, `AGY_BYOM_ORIG_SSL_CERT_FILE`) {
		t.Fatalf("expected env.sh to manage SSL_CERT_FILE cleanly, got:\n%s", text)
	}
}

// trustStoreTestCA builds a self-signed CA certificate usable both as a
// Keychain export fixture and as a PEM bundle fixture. The private key is
// returned so re-issued certificates can be signed by the real CA key.
func trustStoreTestCA(t *testing.T, cn string) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// TestInspectTrustStoreGapReportsKeychainOnlyCAs covers the whole gap
// computation and is deliberately platform-independent: it drives the
// internal inspectTrustStoreGap with a mocked `security` export, so it runs
// on Linux CI as well as macOS CI.
func TestInspectTrustStoreGapReportsKeychainOnlyCAs(t *testing.T) {
	_, _, sharedPEM := trustStoreTestCA(t, "shared-root")
	_, _, kcOnlyPEM := trustStoreTestCA(t, "keychain-only-corp-root")
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, sharedPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	orig := runTrustStoreCmd
	t.Cleanup(func() { runTrustStoreCmd = orig })
	runTrustStoreCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name != "security" || len(args) == 0 || args[0] != "find-certificate" {
			t.Fatalf("unexpected command %s %v", name, args)
		}
		// Both keychains return the same export: dedup must count certs once.
		return append(append([]byte{}, sharedPEM...), kcOnlyPEM...), nil
	}
	st := inspectTrustStoreGap(bundle, []string{"/kc/one", "/kc/two"})
	if !st.Checked || !st.Available {
		t.Fatalf("expected checked+available, got %+v", st)
	}
	// 2 unique certs even though both keychains exported them (4 raw DERs).
	if st.BundleCerts != 1 || st.KeychainCerts != 2 {
		t.Fatalf("cert counts: bundle=%d keychain=%d", st.BundleCerts, st.KeychainCerts)
	}
	if st.MissingCerts != 1 || st.MissingSubjects != 1 {
		t.Fatalf("missing counts: certs=%d subjects=%d", st.MissingCerts, st.MissingSubjects)
	}
	if len(st.MissingSample) != 1 || !strings.Contains(st.MissingSample[0], "keychain-only-corp-root") {
		t.Fatalf("missing sample: %v", st.MissingSample)
	}
	if st.Note == "" {
		t.Fatalf("expected warning note")
	}
}

// TestInspectTrustStoreGapIgnoresNonCAAndDuplicateSubjects verifies that a
// re-issued encoding of the same CA (different serial, same subject) and a
// non-CA leaf are not reported as missing CA subjects.
func TestInspectTrustStoreGapIgnoresNonCAAndDuplicateSubjects(t *testing.T) {
	cert, caKey, certPEM := trustStoreTestCA(t, "same-subject-root")
	// A re-issued encoding of the same CA (different serial, same subject) must
	// not be reported as a missing subject; a non-CA leaf must not count either.
	// The re-issue MUST be signed by the CA's own key (x509 rejects a signer
	// whose public key does not match the parent's).
	reissued := *cert
	reissued.SerialNumber = big.NewInt(2)
	reDER, err := x509.CreateCertificate(rand.Reader, &reissued, cert, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "system-identity-leaf"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, cert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	orig := runTrustStoreCmd
	t.Cleanup(func() { runTrustStoreCmd = orig })
	runTrustStoreCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		out := append([]byte{}, certPEM...)
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: reDER})...)
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})...)
		return out, nil
	}
	st := inspectTrustStoreGap(bundle, []string{"/kc/one", "/kc/two"})
	if st.KeychainCerts != 3 {
		t.Fatalf("expected 3 unique keychain certs, got %d", st.KeychainCerts)
	}
	if st.MissingCerts != 2 {
		t.Fatalf("expected 2 missing DERs (reissue + leaf), got %d", st.MissingCerts)
	}
	if st.MissingSubjects != 0 || len(st.MissingSample) != 0 || st.Note != "" {
		t.Fatalf("expected no missing subjects/warning, got %+v", st)
	}
}

// TestInspectTrustStoreGapDeduplicatesKeychainCerts pins the de-duplication
// contract directly: the same root exported by both system keychains must be
// counted once.
func TestInspectTrustStoreGapDeduplicatesKeychainCerts(t *testing.T) {
	_, _, sharedPEM := trustStoreTestCA(t, "shared-root")
	_, _, kcOnlyPEM := trustStoreTestCA(t, "keychain-only-corp-root")
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, sharedPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	orig := runTrustStoreCmd
	t.Cleanup(func() { runTrustStoreCmd = orig })
	runTrustStoreCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		// Every keychain returns the SAME two certs -> 6 raw DERs, 2 unique.
		return append(append([]byte{}, sharedPEM...), kcOnlyPEM...), nil
	}
	st := inspectTrustStoreGap(bundle, []string{"/kc/one", "/kc/two", "/kc/three"})
	if st.KeychainCerts != 2 {
		t.Fatalf("expected 2 unique keychain certs, got %d", st.KeychainCerts)
	}
	if st.MissingCerts != 1 || st.MissingSubjects != 1 {
		t.Fatalf("missing counts: certs=%d subjects=%d", st.MissingCerts, st.MissingSubjects)
	}
}

// TestInspectTrustStoreGapDegradesGracefully covers the failure paths: an
// unavailable `security` binary, an unreadable bundle and an empty bundle
// path must all degrade to a Note instead of an error.
func TestInspectTrustStoreGapDegradesGracefully(t *testing.T) {
	orig := runTrustStoreCmd
	t.Cleanup(func() { runTrustStoreCmd = orig })
	runTrustStoreCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, errors.New("security unavailable")
	}
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, []byte("not-pem"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := inspectTrustStoreGap(bundle, []string{"/kc/one"})
	if !st.Checked || st.Available || st.Note == "" {
		t.Fatalf("expected checked, unavailable, noted; got %+v", st)
	}
	st = inspectTrustStoreGap(filepath.Join(t.TempDir(), "missing.pem"), []string{"/kc/one"})
	if st.Available || st.Note == "" {
		t.Fatalf("expected graceful missing-bundle note, got %+v", st)
	}
	st = inspectTrustStoreGap("", []string{"/kc/one"})
	if st.Available || st.Note == "" {
		t.Fatalf("expected graceful empty-bundle note, got %+v", st)
	}
}

// TestInspectTrustStoreGapOnDarwinSmokeTest exercises the exported entry
// point against the real macOS keychains (read-only). It only asserts the
// shape of the result, never a specific count, because the system roots
// differ per macOS release.
func TestInspectTrustStoreGapOnDarwinSmokeTest(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Keychain comparison is macOS-only")
	}
	_, _, certPEM := trustStoreTestCA(t, "darwin-smoke-root")
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	st := InspectTrustStoreGap(bundle)
	if !st.Checked {
		t.Fatalf("expected Checked=true on macOS, got %+v", st)
	}
	if !st.Available {
		t.Skipf("Keychain not readable on this host: %s", st.Note)
	}
	if st.KeychainCerts <= 0 {
		t.Fatalf("expected keychain certificates, got %+v", st)
	}
}

// TestInspectTrustStoreGapNonDarwinIsNoop asserts the exported entry point
// never touches the Keychain off macOS.
func TestInspectTrustStoreGapNonDarwinIsNoop(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("non-darwin behavior")
	}
	orig := runTrustStoreCmd
	t.Cleanup(func() { runTrustStoreCmd = orig })
	runTrustStoreCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		t.Fatalf("must not run %s on %s", name, runtime.GOOS)
		return nil, nil
	}
	st := InspectTrustStoreGap("/nonexistent/ca-bundle.pem")
	if st.Checked || st.Available || st.Note == "" {
		t.Fatalf("expected unchecked no-op, got %+v", st)
	}
}

// TestParsePEMCertificatesSkipsNonCertBlocks verifies the PEM walker only
// returns CERTIFICATE blocks.
func TestParsePEMCertificatesSkipsNonCertBlocks(t *testing.T) {
	_, _, certPEM := trustStoreTestCA(t, "parse-root")
	raw := append([]byte("# comment\n-----BEGIN EC PRIVATE KEY-----\nZm9v\n-----END EC PRIVATE KEY-----\n"), certPEM...)
	ders := parsePEMCertificates(raw)
	if len(ders) != 1 {
		t.Fatalf("expected 1 DER, got %d", len(ders))
	}
	if len(parsePEMCertificates(nil)) != 0 {
		t.Fatalf("expected 0 DERs for nil input")
	}
}

// TestComputeTrustStoreGapDedupesBothSides exercises the pure gap arithmetic
// without any file or process access, on every platform.
func TestComputeTrustStoreGapDedupesBothSides(t *testing.T) {
	_, _, sharedPEM := trustStoreTestCA(t, "shared-root")
	_, _, kcOnlyPEM := trustStoreTestCA(t, "keychain-only-corp-root")
	bundle := parsePEMCertificates(sharedPEM)
	kc := parsePEMCertificates(append(append([]byte{}, sharedPEM...), kcOnlyPEM...))
	gap := computeTrustStoreGap(bundle, kc)
	if gap.BundleCerts != 1 || gap.KeychainCerts != 2 {
		t.Fatalf("counts: bundle=%d keychain=%d", gap.BundleCerts, gap.KeychainCerts)
	}
	if gap.MissingCerts != 1 || gap.MissingSubjects != 1 {
		t.Fatalf("missing: certs=%d subjects=%d", gap.MissingCerts, gap.MissingSubjects)
	}
	// Duplicated inputs must not change the result.
	gap2 := computeTrustStoreGap(append(bundle, bundle...), append(kc, kc...))
	if gap2.BundleCerts != gap.BundleCerts || gap2.KeychainCerts != gap.KeychainCerts ||
		gap2.MissingCerts != gap.MissingCerts || gap2.MissingSubjects != gap.MissingSubjects ||
		strings.Join(gap2.MissingSample, "|") != strings.Join(gap.MissingSample, "|") {
		t.Fatalf("duplicated inputs changed the gap: %+v vs %+v", gap2, gap)
	}
}
