package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agy-byom/internal/config"
)

// Antigravity IDE (the VS Code-based editor) is a separate product from the
// Antigravity Desktop App 2.0 / CLI. It does NOT read the CLI settings.json or
// the shell env hook. Instead its extension host reads two documented VS Code
// user settings when spawning the language server:
//
//   - "jetski.cloudCodeUrl"          → passed as --cloud_code_endpoint, so the
//     IDE model catalog (fetchAvailableModels) flows through the local gateway
//     and BYOM models appear in the IDE model picker next to native models.
//   - "codeiumDev.languageServerEnv" → merged into the language server process
//     environment; GEMINI_API_KEY + GOOGLE_GEMINI_BASE_URL make the IDE's
//     gemini-api:// custom model client talk to the local gateway.
//   - "codeiumDev.disableOneLS" → true. The IDE's default "One LS" mode spawns
//     the language server from the MAIN process, which ignores
//     languageServerEnv entirely (env = process.env + shell env only), so the
//     Gemini client gets no API key and BYOM chats fail with
//     "api key is required for Google AI backend". Disabling One LS makes the
//     extension host spawn the LS itself, which DOES merge languageServerEnv.
//
// The settings file is JSONC: VS Code accepts comments and trailing commas
// there, and users annotate their setup with them. The sync therefore edits
// the managed leaves in place and keeps every comment, trailing comma and
// indentation of the rest of the file.
//
// Ownership is explicit. The value agy-byom replaces is recorded in an
// ownership sidecar next to the settings file, so a rollback restores exactly
// what agy-byom owns. A value the user owns - their own env URL, their own
// certificate, their own API key - is never touched and never stored.
const (
	ideCloudCodeURLKey = "jetski.cloudCodeUrl"
	ideLSEnvKey        = "codeiumDev.languageServerEnv"
	ideDisableOneLSKey = "codeiumDev.disableOneLS"
	ideLocalAPIKey     = "agy-byom-local"
	// ideBackupSuffix is appended to the settings path for the one-time
	// exact backup of the original file.
	ideBackupSuffix = ".agy-byom.bak"
)

// The state of the IDE user settings file, for machine-readable consumers.
// The state is the answer to "what will agy-byom do with this file?".
const (
	// IDESettingsStateMissing: the settings file does not exist. The sync
	// creates it.
	IDESettingsStateMissing = "missing"
	// IDESettingsStateUnreadable: the file exists but cannot be read.
	IDESettingsStateUnreadable = "unreadable"
	// IDESettingsStateMalformed: the file exists but cannot be parsed, or
	// its shape is unusable. agy-byom does not modify such a file.
	IDESettingsStateMalformed = "malformed"
	// IDESettingsStateInSync: the file exists and carries the gateway
	// values.
	IDESettingsStateInSync = "in-sync"
	// IDESettingsStateNotInSync: the file exists but does not carry the
	// gateway values.
	IDESettingsStateNotInSync = "not-in-sync"
	// IDESettingsStateUserOverride: the user set their own value for a leaf
	// agy-byom manages. It is a warning, not a silent failure.
	IDESettingsStateUserOverride = "user-override"
	// IDESettingsStateStateCorrupt: the ownership sidecar exists but cannot
	// be read. agy-byom does not know what it owns then, so it does not
	// touch the settings file.
	IDESettingsStateStateCorrupt = "state-corrupt"
)

