package antigravity

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// LocalCertPaths holds the generated loopback TLS material and combined CA bundle.
type LocalCertPaths struct {
	Dir        string
	CACert     string
	CAKey      string
	ServerCert string
	ServerKey  string
	BundlePath string // System CA bundle + local CA (empty if no system CA bundle file found)
}

var systemCABundleCandidates = []string{
	"/etc/ssl/certs/ca-certificates.crt",                // Debian/Ubuntu/Gentoo/Arch
	"/etc/pki/tls/certs/ca-bundle.crt",                  // Fedora/RHEL 6+
	"/etc/ssl/ca-bundle.pem",                            // openSUSE
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", // CentOS/RHEL 7+
	"/etc/ssl/cert.pem",                                 // macOS / Alpine / BSD
}

// DefaultCertsDir returns ~/.config/agy-byom/certs (or the platform config dir).
func DefaultCertsDir(configDir string) string {
	return filepath.Join(configDir, "certs")
}

// EnsureLocalCerts creates (or reuses) a local ECDSA Root CA, a 127.0.0.1/localhost
// server leaf certificate, and a combined system+local CA bundle so Antigravity's
// gRPC clients (voice-rap) trust local TLS termination without disabling system CAs.
func EnsureLocalCerts(dir string) (LocalCertPaths, error) {
	paths := LocalCertPaths{
		Dir:        dir,
		CACert:     filepath.Join(dir, "ca.crt"),
		CAKey:      filepath.Join(dir, "ca.key"),
		ServerCert: filepath.Join(dir, "server.crt"),
		ServerKey:  filepath.Join(dir, "server.key"),
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return LocalCertPaths{}, fmt.Errorf("create certs dir: %w", err)
	}

	caCert, caKey, caPEM, err := loadOrCreateCA(paths.CACert, paths.CAKey)
	if err != nil {
		return LocalCertPaths{}, err
	}
	if err := ensureLeafCert(paths.ServerCert, paths.ServerKey, caCert, caKey); err != nil {
		return LocalCertPaths{}, err
	}

	bundleCandidate := filepath.Join(dir, "ca-bundle.pem")
	if sysPEM := readSystemCABundle(bundleCandidate); len(sysPEM) > 0 {
		var buf bytes.Buffer
		buf.Write(sysPEM)
		if sysPEM[len(sysPEM)-1] != '\n' {
			buf.WriteByte('\n')
		}
		buf.Write(caPEM)
		if err := writeFileIfChanged(bundleCandidate, buf.Bytes(), 0o644); err != nil {
			return LocalCertPaths{}, fmt.Errorf("write ca-bundle.pem: %w", err)
		}
		paths.BundlePath = bundleCandidate
	}
	return paths, nil
}

func loadOrCreateCA(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	if cert, key, certPEM, err := loadValidCA(certPath, keyPath); err == nil {
		return cert, key, certPEM, nil
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate CA key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, nil, err
	}
	now := time.Now().Add(-5 * time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "agy-byom Local CA",
			Organization: []string{"agy-byom"},
		},
		NotBefore:             now,
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create CA cert: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := writeFileIfChanged(keyPath, keyPEM, 0o600); err != nil {
		return nil, nil, nil, err
	}
	if err := writeFileIfChanged(certPath, certPEM, 0o644); err != nil {
		return nil, nil, nil, err
	}
	return cert, key, certPEM, nil
}

func loadValidCA(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, nil, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, nil, err
	}
	ecKey, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return nil, nil, nil, errors.New("unexpected CA key type")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, nil, err
	}
	if !cert.IsCA || time.Now().Add(30*24*time.Hour).After(cert.NotAfter) {
		return nil, nil, nil, errors.New("CA expired or invalid")
	}
	return cert, ecKey, certPEM, nil
}

