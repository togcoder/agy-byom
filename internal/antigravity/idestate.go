package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
)

// The IDE sync keeps an ownership sidecar next to the IDE user settings.
// It records the value every managed leaf had before agy-byom changed it,
// so a rollback restores exactly what agy-byom owns and nothing else.
//
// Without it the cleanup has to guess ownership from the values it finds,
// which is how a user's own URL used to be reclaimed: any localhost address
// looked like agy-byom's own. The sidecar is the only evidence of ownership.
const (
	// ideStateSuffix is appended to the settings path for the sidecar.
	ideStateSuffix = ".agy-byom.state.json"
	// ideStateVersion is the current sidecar format version.
	ideStateVersion = 1
)

// ideLeafID identifies one leaf of the IDE settings document. The ID is the
// dotted path of the leaf and doubles as the key in the ownership sidecar.
type ideLeafID string

const (
	ideLeafCloudCodeURL ideLeafID = "jetski.cloudCodeUrl"
	ideLeafDisableOneLS ideLeafID = "codeiumDev.disableOneLS"
	ideLeafEnvAPIKey    ideLeafID = "codeiumDev.languageServerEnv.GEMINI_API_KEY"
	ideLeafEnvBaseURL   ideLeafID = "codeiumDev.languageServerEnv.GOOGLE_GEMINI_BASE_URL"
	ideLeafEnvCertFile  ideLeafID = "codeiumDev.languageServerEnv.SSL_CERT_FILE"
)

// ideLeafOrder is the order the managed leaves are written in, so the
// settings file stays stable between runs.
var ideLeafOrder = []ideLeafID{
	ideLeafCloudCodeURL,
	ideLeafDisableOneLS,
	ideLeafEnvAPIKey,
	ideLeafEnvBaseURL,
	ideLeafEnvCertFile,
}

// ideLeafPath returns the path of a managed leaf inside the settings
// document.
func ideLeafPath(id ideLeafID) []string {
	switch id {
	case ideLeafCloudCodeURL:
		return []string{ideCloudCodeURLKey}
	case ideLeafDisableOneLS:
		return []string{ideDisableOneLSKey}
	case ideLeafEnvAPIKey:
		return []string{ideLSEnvKey, "GEMINI_API_KEY"}
	case ideLeafEnvBaseURL:
		return []string{ideLSEnvKey, "GOOGLE_GEMINI_BASE_URL"}
	case ideLeafEnvCertFile:
		return []string{ideLSEnvKey, "SSL_CERT_FILE"}
	}
	return nil
}

// ideLeafState is what agy-byom did to one leaf.
type ideLeafState struct {
	// HadOriginal is true when the leaf existed in the settings file before
	// agy-byom changed it, so a rollback restores the value it had.
	HadOriginal bool `json:"hadOriginal"`
	// Original is the value the leaf had before agy-byom changed it.
	Original json.RawMessage `json:"original,omitempty"`
	// Applied is the value agy-byom last wrote for the leaf.
	Applied json.RawMessage `json:"applied,omitempty"`
}

// ideOwnership is the sidecar document: the record of what agy-byom owns.
type ideOwnership struct {
	// Version is the sidecar format version.
	Version int `json:"version"`
	// EnvContainerCreated is true when agy-byom created the
	// codeiumDev.languageServerEnv object itself. A rollback removes that
	// object again once it is empty.
	EnvContainerCreated bool `json:"envContainerCreated,omitempty"`
	// Leaves maps a leaf ID to what agy-byom did to it.
	Leaves map[string]ideLeafState `json:"leaves,omitempty"`
}

// empty reports whether the ownership records nothing at all. A sidecar
// that records nothing is not written: it would only litter the user's
// settings directory.
func (o *ideOwnership) empty() bool {
	if o == nil {
		return true
	}
	return len(o.Leaves) == 0 && !o.EnvContainerCreated
}

// leaf returns the recorded state of a leaf.
func (o *ideOwnership) leaf(id ideLeafID) (ideLeafState, bool) {
	if o == nil || o.Leaves == nil {
		return ideLeafState{}, false
	}
	st, ok := o.Leaves[string(id)]
	return st, ok
}

// setLeaf records what agy-byom did to a leaf.
func (o *ideOwnership) setLeaf(id ideLeafID, st ideLeafState) {
	if o.Leaves == nil {
		o.Leaves = map[string]ideLeafState{}
	}
	o.Leaves[string(id)] = st
}

// dropLeaf forgets a leaf: agy-byom does not own it any more.
func (o *ideOwnership) dropLeaf(id ideLeafID) {
	if o.Leaves == nil {
		return
	}
	delete(o.Leaves, string(id))
}

// ownedLeaves lists the leaves agy-byom owns, in a stable order.
func (o *ideOwnership) ownedLeaves() []string {
	if o == nil {
		return nil
	}
	out := make([]string, 0, len(o.Leaves))
	for id := range o.Leaves {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ideStatePath returns the path of the ownership sidecar of a settings file.
func ideStatePath(settingsPath string) string {
	return settingsPath + ideStateSuffix
}

// loadIDEOwnership reads the ownership sidecar. A missing sidecar yields an
// empty ownership: nothing may be restored that agy-byom does not own. A
// sidecar that cannot be read is an error, because it is the only record of
// what agy-byom owns.
func loadIDEOwnership(settingsPath string) (*ideOwnership, error) {
	p := ideStatePath(settingsPath)
	raw, err := readFileRetry(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &ideOwnership{Version: ideStateVersion, Leaves: map[string]ideLeafState{}}, nil
		}
		return nil, fmt.Errorf("read ownership sidecar %s: %w", p, err)
	}
	var own ideOwnership
	if err := json.Unmarshal(raw, &own); err != nil {
		return nil, fmt.Errorf("ownership sidecar %s is corrupt: %w", p, err)
	}
	if own.Version != ideStateVersion {
		return nil, fmt.Errorf("ownership sidecar %s has unsupported version %d", p, own.Version)
	}
	if own.Leaves == nil {
		own.Leaves = map[string]ideLeafState{}
	}
	return &own, nil
}

// saveIDEOwnership writes the ownership sidecar. The file is private and a
// rollback that changes nothing does not rewrite it.
func saveIDEOwnership(settingsPath string, own *ideOwnership) error {
	p := ideStatePath(settingsPath)
	if own.Version == 0 {
		own.Version = ideStateVersion
	}
	b, err := json.MarshalIndent(own, "", "  ")
	if err != nil {
		return fmt.Errorf("encode ownership sidecar: %w", err)
	}
	b = append(b, '\n')
	if existing, err := readFileRetry(p); err == nil && string(existing) == string(b) {
		return nil
	}
	return ideWriteFileAtomic(p, b, 0o600)
}

// removeIDEOwnership deletes the ownership sidecar.
func removeIDEOwnership(settingsPath string) error {
	p := ideStatePath(settingsPath)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove ownership sidecar %s: %w", p, err)
	}
	return nil
}

// ideWriteFileAtomic writes data to path atomically, with the given mode.
func ideWriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agy-byom-ide-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(mode)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return replaceFile(name, path)
}

// ideRawEqual reports whether two raw JSON values are the same value.
func ideRawEqual(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == 0 && len(b) == 0
	}
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		return false
	}
	return reflect.DeepEqual(av, bv)
}

// ideRawString returns the string a raw JSON value holds.
func ideRawString(raw string) (string, bool) {
	var s string
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return "", false
	}
	return s, true
}
