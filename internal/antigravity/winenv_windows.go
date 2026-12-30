//go:build windows

package antigravity

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

const (
	winCreateNoWindow = 0x08000000

	winHWNDBroadcast   = 0xffff
	winWMSettingChange = 0x001a
	winSMTOAbortIfHung = 0x0002
	winEnvBroadcastMs  = 5000
)

var (
	modAdvapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegCreateKeyExW     = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW      = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW     = modAdvapi32.NewProc("RegDeleteValueW")
	modUser32               = syscall.NewLazyDLL("user32.dll")
	procSendMessageTimeoutW = modUser32.NewProc("SendMessageTimeoutW")
)

// runHiddenCmd runs a console program without flashing a window: the gateway
// runs hidden (Startup launcher), so a plain child would open a console.
func runHiddenCmd(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winCreateNoWindow}
	return cmd.CombinedOutput()
}

func readWinEnvRegistry(machine bool, names []string) (map[string]string, error) {
	root, path := syscall.Handle(syscall.HKEY_CURRENT_USER), `Environment`
	if machine {
		root, path = syscall.HKEY_LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	}
	return readWinEnvRegistryKey(root, path, names)
}

func readWinEnvRegistryKey(root syscall.Handle, path string, names []string) (map[string]string, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var k syscall.Handle
	if err := syscall.RegOpenKeyEx(root, p, 0, syscall.KEY_READ, &k); err != nil {
		return nil, err
	}
	defer syscall.RegCloseKey(k)
	out := make(map[string]string, len(names))
	for _, n := range names {
		np, err := syscall.UTF16PtrFromString(n)
		if err != nil {
			continue
		}
		var typ, size uint32
		if syscall.RegQueryValueEx(k, np, nil, &typ, nil, &size) != nil || size < 2 {
			continue // not set
		}
		if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
			continue
		}
		buf := make([]uint16, size/2+1)
		if syscall.RegQueryValueEx(k, np, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
			continue
		}
		if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
			continue
		}
		out[n] = syscall.UTF16ToString(buf)
	}
	return out, nil
}

func writeWinEnvRegistry(changes []winEnvChange) error {
	return writeWinEnvRegistryKey(syscall.HKEY_CURRENT_USER, `Environment`, changes, true)
}

func writeWinEnvRegistryKey(root syscall.Handle, path string, changes []winEnvChange, broadcast bool) error {
	if len(changes) == 0 {
		return nil
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var k syscall.Handle
	var disp uint32
	r1, _, _ := procRegCreateKeyExW.Call(
		uintptr(root),
		uintptr(unsafe.Pointer(p)),
		0,
		0,
		0,
		uintptr(syscall.KEY_SET_VALUE|syscall.KEY_READ),
		0,
		uintptr(unsafe.Pointer(&k)),
		uintptr(unsafe.Pointer(&disp)),
	)
	if r1 != 0 {
		return fmt.Errorf("RegCreateKeyExW %s: %w", path, syscall.Errno(r1))
	}
	defer syscall.RegCloseKey(k)

	for _, c := range changes {
		np, err := syscall.UTF16PtrFromString(c.Name)
		if err != nil {
			return fmt.Errorf("encode value name %q: %w", c.Name, err)
		}
		if c.Value == "" {
			r1, _, _ := procRegDeleteValueW.Call(uintptr(k), uintptr(unsafe.Pointer(np)))
			if r1 != 0 && syscall.Errno(r1) != syscall.ERROR_FILE_NOT_FOUND {
				return fmt.Errorf("RegDeleteValueW %s: %w", c.Name, syscall.Errno(r1))
			}
			continue
		}
		val, err := syscall.UTF16FromString(c.Value)
		if err != nil {
			return fmt.Errorf("encode value %q: %w", c.Name, err)
		}
		typ := uint32(syscall.REG_SZ)
		if strings.EqualFold(c.Name, "Path") || strings.Contains(c.Value, "%") {
			typ = syscall.REG_EXPAND_SZ
		}
		byteLen := uint32(len(val) * 2)
		r1, _, _ := procRegSetValueExW.Call(
			uintptr(k),
			uintptr(unsafe.Pointer(np)),
			0,
			uintptr(typ),
			uintptr(unsafe.Pointer(&val[0])),
			uintptr(byteLen),
		)
		if r1 != 0 {
			return fmt.Errorf("RegSetValueExW %s: %w", c.Name, syscall.Errno(r1))
		}
	}

	if broadcast {
		broadcastWinEnvChange()
	}
	return nil
}

func broadcastWinEnvChange() {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMessageTimeoutW.Call(
		uintptr(winHWNDBroadcast),
		uintptr(winWMSettingChange),
		0,
		uintptr(unsafe.Pointer(envPtr)),
		uintptr(winSMTOAbortIfHung),
		uintptr(winEnvBroadcastMs),
		uintptr(unsafe.Pointer(&result)),
	)
}

func ensureWindowsUserPath(binDir string) (bool, error) {
	dir := strings.TrimSpace(binDir)
	if dir == "" {
		return false, nil
	}
	user, err := readWinEnv(false, []string{"Path"})
	if err != nil {
		return false, fmt.Errorf("read user Path: %w", err)
	}
	next, added := appendPathEntry(user["Path"], dir)
	if !added {
		return false, nil
	}
	if err := writeWinEnv([]winEnvChange{{Name: "Path", Value: next}}); err != nil {
		return false, fmt.Errorf("write user Path: %w", err)
	}
	return true, nil
}
