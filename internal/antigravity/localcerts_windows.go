//go:build windows

package antigravity

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"syscall"
	"time"
	"unsafe"
)

const (
	certStoreProvSystemW        = 10
	certStoreOpenExistingFlag   = 0x00004000
	certStoreReadOnlyFlag       = 0x00008000
	certSystemStoreCurrentUser  = 0x00010000
	certSystemStoreLocalMachine = 0x00020000
	x509ASNEncoding             = 0x00000001
)

// readPlatformSystemCABundle exports non-expired, deduplicated Root CA
// certificates from the Windows CurrentUser and LocalMachine ROOT stores using
// pure Win32 CryptoAPI via stdlib syscall (crypt32.dll, no powershell.exe).
// Output is UTF-8 PEM without BOM.
func readPlatformSystemCABundle() []byte {
	storeName, err := syscall.UTF16PtrFromString("ROOT")
	if err != nil {
		return nil
	}
	now := time.Now()
	seen := make(map[string]bool)
	var buf bytes.Buffer

	for _, location := range []uint32{certSystemStoreCurrentUser, certSystemStoreLocalMachine} {
		flags := location | certStoreOpenExistingFlag | certStoreReadOnlyFlag
		store, err := syscall.CertOpenStore(
			uintptr(certStoreProvSystemW),
			0,
			0,
			flags,
			uintptr(unsafe.Pointer(storeName)),
		)
		if err != nil || store == 0 {
			continue
		}
		var ctx *syscall.CertContext
		for {
			ctx, err = syscall.CertEnumCertificatesInStore(store, ctx)
			if err != nil || ctx == nil {
				break
			}
			if ctx.EncodingType != x509ASNEncoding || ctx.EncodedCert == nil || ctx.Length == 0 {
				continue
			}
			src := unsafe.Slice(ctx.EncodedCert, ctx.Length)
			der := make([]byte, len(src))
			copy(der, src)

			fp := certFingerprint(der)
			if seen[fp] {
				continue
			}
			cert, err := x509.ParseCertificate(der)
			if err != nil || !cert.NotAfter.After(now) {
				continue
			}
			seen[fp] = true
			_ = pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: der})
		}
		_ = syscall.CertCloseStore(store, 0)
	}
	if buf.Len() == 0 {
		return nil
	}
	return buf.Bytes()
}
