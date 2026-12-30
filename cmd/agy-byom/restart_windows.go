//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"agy-byom/internal/antigravity"
)

const (
	winDetachedProcess       = 0x00000008
	winCreateNewProcessGroup = 0x00000200
	winMsgClose              = 0x0010
)

var (
	user32Restart             = syscall.NewLazyDLL("user32.dll")
	procEnumWindows           = user32Restart.NewProc("EnumWindows")
	procGetWindowThreadProcID = user32Restart.NewProc("GetWindowThreadProcessId")
	procPostMessageW          = user32Restart.NewProc("PostMessageW")
)

func platformRestartHost(base, _ string) restartHost {
	return restartHost{
		Find: func() ([]appInstance, error) {
			// The Desktop App and the VS Code-based Antigravity IDE; the IDE's
			// hub (agy.exe --hub) inherits the environment of the IDE process.
			all, err := antigravity.ListWindowsProcesses()
			if err != nil {
				return nil, err
			}
			var procs []rawProc
			for _, p := range all {
				if !strings.EqualFold(p.Name, "Antigravity.exe") && !strings.EqualFold(p.Name, "Antigravity IDE.exe") {
					continue
				}
				exe := p.Exe
				args := windowsCommandLineArgs(p.CommandLine)
				procs = append(procs, rawProc{
					PID:  p.PID,
					PPID: p.PPID,
					Exe:  exe,
					Args: args,
				})
			}
			return rootInstances(procs), nil
		},
		Quit: func(i appInstance) error {
			// Prefer WM_CLOSE to every top-level window belonging to i.PID so
			// Electron handles save prompts cleanly without invoking taskkill.
			if posted := postCloseToPIDWindows(i.PID); posted > 0 {
				return nil
			}
			// Fallback when the process has no top-level window.
			cmd := exec.Command("taskkill", "/PID", strconv.Itoa(i.PID), "/T")
			cmd.SysProcAttr = &syscall.SysProcAttr{
				HideWindow:    true,
				CreationFlags: winCreateNoWindow,
			}
			return cmd.Run()
		},
		Launch: func(i appInstance, env []string) (func() bool, error) {
			cmd := exec.Command(i.Exe, i.Args...)
			cmd.Env = append(os.Environ(), env...)
			cmd.SysProcAttr = &syscall.SysProcAttr{
				CreationFlags: winDetachedProcess | winCreateNewProcessGroup,
			}
			if err := cmd.Start(); err != nil {
				return nil, fmt.Errorf("%w", err)
			}
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(done)
			}()
			return func() bool {
				select {
				case <-done:
					return true
				default:
					return false
				}
			}, nil
		},
	}
}

// postCloseToPIDWindows sends WM_CLOSE to every top-level window owned by pid
// and returns the number of windows posted to.
func postCloseToPIDWindows(pid int) int {
	if pid <= 0 {
		return 0
	}
	target := uint32(pid)
	posted := 0
	cb := syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		var wndPID uint32
		procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&wndPID)))
		if wndPID == target {
			r1, _, _ := procPostMessageW.Call(hwnd, winMsgClose, 0, 0)
			if r1 != 0 {
				posted++
			}
		}
		return 1 // continue enumeration
	})
	procEnumWindows.Call(cb, 0)
	return posted
}
