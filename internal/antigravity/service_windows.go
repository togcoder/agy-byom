//go:build windows

package antigravity

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	winDetachedProcess         = 0x00000008
	winCreateNewProcessGroup   = 0x00000200
	winCreateBreakawayFromJob  = 0x01000000
	winEventModifyState        = 0x0002
	winProcessQueryLimitedInfo = 0x1000
	winProcessCmdLineInfo      = 60
	winStatusInfoLenMismatch   = 0xC0000004
	winStatusBufferTooSmall    = 0xC0000023
	winStatusBufferOverflow    = 0x80000005
)

var (
	kernel32DLL = syscall.NewLazyDLL("kernel32.dll")
	ntdllDLL    = syscall.NewLazyDLL("ntdll.dll")

	procCreateEventW           = kernel32DLL.NewProc("CreateEventW")
	procOpenEventW             = kernel32DLL.NewProc("OpenEventW")
	procSetEvent               = kernel32DLL.NewProc("SetEvent")
	procQueryFullProcessImageW = kernel32DLL.NewProc("QueryFullProcessImageNameW")
	procNtQueryInformationProc = ntdllDLL.NewProc("NtQueryInformationProcess")
)

type winUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

// WindowsProcessInfo holds basic metadata for a running Windows process
// obtained via native Win32 APIs (zero external executables).
type WindowsProcessInfo struct {
	PID         int
	PPID        int
	Name        string
	Exe         string
	CommandLine string
}

func writeWindowsRunKeyPlatform(value string) error {
	keyPath, err := syscall.UTF16PtrFromString(windowsRunKeyPath)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	var disposition uint32
	r1, _, _ := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(keyPath)),
		0,
		0,
		0, // REG_OPTION_NON_VOLATILE
		uintptr(syscall.KEY_SET_VALUE),
		0,
		uintptr(unsafe.Pointer(&hKey)),
		uintptr(unsafe.Pointer(&disposition)),
	)
	if r1 != 0 {
		return fmt.Errorf("RegCreateKeyExW(%s): %w", windowsRunKeyPath, syscall.Errno(r1))
	}
	defer syscall.RegCloseKey(hKey)

	valName, err := syscall.UTF16PtrFromString(windowsRunValueName)
	if err != nil {
		return err
	}
	data, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	byteLen := uint32(len(data) * 2)
	r1, _, _ = procRegSetValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valName)),
		0,
		uintptr(syscall.REG_SZ),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(byteLen),
	)
	if r1 != 0 {
		return fmt.Errorf("RegSetValueExW(%s): %w", windowsRunValueName, syscall.Errno(r1))
	}
	return nil
}

func readWindowsRunKeyPlatform() (string, error) {
	keyPath, err := syscall.UTF16PtrFromString(windowsRunKeyPath)
	if err != nil {
		return "", err
	}
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, keyPath, 0, syscall.KEY_READ, &hKey); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return "", nil
		}
		return "", fmt.Errorf("RegOpenKeyEx(%s): %w", windowsRunKeyPath, err)
	}
	defer syscall.RegCloseKey(hKey)

	valName, err := syscall.UTF16PtrFromString(windowsRunValueName)
	if err != nil {
		return "", err
	}
	var typ, size uint32
	if err := syscall.RegQueryValueEx(hKey, valName, nil, &typ, nil, &size); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return "", nil
		}
		return "", fmt.Errorf("RegQueryValueEx(%s): %w", windowsRunValueName, err)
	}
	if size < 2 {
		return "", nil
	}
	buf := make([]uint16, size/2+1)
	if err := syscall.RegQueryValueEx(hKey, valName, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return "", fmt.Errorf("RegQueryValueEx(%s): %w", windowsRunValueName, err)
	}
	return syscall.UTF16ToString(buf), nil
}

func deleteWindowsRunKeyPlatform() error {
	keyPath, err := syscall.UTF16PtrFromString(windowsRunKeyPath)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, keyPath, 0, syscall.KEY_SET_VALUE, &hKey); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("RegOpenKeyEx(%s): %w", windowsRunKeyPath, err)
	}
	defer syscall.RegCloseKey(hKey)

	valName, err := syscall.UTF16PtrFromString(windowsRunValueName)
	if err != nil {
		return err
	}
	r1, _, _ := procRegDeleteValueW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valName)),
	)
	if r1 != 0 && syscall.Errno(r1) != syscall.ERROR_FILE_NOT_FOUND {
		return fmt.Errorf("RegDeleteValueW(%s): %w", windowsRunValueName, syscall.Errno(r1))
	}
	return nil
}

