//go:build windows

package antigravity

import (
	"fmt"
	"os"
	"reflect"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestWinEnvRegistryRoundTripAndTypeGuard(t *testing.T) {
	subkey := fmt.Sprintf(`Software\agy-byom-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	procRegDeleteKeyW := modAdvapi32.NewProc("RegDeleteKeyW")
	t.Cleanup(func() {
		if p, err := syscall.UTF16PtrFromString(subkey); err == nil {
			_, _, _ = procRegDeleteKeyW.Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(p)))
		}
	})

	changes := []winEnvChange{
		{Name: "CLOUD_CODE_URL", Value: "http://127.0.0.1:24180"},
		{Name: "Path", Value: `C:\Users\test\.local\bin;%SystemRoot%\system32`},
		{Name: "SSL_CERT_FILE", Value: `C:\Users\test\.agy-byom\certs\ca-bundle.pem`},
	}
	if err := writeWinEnvRegistryKey(syscall.HKEY_CURRENT_USER, subkey, changes, false); err != nil {
		t.Fatalf("writeWinEnvRegistryKey: %v", err)
	}

	// Also write a REG_DWORD value directly and verify readWinEnvRegistryKey ignores non-string types.
	sp, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		t.Fatal(err)
	}
	var k syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, sp, 0, syscall.KEY_SET_VALUE, &k); err != nil {
		t.Fatal(err)
	}
	np, err := syscall.UTF16PtrFromString("NON_STRING_DWORD")
	if err != nil {
		syscall.RegCloseKey(k)
		t.Fatal(err)
	}
	dword := uint32(42)
	r1, _, _ := procRegSetValueExW.Call(
		uintptr(k),
		uintptr(unsafe.Pointer(np)),
		0,
		uintptr(syscall.REG_DWORD),
		uintptr(unsafe.Pointer(&dword)),
		uintptr(4),
	)
	syscall.RegCloseKey(k)
	if r1 != 0 {
		t.Fatalf("RegSetValueExW DWORD failed: %v", syscall.Errno(r1))
	}

	got, err := readWinEnvRegistryKey(syscall.HKEY_CURRENT_USER, subkey, []string{
		"CLOUD_CODE_URL",
		"Path",
		"SSL_CERT_FILE",
		"NON_STRING_DWORD",
		"MISSING_VAR",
	})
	if err != nil {
		t.Fatalf("readWinEnvRegistryKey: %v", err)
	}
	want := map[string]string{
		"CLOUD_CODE_URL": "http://127.0.0.1:24180",
		"Path":           `C:\Users\test\.local\bin;%SystemRoot%\system32`,
		"SSL_CERT_FILE":  `C:\Users\test\.agy-byom\certs\ca-bundle.pem`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Delete values, including one that does not exist (must not error).
	del := []winEnvChange{
		{Name: "CLOUD_CODE_URL"},
		{Name: "SSL_CERT_FILE"},
		{Name: "NEVER_EXISTED"},
	}
	if err := writeWinEnvRegistryKey(syscall.HKEY_CURRENT_USER, subkey, del, false); err != nil {
		t.Fatalf("writeWinEnvRegistryKey delete: %v", err)
	}
	got2, err := readWinEnvRegistryKey(syscall.HKEY_CURRENT_USER, subkey, []string{"CLOUD_CODE_URL", "Path", "SSL_CERT_FILE"})
	if err != nil {
		t.Fatalf("readWinEnvRegistryKey after delete: %v", err)
	}
	want2 := map[string]string{
		"Path": `C:\Users\test\.local\bin;%SystemRoot%\system32`,
	}
	if !reflect.DeepEqual(got2, want2) {
		t.Fatalf("after delete got %v, want %v", got2, want2)
	}
}
