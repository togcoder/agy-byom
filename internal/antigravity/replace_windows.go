//go:build windows

package antigravity

import (
	"errors"
	"syscall"
	"time"
	"unsafe"
)

const (
	moveFileReplaceExisting = 0x1
	moveFileWriteThrough    = 0x8
)

var moveFileExW = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// Windows returns these when another process (Antigravity, an editor, an
// antivirus scanner) has the destination open without FILE_SHARE_DELETE.
// The handle is usually short-lived, so retry briefly instead of failing the
// whole sync.
const (
	errorAccessDenied     = syscall.Errno(5)
	errorSharingViolation = syscall.Errno(32)
)

func isTransientFileError(err error) bool {
	return errors.Is(err, errorAccessDenied) || errors.Is(err, errorSharingViolation)
}

// replaceFile atomically replaces dst with src on Windows. os.Rename does not
// replace an existing destination on Windows, unlike Unix platforms.
func replaceFile(src, dst string) error {
	srcPtr, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 20; attempt++ {
		r1, _, callErr := moveFileExW.Call(
			uintptr(unsafe.Pointer(srcPtr)),
			uintptr(unsafe.Pointer(dstPtr)),
			moveFileReplaceExisting|moveFileWriteThrough,
		)
		if r1 != 0 {
			return nil
		}
		lastErr = callErr
		if !isTransientFileError(callErr) {
			break
		}
		// Back off up to 100ms per attempt. Antivirus scanners and editors
		// can hold the destination briefly right after a rename, so a short
		// fixed retry window is not always enough.
		delay := 10 * (attempt + 1)
		if delay > 100 {
			delay = 100
		}
		time.Sleep(time.Duration(delay) * time.Millisecond)
	}
	if lastErr != nil && lastErr != syscall.Errno(0) {
		return lastErr
	}
	return syscall.EINVAL
}