func ensureLeafCert(certPath, keyPath string, caCert *x509.Certificate, caKey *ecdsa.PrivateKey) error {
	if leafValid(certPath, keyPath, caCert) {
		return nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate server key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return err
	}
	now := time.Now().Add(-5 * time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "127.0.0.1",
			Organization: []string{"agy-byom"},
		},
		NotBefore:   now,
		NotAfter:    now.Add(825 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:    []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return fmt.Errorf("sign server cert: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := writeFileIfChanged(keyPath, keyPEM, 0o600); err != nil {
		return err
	}
	return writeFileIfChanged(certPath, certPEM, 0o644)
}

func leafValid(certPath, keyPath string, caCert *x509.Certificate) bool {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return false
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return false
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || len(pair.Certificate) == 0 {
		return false
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || time.Now().Add(30*24*time.Hour).After(cert.NotAfter) {
		return false
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	_, err = cert.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   "127.0.0.1",
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	return err == nil
}

func sameBundlePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

var readWindowsSystemCABundle = defaultReadWindowsSystemCABundle

// defaultReadWindowsSystemCABundle exports non-expired root CA certificates
// from the Windows LocalMachine and CurrentUser Root stores (deduplicated by
// thumbprint) as UTF-8 PEM bytes without BOM. It is read-only and never
// modifies the Windows trust store.
func defaultReadWindowsSystemCABundle() []byte {
	if runtime.GOOS != "windows" || testing.Testing() {
		return nil
	}
	const script = `$ErrorActionPreference='Stop'; $seen=[System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase); $now=Get-Date; $out=[System.Text.StringBuilder]::new(); foreach($loc in 'LocalMachine','CurrentUser'){ $s=New-Object System.Security.Cryptography.X509Certificates.X509Store('Root',$loc); $s.Open('ReadOnly'); try{ foreach($c in $s.Certificates){ if($c.NotAfter -gt $now -and $seen.Add($c.Thumbprint)){ $b=[Convert]::ToBase64String($c.RawData,'InsertLineBreaks'); [void]$out.AppendLine('-----BEGIN CERTIFICATE-----'); [void]$out.AppendLine($b); [void]$out.AppendLine('-----END CERTIFICATE-----') } } }finally{ $s.Close() } }; [Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false); [Console]::Write($out.ToString())`
	out, err := runHiddenCmd("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return nil
	}
	return bytes.TrimPrefix(out, []byte{0xEF, 0xBB, 0xBF})
}

func readSystemCABundle(excludePath string) []byte {
	var candidates []string
	if envPath := os.Getenv("SSL_CERT_FILE"); envPath != "" && !sameBundlePath(envPath, excludePath) {
		candidates = append(candidates, envPath)
	}
	candidates = append(candidates, systemCABundleCandidates...)
	for _, p := range candidates {
		if p == "" || sameBundlePath(p, excludePath) {
			continue
		}
		if raw, err := os.ReadFile(p); err == nil && len(raw) > 0 {
			return raw
		}
	}
	if runtime.GOOS == "windows" {
		return readWindowsSystemCABundle()
	}
	return nil
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

func writeFileIfChanged(path string, data []byte, mode os.FileMode) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cert-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(mode)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return replaceFile(tmpName, path)
}

// TrustStoreStatus is a read-only diagnostic of the macOS trust-store split:
// SSL_CERT_FILE consumers trust only the PEM bundle, while Security.framework
// clients (Safari, Chromium) trust the Keychain and ignore SSL_CERT_FILE
// entirely. Roots that exist only in the Keychain (corporate/custom CAs, some
// Apple-managed roots) are invisible to bundle consumers.
//
// KeychainCerts counts UNIQUE certificates: the same root is present in both
// SystemRootCertificates.keychain and System.keychain on stock macOS, and
// counting the raw exports would double-count every shared root.
type TrustStoreStatus struct {
	Checked         bool     `json:"checked"`
	Available       bool     `json:"available"`
	BundlePath      string   `json:"bundlePath,omitempty"`
	BundleCerts     int      `json:"bundleCerts"`
	KeychainCerts   int      `json:"keychainCerts"`
	MissingCerts    int      `json:"missingCerts"`
	MissingSubjects int      `json:"missingSubjects"`
	MissingSample   []string `json:"missingSample,omitempty"`
	Note            string   `json:"note,omitempty"`
}

// systemKeychainPaths are the two macOS system keychains that hold the
// publicly trusted roots. The user login keychain is deliberately NOT read:
// `security` may prompt for keychain access there, and this probe must stay
// free of GUI prompts.
var systemKeychainPaths = []string{
	"/System/Library/Keychains/SystemRootCertificates.keychain",
	"/Library/Keychains/System.keychain",
}

// runTrustStoreCmd is a test seam for the read-only `security` invocation.
var runTrustStoreCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// InspectTrustStoreGap reports macOS Keychain CA certificates that are missing
// from bundlePath (the SSL_CERT_FILE bundle). It only reads: `security
// find-certificate -a -p` exports PEM without touching trust settings, and the
// bundle is parsed, never written. On non-macOS systems, when the bundle is
// absent, or when `security` is unavailable it returns Checked=false (or
// Available=false) with a Note instead of failing.
func InspectTrustStoreGap(bundlePath string) TrustStoreStatus {
	if runtime.GOOS != "darwin" {
		return TrustStoreStatus{
			BundlePath: bundlePath,
			Note:       "Keychain trust-store comparison only applies to macOS",
		}
	}
	return inspectTrustStoreGap(bundlePath, systemKeychainPaths)
}

// inspectTrustStoreGap performs the comparison. It is intentionally free of
// any OS gate so the gap arithmetic and the read-only `security` invocation
// are covered by unit tests on Linux and macOS alike.
func inspectTrustStoreGap(bundlePath string, keychainPaths []string) TrustStoreStatus {
	st := TrustStoreStatus{BundlePath: bundlePath, Checked: true}
	if bundlePath == "" {
		st.Note = "no SSL_CERT_FILE bundle generated (no system CA bundle found)"
		return st
	}
	bundleRaw, err := os.ReadFile(bundlePath)
	if err != nil {
		st.Note = "cannot read CA bundle: " + err.Error()
		return st
	}
	bundleDERs := parsePEMCertificates(bundleRaw)
	kcDERs := readKeychainCertificates(keychainPaths)
	if len(kcDERs) == 0 {
		st.Note = "security find-certificate returned no certificates (unavailable or restricted)"
		return st
	}
	st.Available = true
	gap := computeTrustStoreGap(bundleDERs, kcDERs)
	st.BundleCerts = gap.BundleCerts
	st.KeychainCerts = gap.KeychainCerts
	st.MissingCerts = gap.MissingCerts
	st.MissingSubjects = gap.MissingSubjects
	st.MissingSample = gap.MissingSample
	if st.MissingSubjects > 0 {
		st.Note = "Keychain-only CA certificates are not trusted by SSL_CERT_FILE consumers; corporate/custom CAs added to Keychain must also be added to the PEM bundle (user login-keychain CAs are not covered by this probe)"
	}
	return st
}

// readKeychainCertificates exports the certificates of the given keychains
// read-only. A keychain that cannot be read is skipped; the caller decides
// whether the result is usable.
func readKeychainCertificates(keychainPaths []string) [][]byte {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var kcRaw []byte
	for _, kc := range keychainPaths {
		out, err := runTrustStoreCmd(ctx, "security", "find-certificate", "-a", "-p", kc)
		if err != nil {
			continue
		}
		kcRaw = append(kcRaw, out...)
	}
	return parsePEMCertificates(kcRaw)
}

// trustStoreGap holds the arithmetic result of comparing the PEM bundle with
// the Keychain exports.
type trustStoreGap struct {
	BundleCerts     int
	KeychainCerts   int
	MissingCerts    int
	MissingSubjects int
	MissingSample   []string
}

// computeTrustStoreGap compares the bundle and keychain DER sets. Both sides
// are de-duplicated by certificate fingerprint first, because the same root
// is exported by several system keychains on stock macOS and counting the
// raw exports would inflate every number.
func computeTrustStoreGap(bundleDERs, kcDERs [][]byte) trustStoreGap {
	bundleUnique := uniqueCertDERs(bundleDERs)
	kcUnique := uniqueCertDERs(kcDERs)

	gap := trustStoreGap{
		BundleCerts:   len(bundleUnique),
		KeychainCerts: len(kcUnique),
	}
	inBundle := make(map[string]bool, len(bundleUnique))
	bundleSubjects := make(map[string]bool, len(bundleUnique))
	for _, der := range bundleUnique {
		inBundle[certFingerprint(der)] = true
		if cert, err := x509.ParseCertificate(der); err == nil {
			bundleSubjects[cert.Subject.String()] = true
		}
	}
	for _, der := range kcUnique {
		if inBundle[certFingerprint(der)] {
			continue
		}
		gap.MissingCerts++
		cert, err := x509.ParseCertificate(der)
		// Only CA certificates matter for chain building; leaf identities in
		// the System keychain are expected to be absent from any CA bundle.
		if err != nil || !cert.IsCA || bundleSubjects[cert.Subject.String()] {
			continue
		}
		gap.MissingSubjects++
		if len(gap.MissingSample) < 10 {
			gap.MissingSample = append(gap.MissingSample, cert.Subject.String())
		}
	}
	return gap
}

// uniqueCertDERs removes duplicate certificates (same DER bytes) while
// preserving first-seen order.
func uniqueCertDERs(ders [][]byte) [][]byte {
	seen := make(map[string]bool, len(ders))
	out := make([][]byte, 0, len(ders))
	for _, der := range ders {
		fp := certFingerprint(der)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		out = append(out, der)
	}
	return out
}

// certFingerprint is the SHA-256 of the DER encoding; two certificates are
// the same certificate iff their DER encodings match.
func certFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// parsePEMCertificates extracts every CERTIFICATE block's DER bytes from raw.
func parsePEMCertificates(raw []byte) [][]byte {
	var ders [][]byte
	for {
		block, rest := pem.Decode(raw)
		if block == nil {
			return ders
		}
		if block.Type == "CERTIFICATE" {
			ders = append(ders, block.Bytes)
		}
		raw = rest
	}
}