type IDESyncStatus struct {
	Installed      bool   `json:"installed"`      // IDE user-data dir detected on this machine
	SettingsPath   string `json:"settingsPath"`   // resolved settings.json path ("" when unknown)
	SettingsExists bool   `json:"settingsExists"` // settings.json file present
	BackupExists   bool   `json:"backupExists"`   // .agy-byom.bak present
	InSync         bool   `json:"inSync"`         // both keys point at this gateway
	CloudCodeURL   string `json:"cloudCodeUrl"`   // desired gateway endpoint
	Note           string `json:"note,omitempty"` // human-readable caveat (parse error, custom path, ...)

	// SettingsState is the machine-readable state of the settings file: one
	// of the IDESettingsState* values. It tells a consumer whether the file
	// is missing, unreadable, malformed, in sync, out of sync, or holds a
	// value the user set on purpose.
	//
	// RepairBlocked and StateCorrupt win over SettingsState: a consumer
	// that wants to know whether agy-byom may touch the file must look at
	// them first. A corrupt ownership sidecar is reported as
	// IDESettingsStateStateCorrupt, never as a healthy file.
	SettingsState string `json:"settingsState"`
	// RepairBlocked is true when the settings file exists but must not be
	// rewritten automatically: it cannot be read, cannot be parsed, or has a
	// shape agy-byom does not understand.
	RepairBlocked bool `json:"repairBlocked,omitempty"`
	// UserOverride is true when the user owns the value of a leaf agy-byom
	// would otherwise set. The sync leaves it alone and says so.
	UserOverride bool `json:"userOverride,omitempty"`
	// UserOverrideKeys lists the leaves the user owns.
	UserOverrideKeys []string `json:"userOverrideKeys,omitempty"`
	// OwnedKeys lists the leaves agy-byom owns, according to the ownership
	// sidecar.
	OwnedKeys []string `json:"ownedKeys,omitempty"`
	// StatePath is the path of the ownership sidecar.
	StatePath string `json:"statePath,omitempty"`
	// StateExists reports whether the ownership sidecar exists.
	StateExists bool `json:"stateExists,omitempty"`
	// StateCorrupt reports an ownership sidecar that cannot be read. The
	// sync does not touch the settings file in that case: the sidecar is the
	// only record of what agy-byom owns.
	StateCorrupt bool `json:"stateCorrupt,omitempty"`
	// GatewayValueLeft is true when a managed leaf still carries a value of
	// agy-byom's - the gateway URL, the local key sentinel or the agy-byom
	// CA bundle - that agy-byom does not own. After a cleanup this is what
	// was left behind; while the sync is active it is the state of the file.
	// The SettingsState alone cannot say this: a file that carries nothing
	// of ours is "not in sync", and a file that still points at the gateway
	// is "in sync".
	GatewayValueLeft bool `json:"gatewayValueLeft,omitempty"`
	// GatewayValueKeys lists the leaves that still carry such a value.
	GatewayValueKeys []string `json:"gatewayValueKeys,omitempty"`
}

// ideUserDataDir returns the Antigravity IDE user-data directory of this
// machine, or "" when it cannot be determined.
func ideUserDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	switch runtime.GOOS {
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(appData, "Antigravity IDE")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Antigravity IDE")
	default:
		cfgHome := os.Getenv("XDG_CONFIG_HOME")
		if cfgHome == "" {
			cfgHome = filepath.Join(home, ".config")
		}
		return filepath.Join(cfgHome, "Antigravity IDE")
	}
}

