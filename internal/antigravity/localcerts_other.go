//go:build !windows

package antigravity

func readPlatformSystemCABundle() []byte {
	return nil
}