// ListWindowsProcesses enumerates running processes using
// CreateToolhelp32Snapshot, QueryFullProcessImageNameW, and
// NtQueryInformationProcess(ProcessCommandLineInformation).
func ListWindowsProcesses() ([]WindowsProcessInfo, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer syscall.CloseHandle(snap)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := syscall.Process32First(snap, &entry); err != nil {
		return nil, fmt.Errorf("Process32First: %w", err)
	}

	var out []WindowsProcessInfo
	for {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		info := WindowsProcessInfo{
			PID:  int(entry.ProcessID),
			PPID: int(entry.ParentProcessID),
			Name: name,
		}
		if entry.ProcessID > 0 {
			if h, err := syscall.OpenProcess(winProcessQueryLimitedInfo, false, entry.ProcessID); err == nil {
				info.Exe = queryProcessImageName(h)
				info.CommandLine = queryProcessCommandLine(h)
				_ = syscall.CloseHandle(h)
			}
		}
		out = append(out, info)

		if err := syscall.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out, nil
}

func queryProcessImageName(h syscall.Handle) string {
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r1, _, _ := procQueryFullProcessImageW.Call(
		uintptr(h),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

func queryProcessCommandLine(h syscall.Handle) string {
	var retLen uint32
	bufLen := uint32(512)
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, bufLen)
		r1, _, _ := procNtQueryInformationProc.Call(
			uintptr(h),
			winProcessCmdLineInfo,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(bufLen),
			uintptr(unsafe.Pointer(&retLen)),
		)
		status := uint32(r1)
		if status == 0 {
			us := (*winUnicodeString)(unsafe.Pointer(&buf[0]))
			if us.Buffer == nil || us.Length == 0 {
				return ""
			}
			count := int(us.Length / 2)
			return syscall.UTF16ToString(unsafe.Slice(us.Buffer, count))
		}
		if status == winStatusInfoLenMismatch || status == winStatusBufferTooSmall || status == winStatusBufferOverflow {
			if retLen > bufLen {
				bufLen = retLen + 64
				continue
			}
		}
		return ""
	}
	return ""
}

// SignalShutdownEvent signals the named shutdown event for pid if it exists.
// Returns true if the event was found and signaled.
func SignalShutdownEvent(pid int) bool {
	if pid <= 0 {
		return false
	}
	name, err := syscall.UTF16PtrFromString(ShutdownEventName(pid))
	if err != nil {
		return false
	}
	h, _, _ := procOpenEventW.Call(
		winEventModifyState,
		0,
		uintptr(unsafe.Pointer(name)),
	)
	if h == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	r1, _, _ := procSetEvent.Call(h)
	return r1 != 0
}

// ListenShutdownEvent creates Local\agy-byom-shutdown-<pid> and invokes
// onShutdown when another process signals it. Call stop() to tear down the
// event and waiter goroutine cleanly.
func ListenShutdownEvent(onShutdown func()) (stop func(), err error) {
	name, err := syscall.UTF16PtrFromString(ShutdownEventName(os.Getpid()))
	if err != nil {
		return func() {}, err
	}
	// Manual-reset, initially non-signaled.
	h, _, callErr := procCreateEventW.Call(
		0,
		1,
		0,
		uintptr(unsafe.Pointer(name)),
	)
	if h == 0 {
		return func() {}, fmt.Errorf("CreateEventW(%s): %w", ShutdownEventName(os.Getpid()), callErr)
	}
	handle := syscall.Handle(h)

	var (
		mu      sync.Mutex
		stopped bool
		done    = make(chan struct{})
	)
	go func() {
		defer close(done)
		ev, _ := syscall.WaitForSingleObject(handle, syscall.INFINITE)
		if ev != syscall.WAIT_OBJECT_0 {
			return
		}
		mu.Lock()
		shouldCall := !stopped
		mu.Unlock()
		if shouldCall && onShutdown != nil {
			onShutdown()
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			stopped = true
			mu.Unlock()
			_, _, _ = procSetEvent.Call(uintptr(handle))
			<-done
			_ = syscall.CloseHandle(handle)
		})
	}, nil
}

func stopWindowsServeProcessesPlatform(self int) error {
	procs, err := ListWindowsProcesses()
	if err != nil {
		return err
	}

	var targets []int
	for _, p := range procs {
		if p.PID == self {
			continue
		}
		if !isWindowsAgyByomExe(p.Name, p.Exe) {
			continue
		}
		if !isWindowsServeCommandLine(p.CommandLine) {
			continue
		}
		targets = append(targets, p.PID)
	}
	if len(targets) == 0 {
		return nil
	}

	// Ask each target to shut down gracefully via its named Win32 event.
	for _, pid := range targets {
		SignalShutdownEvent(pid)
	}

	// Wait up to 3s for graceful exit so defer releaseUserEnv() runs cleanly.
	deadline := time.Now().Add(3 * time.Second)
	remaining := targets
	for time.Now().Before(deadline) {
		var still []int
		for _, pid := range remaining {
			if isWindowsProcessAlive(pid) {
				still = append(still, pid)
			}
		}
		remaining = still
		if len(remaining) == 0 {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Fallback: TerminateProcess on any stubborn serve processes.
	for _, pid := range remaining {
		if h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE|syscall.SYNCHRONIZE, false, uint32(pid)); err == nil {
			_ = syscall.TerminateProcess(h, 1)
			_, _ = syscall.WaitForSingleObject(h, 1000)
			_ = syscall.CloseHandle(h)
		}
	}

	var survivors []int
	for _, pid := range remaining {
		if isWindowsProcessAlive(pid) {
			survivors = append(survivors, pid)
		}
	}
	if len(survivors) > 0 {
		return fmt.Errorf("agy-byom serve process(es) still running: %v", survivors)
	}
	return nil
}

func isWindowsAgyByomExe(name, exe string) bool {
	if strings.EqualFold(name, "agy-byom.exe") {
		return true
	}
	if exe != "" && strings.EqualFold(filepath.Base(exe), "agy-byom.exe") {
		return true
	}
	return false
}

func isWindowsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	ev, _ := syscall.WaitForSingleObject(h, 0)
	return ev != syscall.WAIT_OBJECT_0
}

func startHiddenServiceCmdPlatform(name string, args ...string) error {
	baseFlags := uint32(winCreateNoWindow | winDetachedProcess | winCreateNewProcessGroup)
	// Try breaking away from any parent Job Object (e.g. shells with KillOnJobClose)
	// so the gateway survives when the installer command exits. Fall back cleanly
	// if the job forbids breakaway (ERROR_ACCESS_DENIED).
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: baseFlags | winCreateBreakawayFromJob,
	}
	if err := cmd.Start(); err == nil {
		return nil
	}
	fallback := exec.Command(name, args...)
	fallback.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: baseFlags,
	}
	return fallback.Start()
}