// ideUserDataDirExists reports whether the IDE user-data directory exists.
// Only then is the IDE installed.
func ideUserDataDirExists() bool {
	dir := ideUserDataDir()
	if dir == "" {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// DefaultIDESettingsPath returns the standard Antigravity IDE user settings.json
// location per OS, or "" when the IDE user-data directory does not exist.
func DefaultIDESettingsPath() string {
	if !ideUserDataDirExists() {
		return ""
	}
	return filepath.Join(ideUserDataDir(), "User", "settings.json")
}

func ResolveIDESettingsPath(cfg config.Config) string {
	if p := strings.TrimSpace(cfg.Antigravity.IDESettingsPath); p != "" {
		return p
	}
	return DefaultIDESettingsPath()
}

// ideSyncMode is what the IDE sync manages right now.
type ideSyncMode int

const (
	// ideModeOff: nothing to manage (no BYOM model, no orchestrator).
	ideModeOff ideSyncMode = iota
	// ideModeOrchestrator: the gateway URL only.
	ideModeOrchestrator
	// ideModeBYOM: the gateway URL and the language server env.
	ideModeBYOM
)

// ideModeFor reports what the sync has to manage for this configuration.
func ideModeFor(cfg config.Config) ideSyncMode {
	if hasEnabledBYOMModels(cfg) {
		return ideModeBYOM
	}
	if cfg.Antigravity.UnlockOrchestrator || len(cfg.Antigravity.ExtraOrchestrators) > 0 {
		return ideModeOrchestrator
	}
	return ideModeOff
}

// ideDesiredValues returns the values the sync wants to write, per leaf.
func ideDesiredValues(cfg config.Config, mode ideSyncMode) map[ideLeafID]string {
	out := map[ideLeafID]string{}
	if mode == ideModeOff {
		return out
	}
	base := EndpointBase(cfg)
	out[ideLeafCloudCodeURL] = ideJSONCQuote(base)
	if mode != ideModeBYOM {
		return out
	}
	out[ideLeafDisableOneLS] = "true"
	out[ideLeafEnvAPIKey] = ideJSONCQuote(ideLocalAPIKey)
	out[ideLeafEnvBaseURL] = ideJSONCQuote(base)
	if bundle := ideCertBundlePath(); bundle != "" {
		out[ideLeafEnvCertFile] = ideJSONCQuote(bundle)
	}
	return out
}

// ideRequiredLeaves returns the leaves that must carry the gateway values for
// the IDE to count as in sync. The model leaves only matter when a BYOM model
// is active; the gateway URL matters in every mode that needs the gateway.
func ideRequiredLeaves(mode ideSyncMode) []ideLeafID {
	switch mode {
	case ideModeBYOM:
		return []ideLeafID{ideLeafCloudCodeURL, ideLeafDisableOneLS, ideLeafEnvAPIKey, ideLeafEnvBaseURL}
	case ideModeOrchestrator:
		return []ideLeafID{ideLeafCloudCodeURL}
	}
	return nil
}

// ideModelLeaves returns the leaves that only matter for the BYOM models.
func ideModelLeaves() []ideLeafID {
	return []ideLeafID{ideLeafDisableOneLS, ideLeafEnvAPIKey, ideLeafEnvBaseURL, ideLeafEnvCertFile}
}

// ideAllLeaves returns every managed leaf.
func ideAllLeaves() []ideLeafID {
	out := make([]ideLeafID, 0, len(ideLeafOrder))
	out = append(out, ideLeafOrder...)
	return out
}

// ideCertBundlePath returns the CA bundle the gateway serves, or "" when it
// does not exist yet.
func ideCertBundlePath() string {
	cfgDir, err := config.DefaultConfigDir()
	if err != nil {
		return ""
	}
	bundle := filepath.Join(DefaultCertsDir(cfgDir), "ca-bundle.pem")
	if _, err := os.Stat(bundle); err != nil {
		return ""
	}
	return bundle
}

// ideLeafOursLike reports whether the current value of a leaf is one agy-byom
// wrote, so agy-byom may take it over. A value the user owns is never taken
// over: an arbitrary localhost URL, a real API key and a user certificate all
// stay untouched.
func ideLeafOursLike(id ideLeafID, current, base string) bool {
	switch id {
	case ideLeafEnvAPIKey:
		s, ok := ideRawString(current)
		return !ok || s == "" || s == ideLocalAPIKey
	case ideLeafEnvBaseURL:
		s, ok := ideRawString(current)
		if !ok || s == "" {
			return true
		}
		return strings.TrimRight(s, "/") == strings.TrimRight(base, "/")
	case ideLeafEnvCertFile:
		s, ok := ideRawString(current)
		return !ok || s == "" || isAGYByomCABundle(s)
	}
	// The two integration points are managed by agy-byom: the value it
	// replaces is recorded, so a rollback restores it.
	return true
}

// ideRawOrNil returns the raw value, or nil when the leaf does not exist.
func ideRawOrNil(raw string, present bool) json.RawMessage {
	if !present {
		return nil
	}
	return json.RawMessage(raw)
}

// ideRawIsTrue reports whether a raw JSON value is the literal true.
func ideRawIsTrue(raw string) bool {
	return strings.TrimSpace(raw) == "true"
}

// GetIDESyncStatus reports whether the IDE settings currently route through
// this gateway. It never writes anything.
func GetIDESyncStatus(cfg config.Config) IDESyncStatus {
	base := EndpointBase(cfg)
	path := ResolveIDESettingsPath(cfg)
	st := IDESyncStatus{
		Installed:     ideUserDataDirExists(),
		SettingsPath:  path,
		CloudCodeURL:  base,
		SettingsState: IDESettingsStateMissing,
	}
	if path == "" {
		return st
	}
	st.StatePath = ideStatePath(path)
	if _, err := os.Stat(path + ideBackupSuffix); err == nil {
		st.BackupExists = true
	}
	if _, err := os.Stat(st.StatePath); err == nil {
		st.StateExists = true
	}

	raw, err := readFileRetry(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st
		}
		st.SettingsState = IDESettingsStateUnreadable
		st.RepairBlocked = true
		st.Note = "settings.json could not be read; agy-byom will not modify it automatically"
		return st
	}
	st.SettingsExists = true

	doc, err := parseIDESettingsDoc(raw, true)
	if err != nil {
		st.SettingsState = IDESettingsStateMalformed
		st.RepairBlocked = true
		st.Note = "settings.json could not be parsed as JSON/JSONC; agy-byom will not modify it automatically"
		return st
	}

	own, oerr := loadIDEOwnership(path)
	if oerr != nil {
		// The sidecar is the only record of what agy-byom owns: without it
		// agy-byom cannot know what a rollback would restore, so the file is
		// not touched and the state says so.
		st.StateCorrupt = true
		st.RepairBlocked = true
		st.SettingsState = IDESettingsStateStateCorrupt
		st.Note = oerr.Error()
		return st
	}
	st.OwnedKeys = own.ownedLeaves()

	// The leaves that still carry a value of agy-byom's and that agy-byom
	// does not own: after a cleanup this is what was left behind.
	leftovers := ideGatewayValueLeaves(doc, own, base)
	st.GatewayValueLeft = len(leftovers) > 0
	st.GatewayValueKeys = leftovers

	mode := ideModeFor(cfg)
	inSync, overrides := ideEvalStatus(doc, own, cfg, mode)
	st.InSync = inSync
	st.UserOverride = len(overrides) > 0
	st.UserOverrideKeys = overrides
	note := st.Note
	switch {
	case st.UserOverride:
		st.SettingsState = IDESettingsStateUserOverride
		if note == "" {
			note = "the user set their own value for " + strings.Join(overrides, ", ") + "; agy-byom will not change it"
		}
	case inSync:
		st.SettingsState = IDESettingsStateInSync
	default:
		st.SettingsState = IDESettingsStateNotInSync
	}
	st.Note = note
	return st
}

// ideEvalStatus compares the settings document with the values the sync
// wants and reports the leaves the user owns.
func ideEvalStatus(doc *ideJSONCDoc, own *ideOwnership, cfg config.Config, mode ideSyncMode) (bool, []string) {
	if mode == ideModeOff {
		// Nothing is configured for the IDE, so an arbitrary settings.json
		// must never count as "in sync" (which would make SyncStatus.Active()
		// report true on an idle installation).
		return false, nil
	}
	desired := ideDesiredValues(cfg, mode)
	base := EndpointBase(cfg)
	inSync := true
	var overrides []string
	for _, id := range ideRequiredLeaves(mode) {
		want := desired[id]
		if want == "" {
			continue
		}
		leafPath := ideLeafPath(id)
		current, present := doc.rawValue(leafPath)
		state, owned := own.leaf(id)
		if owned && present && !ideRawEqual([]byte(current), state.Applied) {
			// The user changed the leaf after agy-byom wrote it: it is theirs
			// now, and agy-byom says so instead of failing silently.
			overrides = append(overrides, string(id))
			inSync = false
			continue
		}
		if present && ideRawEqual([]byte(current), []byte(want)) {
			continue
		}
		inSync = false
		if present && !ideLeafOursLike(id, current, base) {
			// The value belongs to the user: agy-byom cannot route through
			// the gateway without replacing it, and it will not.
			overrides = append(overrides, string(id))
		}
	}
	return inSync, overrides
}

// parseIDESettingsDoc parses the IDE settings document. A document that holds
// the literal null is treated as an empty object, the way VS Code does.
func parseIDESettingsDoc(raw []byte, exists bool) (*ideJSONCDoc, error) {
	if !exists {
		return parseIDEJSONCDoc([]byte("{}"))
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return parseIDEJSONCDoc([]byte("{}"))
	}
	return parseIDEJSONCDoc(raw)
}

// applyIDESettings merges the gateway values into the IDE user settings.
// Only the managed leaves change; every comment, trailing comma and
// indentation of the rest of the file survives, and a sync that changes
// nothing leaves the file byte-identical. The values it replaces are recorded
// in an ownership sidecar next to the settings file.
//
// Returns (applied=false, nil) when the IDE is not installed and no custom
// path is configured — that is a normal CLI-only machine, not an error.
func applyIDESettings(cfg config.Config) (bool, error) {
	path := ResolveIDESettingsPath(cfg)
	if path == "" {
		return false, nil
	}
	mode := ideModeFor(cfg)
	base := EndpointBase(cfg)

	raw, err := readFileRetry(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	doc, err := parseIDESettingsDoc(raw, exists)
	if err != nil {
		return false, fmt.Errorf("%s: %w (left untouched; fix JSON or set antigravity.ideSettingsPath)", path, err)
	}
	own, err := loadIDEOwnership(path)
	if err != nil {
		return false, err
	}
	prevSidecar, hadSidecar := readIDEOwnershipBytes(path)
	// A file written by an older agy-byom has no sidecar: adopt the leaves
	// that carry our markers, and only those.
	ideAdoptLegacyOwnership(doc, own, base, hadSidecar)

	changed, err := ideApplyLeaves(doc, own, cfg, mode, base)
	if err != nil {
		return false, err
	}

	if exists && changed {
		// The exact original is kept once, right before the first edit.
		if _, berr := os.Stat(path + ideBackupSuffix); errors.Is(berr, os.ErrNotExist) {
			if werr := os.WriteFile(path+ideBackupSuffix, raw, 0o600); werr != nil {
				return false, fmt.Errorf("write backup %s: %w", path+ideBackupSuffix, werr)
			}
		}
	}

	// The sidecar is written BEFORE the settings file: a crash in between
	// must not leave a changed file without a record of what agy-byom owns.
	if !own.empty() || hadSidecar {
		if err := saveIDEOwnership(path, own); err != nil {
			return false, err
		}
	}
	if changed {
		if err := ideWriteFileAtomic(path, doc.bytes(), ideSettingsFileMode(path)); err != nil {
			// The settings file did not change: put the sidecar back, so it
			// keeps describing the file that is on disk.
			ideRestoreOwnershipBytes(path, prevSidecar, hadSidecar)
			return false, err
		}
	}
	return true, nil
}

// ideApplyLeaves writes the values the sync wants into the document and
// records what it replaced in the ownership sidecar.
func ideApplyLeaves(doc *ideJSONCDoc, own *ideOwnership, cfg config.Config, mode ideSyncMode, base string) (bool, error) {
	desired := ideDesiredValues(cfg, mode)
	changed := false

	if mode == ideModeOrchestrator {
		// The model leaves are not wanted any more: restore the ones agy-byom
		// owns and keep the gateway URL.
		restored, err := ideRestoreLeaves(doc, own, ideModelLeaves())
		if err != nil {
			return changed, err
		}
		changed = changed || restored
		pruned, err := idePruneEnvContainer(doc, own)
		if err != nil {
			return changed, err
		}
		changed = changed || pruned
	}
	if mode == ideModeOff {
		// Nothing needs the gateway: restore every leaf agy-byom owns.
		restored, err := ideRestoreLeaves(doc, own, ideAllLeaves())
		if err != nil {
			return changed, err
		}
		changed = changed || restored
		pruned, err := idePruneEnvContainer(doc, own)
		if err != nil {
			return changed, err
		}
		changed = changed || pruned
	}

	if mode == ideModeBYOM {
		// The env container has to be an object when it exists: a container
		// of another shape is a file agy-byom must not rewrite.
		kind, exists := doc.valueKind([]string{ideLSEnvKey})
		switch {
		case !exists:
			created, err := doc.ensureObject(ideLSEnvKey)
			if err != nil {
				return changed, err
			}
			if created {
				own.EnvContainerCreated = true
				changed = true
			}
		case kind != ideJSONCObject:
			return changed, fmt.Errorf("settings key %q is not an object; left untouched", ideLSEnvKey)
		}
	}

	for _, id := range ideLeafOrder {
		want, ok := desired[id]
		if !ok {
			continue
		}
		leafPath := ideLeafPath(id)
		current, present := doc.rawValue(leafPath)
		state, owned := own.leaf(id)
		switch {
		case owned:
			if !present || !ideRawEqual([]byte(current), state.Applied) {
				// The user changed or deleted the leaf after agy-byom wrote
				// it: agy-byom does not take it over again.
				continue
			}
		case present && !ideLeafOursLike(id, current, base):
			// The value belongs to the user: agy-byom does not touch it.
			continue
		}
		if present && ideRawEqual([]byte(current), []byte(want)) {
			// The leaf already holds the value agy-byom wants: nothing to
			// write, and nothing to own.
			continue
		}
		if !owned {
			own.setLeaf(id, ideLeafState{
				HadOriginal: present,
				Original:    ideRawOrNil(current, present),
				Applied:     []byte(want),
			})
		} else {
			state.Applied = []byte(want)
			own.setLeaf(id, state)
		}
		if err := doc.setValue(leafPath, want); err != nil {
			return changed, err
		}
		changed = true
	}

	return changed, nil
}

// ideRestoreLeaves restores the given leaves to the value they had before
// agy-byom changed them. A leaf the user changed or deleted afterwards is
// left alone: agy-byom does not take it over again, and it is not a failure.
//
// A leaf agy-byom owns that it cannot restore IS a genuine cleanup failure:
// the error is returned, the file is left as it is and the caller must not
// claim the cleanup succeeded.
func ideRestoreLeaves(doc *ideJSONCDoc, own *ideOwnership, ids []ideLeafID) (bool, error) {
	changed := false
	for _, id := range ids {
		state, owned := own.leaf(id)
		if !owned {
			continue
		}
		leafPath := ideLeafPath(id)
		current, present := doc.rawValue(leafPath)
		if !present {
			// The user deleted the leaf: agy-byom does not re-create it.
			own.dropLeaf(id)
			continue
		}
		if !ideRawEqual([]byte(current), state.Applied) {
			// The user changed the leaf: it is theirs now.
			own.dropLeaf(id)
			continue
		}
		if state.HadOriginal {
			if err := doc.setValue(leafPath, string(state.Original)); err != nil {
				return changed, err
			}
		} else {
			if err := doc.deleteValue(leafPath); err != nil {
				return changed, err
			}
		}
		own.dropLeaf(id)
		changed = true
	}
	return changed, nil
}

// idePruneEnvContainer removes the env container when agy-byom created it and
// no leaf is left in it.
func idePruneEnvContainer(doc *ideJSONCDoc, own *ideOwnership) (bool, error) {
	if !own.EnvContainerCreated {
		return false, nil
	}
	if doc.memberCount([]string{ideLSEnvKey}) != 0 {
		return false, nil
	}
	if err := doc.deleteValue([]string{ideLSEnvKey}); err != nil {
		return false, err
	}
	own.EnvContainerCreated = false
	return true, nil
}

// ideAdoptLegacyOwnership recognizes the leaves an older agy-byom wrote
// before the ownership sidecar existed. The evidence has to be strong: the
// local API key sentinel. An arbitrary localhost URL is never adopted, and
// nothing is restored wholesale.
//
// The gateway URL is only adopted together with the "disableOneLS" switch:
// an older agy-byom wrote both at once, while a URL on its own may just as
// well be the user's own endpoint. A value that agy-byom cannot prove it
// wrote is preserved and reported, never removed.
func ideAdoptLegacyOwnership(doc *ideJSONCDoc, own *ideOwnership, base string, hadSidecar bool) {
	if hadSidecar || len(own.Leaves) > 0 {
		// The sidecar is the authoritative record once it exists.
		return
	}
	key, ok := doc.rawValue([]string{ideLSEnvKey, "GEMINI_API_KEY"})
	if !ok {
		return
	}
	if s, ok := ideRawString(key); !ok || s != ideLocalAPIKey {
		return
	}
	// The sentinel is ours. The leaves that carry our markers are ours too.
	if raw, ok := doc.rawValue([]string{ideDisableOneLSKey}); ok && ideRawIsTrue(raw) {
		own.setLeaf(ideLeafDisableOneLS, ideLeafState{Applied: []byte(raw)})
		if url, ok := doc.rawValue([]string{ideCloudCodeURLKey}); ok {
			if s, ok := ideRawString(url); ok && strings.TrimRight(s, "/") == strings.TrimRight(base, "/") {
				own.setLeaf(ideLeafCloudCodeURL, ideLeafState{Applied: []byte(url)})
			}
		}
	}
	own.setLeaf(ideLeafEnvAPIKey, ideLeafState{Applied: []byte(key)})
	if raw, ok := doc.rawValue([]string{ideLSEnvKey, "GOOGLE_GEMINI_BASE_URL"}); ok {
		if s, ok := ideRawString(raw); ok && strings.TrimRight(s, "/") == strings.TrimRight(base, "/") {
			own.setLeaf(ideLeafEnvBaseURL, ideLeafState{Applied: []byte(raw)})
		}
	}
	if raw, ok := doc.rawValue([]string{ideLSEnvKey, "SSL_CERT_FILE"}); ok {
		if s, ok := ideRawString(raw); ok && isAGYByomCABundle(s) {
			own.setLeaf(ideLeafEnvCertFile, ideLeafState{Applied: []byte(raw)})
		}
	}
}

// ideGatewayValueLeaves returns the managed leaves that still carry a value
// of agy-byom's and that agy-byom does not own: they are left behind on
// purpose, because they are the user's own values. A leaf that is simply
// absent is not left behind.
func ideGatewayValueLeaves(doc *ideJSONCDoc, own *ideOwnership, base string) []string {
	var out []string
	for _, id := range ideLeafOrder {
		raw, ok := doc.rawValue(ideLeafPath(id))
		if !ok {
			continue
		}
		if _, owned := own.leaf(id); owned {
			// agy-byom owns it: it is not left behind.
			continue
		}
		if ideLeafIsGatewayValue(id, raw, base) {
			out = append(out, string(id))
		}
	}
	return out
}

// ideLeafIsGatewayValue reports whether a value is unmistakably agy-byom's:
// the local API key sentinel, exactly this gateway's URL or the agy-byom CA
// bundle.
func ideLeafIsGatewayValue(id ideLeafID, raw, base string) bool {
	switch id {
	case ideLeafEnvAPIKey:
		s, ok := ideRawString(raw)
		return ok && s == ideLocalAPIKey
	case ideLeafEnvBaseURL, ideLeafCloudCodeURL:
		s, ok := ideRawString(raw)
		return ok && strings.TrimRight(s, "/") == strings.TrimRight(base, "/")
	case ideLeafEnvCertFile:
		s, ok := ideRawString(raw)
		return ok && isAGYByomCABundle(s)
	}
	return false
}

// removeIDESettings restores every leaf agy-byom owns in the IDE settings. A
// value the user owns is never touched, and a file that cannot be parsed is
// reported instead of being rewritten.
func removeIDESettings(cfg config.Config) error {
	path := ResolveIDESettingsPath(cfg)
	if path == "" {
		return nil
	}
	ids := make([]ideLeafID, 0, len(ideLeafOrder))
	ids = append(ids, ideLeafOrder...)
	return ideRestoreOwnedLeaves(cfg, path, ids)
}

// restoreIDESettingsLeaves restores only the given leaves of the IDE
// settings and leaves the other owned leaves in place. The leaf IDs are the
// dotted paths, e.g. "codeiumDev.languageServerEnv.GEMINI_API_KEY". It is
// the selective rollback.
func restoreIDESettingsLeaves(cfg config.Config, leaves []string) error {
	path := ResolveIDESettingsPath(cfg)
	if path == "" {
		return nil
	}
	ids := make([]ideLeafID, 0, len(leaves))
	for _, leaf := range leaves {
		leaf = strings.TrimSpace(leaf)
		if leaf == "" {
			continue
		}
		ids = append(ids, ideLeafID(leaf))
	}
	return ideRestoreOwnedLeaves(cfg, path, ids)
}

// ideRestoreOwnedLeaves restores the given owned leaves and cleans the
// ownership sidecar up when nothing is owned any more.
func ideRestoreOwnedLeaves(cfg config.Config, path string, ids []ideLeafID) error {
	raw, err := readFileRetry(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	doc, err := parseIDESettingsDoc(raw, true)
	if err != nil {
		return fmt.Errorf("%s: %w (left untouched; agy-byom cannot clean it)", path, err)
	}
	own, err := loadIDEOwnership(path)
	if err != nil {
		return err
	}
	_, hadSidecar := readIDEOwnershipBytes(path)
	// A file written by an older agy-byom has no sidecar: adopt the leaves
	// that carry our markers, and only those.
	ideAdoptLegacyOwnership(doc, own, EndpointBase(cfg), hadSidecar)

	changed, err := ideRestoreLeaves(doc, own, ids)
	if err != nil {
		return err
	}
	pruned, err := idePruneEnvContainer(doc, own)
	if err != nil {
		return err
	}
	changed = changed || pruned

	if changed {
		if err := ideWriteFileAtomic(path, doc.bytes(), ideSettingsFileMode(path)); err != nil {
			return err
		}
	}
	// The sidecar is cleaned up only after the rollback succeeded.
	if len(own.Leaves) == 0 && !own.EnvContainerCreated {
		if err := removeIDEOwnership(path); err != nil {
			return err
		}
	} else if err := saveIDEOwnership(path, own); err != nil {
		return err
	}
	// A gateway value that is present but NOT owned is the user's own value
	// (their env URL that happens to point at the gateway): agy-byom leaves
	// it alone and reports it in the status, it is not a failure. A leaf
	// agy-byom OWNS and could not restore is a genuine cleanup failure and
	// is reported as an error by the restore itself.
	return nil
}

// ideSettingsFileMode returns the mode the settings file keeps: the mode it
// has today, so the sync does not change the permissions the user chose.
func ideSettingsFileMode(path string) os.FileMode {
	if info, err := os.Stat(path); err == nil {
		if mode := info.Mode().Perm(); mode != 0 {
			return mode
		}
	}
	return 0o600
}

// readIDEOwnershipBytes returns the current sidecar bytes, so a failed write
// of the settings file can put the sidecar back.
func readIDEOwnershipBytes(settingsPath string) ([]byte, bool) {
	raw, err := readFileRetry(ideStatePath(settingsPath))
	if err != nil {
		return nil, false
	}
	return raw, true
}

// ideRestoreOwnershipBytes puts the sidecar back after a failed apply.
func ideRestoreOwnershipBytes(settingsPath string, raw []byte, existed bool) {
	p := ideStatePath(settingsPath)
	if !existed {
		_ = os.Remove(p)
		return
	}
	_ = ideWriteFileAtomic(p, raw, 0o600)
}

// parseIDESettings accepts plain JSON and JSONC (// and /* */ comments plus
// trailing commas), which VS Code allows in settings.json. Values are never
// rewritten from a lossy representation: comments are stripped only for
// parsing, and the sync edits the document in place.
func parseIDESettings(raw []byte) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err == nil {
		if doc == nil {
			// `null` decodes to a nil map; callers write into the result.
			doc = map[string]any{}
		}
		return doc, nil
	}
	cleaned := stripJSONC(string(raw))
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, fmt.Errorf("parse IDE settings.json: %w", err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

// stripJSONC removes comments and trailing commas while respecting string
// literals, so URLs like "http://…" inside values are never damaged.
func stripJSONC(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out.WriteByte(c)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				out.WriteByte('\n')
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++ // skip trailing '/' (loop increments once more)
		default:
			out.WriteByte(c)
		}
	}
	return removeTrailingCommas(out.String())
}

func removeTrailingCommas(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue // drop trailing comma
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

func isAGYByomCABundle(p string) bool {
	s := filepath.ToSlash(strings.TrimSpace(p))
	return strings.HasSuffix(s, "/certs/ca-bundle.pem") && strings.Contains(s, "agy-byom")
}
