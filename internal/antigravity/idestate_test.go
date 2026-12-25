package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestIDEOwnershipSidecarRoundTrip makes sure the ownership sidecar can be
// written and read back, and that it is a private file.
func TestIDEOwnershipSidecarRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")

	own := &ideOwnership{Version: ideStateVersion, Leaves: map[string]ideLeafState{}}
	own.setLeaf(ideLeafEnvAPIKey, ideLeafState{
		HadOriginal: false,
		Applied:     json.RawMessage(`"` + ideLocalAPIKey + `"`),
	})
	if err := saveIDEOwnership(path, own); err != nil {
		t.Fatalf("save: %v", err)
	}

	info, err := os.Stat(ideStatePath(path))
	if err != nil {
		t.Fatalf("the sidecar must exist: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("sidecar perms = %v, want 0600", info.Mode().Perm())
	}

	got, err := loadIDEOwnership(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Version != ideStateVersion {
		t.Fatalf("version = %d, want %d", got.Version, ideStateVersion)
	}
	state, ok := got.leaf(ideLeafEnvAPIKey)
	if !ok {
		t.Fatal("the leaf was not read back")
	}
	if !ideRawEqual(state.Applied, json.RawMessage(`"`+ideLocalAPIKey+`"`)) {
		t.Fatalf("applied = %s", state.Applied)
	}
}

// TestIDEOwnershipMissingSidecarIsEmpty makes sure a machine that never ran
// agy-byom has no ownership: nothing may be restored that we do not own.
func TestIDEOwnershipMissingSidecarIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	own, err := loadIDEOwnership(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(own.Leaves) != 0 {
		t.Fatalf("a missing sidecar must not own anything: %v", own.Leaves)
	}
}

// TestIDEOwnershipCorruptSidecarIsReported makes sure a sidecar that cannot
// be read is an error: it is the only record of what agy-byom owns.
func TestIDEOwnershipCorruptSidecarIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(ideStatePath(path), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIDEOwnership(path); err == nil {
		t.Fatal("a corrupt sidecar must be reported")
	}
}

// TestIDEOwnershipUnsupportedVersionIsReported makes sure a sidecar written
// by a newer agy-byom is refused instead of being misread.
func TestIDEOwnershipUnsupportedVersionIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(ideStatePath(path), []byte(`{"version": 99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIDEOwnership(path); err == nil {
		t.Fatal("an unsupported sidecar version must be reported")
	}
}

// TestIDEOwnershipSaveIsIdempotent makes sure a rollback that changes
// nothing does not rewrite the sidecar.
func TestIDEOwnershipSaveIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	own := &ideOwnership{Version: ideStateVersion, Leaves: map[string]ideLeafState{}}
	if err := saveIDEOwnership(path, own); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(ideStatePath(path))
	if err != nil {
		t.Fatal(err)
	}
	if err := saveIDEOwnership(path, own); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(ideStatePath(path))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("the sidecar changed:\n%s\n%s", before, after)
	}
}
