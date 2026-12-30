package antigravity

import (
	"os"
	"testing"

	"agy-byom/internal/testenv"
)

// Keep every test away from the developer's real user profile.
func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
