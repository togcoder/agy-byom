package main

import (
	"errors"
	"os"
	"testing"

	"agy-byom/internal/testenv"
)

// Keep every test hermetic: none may touch the real user profile, and doctor and verify must not run a real `agy`
// found on the developer's PATH (slow, and its output depends on the machine).
func TestMain(m *testing.M) {
	defaultPickerDeps = func() pickerDeps {
		return pickerDeps{lookPath: func(string) (string, error) { return "", errors.New("agy disabled in tests") }}
	}
	appInputFn = func(string, int) appInput { return appInput{ProcsInspectable: false, FetchesAvailable: false} }
	os.Exit(testenv.Run(m))
}
