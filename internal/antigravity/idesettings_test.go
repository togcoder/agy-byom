package antigravity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

// ideTestConfig points every path the IDE sync touches at a temp dir, so a
// test never reads the cert bundle or the settings of the real user.
func ideTestConfig(t *testing.T, settingsPath string) config.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join(home, ".config", "agy-byom"))
	cfg := config.DefaultConfig()
	cfg.Antigravity.IDESettingsPath = settingsPath
	cfg.Providers = []config.ProviderConfig{{
		ID:      "demo",
		Name:    "Demo",
		Enabled: true,
		API:     "anthropic-messages",
		BaseURL: "https://api.demo.example.com",
		APIKey:  config.NewSecret("sk-demo"),
		Models: []config.ModelConfig{{
			ID:      "demo-model",
			Alias:   "demo-model",
			Name:    "Demo Model",
			Enabled: true,
		}},
	}}
	return cfg
}

// ideWriteSettings writes a settings file and returns its path.
func ideWriteSettings(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestIDESettingsApplyPreservesSecretsAndKeys keeps the original promise: the
// unrelated user keys survive, the gateway keys are added, and the backup
// holds the exact original bytes.
func TestIDESettingsApplyPreservesSecretsAndKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	initial := `{
  "python.languageServer": "Pylance",
  "someExtension.secretToken": "super-secret-value",
  "codeiumDev.languageServerEnv": {"MY_CUSTOM_VAR": "keep-me"},
  "editor.fontSize": 14
}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := ideTestConfig(t, path)

	applied, err := applyIDESettings(cfg)
	if err != nil || !applied {
		t.Fatalf("applyIDESettings: applied=%v err=%v", applied, err)
	}

	raw, _ := os.ReadFile(path)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("result must be plain JSON: %v", err)
	}
	if doc["someExtension.secretToken"] != "super-secret-value" || doc["python.languageServer"] != "Pylance" || doc["editor.fontSize"] != float64(14) {
		t.Fatalf("unrelated user keys were clobbered: %v", doc)
	}
	base := EndpointBase(cfg)
	if doc[ideCloudCodeURLKey] != base {
		t.Fatalf("cloudCodeUrl = %v, want %s", doc[ideCloudCodeURLKey], base)
	}
	if doc[ideDisableOneLSKey] != true {
		t.Fatalf("disableOneLS = %v, want true (One LS drops languageServerEnv)", doc[ideDisableOneLSKey])
	}
	env := doc[ideLSEnvKey].(map[string]any)
	if env["MY_CUSTOM_VAR"] != "keep-me" || env["GEMINI_API_KEY"] != ideLocalAPIKey || env["GOOGLE_GEMINI_BASE_URL"] != base {
		t.Fatalf("env merge wrong: %v", env)
	}

	st := GetIDESyncStatus(cfg)
	if !st.InSync || !st.SettingsExists || !st.BackupExists {
		t.Fatalf("expected inSync status, got %+v", st)
	}
	if st.SettingsState != IDESettingsStateInSync {
		t.Fatalf("settings state = %q, want %q", st.SettingsState, IDESettingsStateInSync)
	}

	// Backup must contain the original bytes (with the secret) at 0600.
	bak, err := os.ReadFile(path + ".agy-byom.bak")
	if err != nil || string(bak) != initial {
		t.Fatalf("backup mismatch: %v", err)
	}
	if info, err := os.Stat(path + ".agy-byom.bak"); err == nil && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("backup perms = %v, want 0600", info.Mode().Perm())
	}

	// Idempotent re-apply keeps everything.
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if !GetIDESyncStatus(cfg).InSync {
		t.Fatal("expected still inSync after re-apply")
	}

	// Remove only our keys.
	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("removeIDESettings: %v", err)
	}
	raw2, _ := os.ReadFile(path)
	var doc2 map[string]any
	_ = json.Unmarshal(raw2, &doc2)
	if _, ok := doc2[ideCloudCodeURLKey]; ok {
		t.Fatal("cloudCodeUrl should be removed")
	}
	if _, ok := doc2[ideDisableOneLSKey]; ok {
		t.Fatal("disableOneLS should be removed with our cloudCodeUrl")
	}
	env2, ok := doc2[ideLSEnvKey].(map[string]any)
	if !ok || len(env2) != 1 || env2["MY_CUSTOM_VAR"] != "keep-me" {
		t.Fatalf("user env entries lost on remove: %v", doc2[ideLSEnvKey])
	}
	if doc2["someExtension.secretToken"] != "super-secret-value" {
		t.Fatal("secret lost on remove")
	}
	if GetIDESyncStatus(cfg).InSync {
		t.Fatal("expected not inSync after remove")
	}
}

// TestIDESettingsApplyPreservesCommentsAndFormatting is the core of the fix:
// the user's comments, trailing commas and indentation survive the sync.
func TestIDESettingsApplyPreservesCommentsAndFormatting(t *testing.T) {
	original := `{
  // The user's own comment
  "editor.tabSize": 2, /* block comment */
  "url.setting": "https://example.com/a//b",
  "codeiumDev.languageServerEnv": {
    "MY_CUSTOM_VAR": "keep-me", // trailing comment
  },
}
`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("applyIDESettings on JSONC: %v", err)
	}
	raw, _ := os.ReadFile(path)
	got := string(raw)
	for _, want := range []string{
		"// The user's own comment",
		"/* block comment */",
		"// trailing comment",
		`"https://example.com/a//b"`,
		`"MY_CUSTOM_VAR": "keep-me",`,
		`"editor.tabSize": 2,`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("the sync lost %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(got, "{\n  // The user's own comment\n") {
		t.Fatalf("the document was re-serialized:\n%s", got)
	}

	doc, err := parseIDEJSONCDoc(raw)
	if err != nil {
		t.Fatalf("the result must still parse: %v", err)
	}
	base := EndpointBase(cfg)
	if v, ok := doc.rawValue([]string{ideCloudCodeURLKey}); !ok || v != `"`+base+`"` {
		t.Fatalf("cloudCodeUrl = %q", v)
	}
	if v, ok := doc.rawValue([]string{ideLSEnvKey, "GEMINI_API_KEY"}); !ok || v != `"`+ideLocalAPIKey+`"` {
		t.Fatalf("GEMINI_API_KEY = %q", v)
	}
	if !GetIDESyncStatus(cfg).InSync {
		t.Fatal("expected inSync after JSONC apply")
	}
}

// TestIDESettingsApplyIsByteIdenticalNoOp makes sure a sync that changes
// nothing does not rewrite the file.
func TestIDESettingsApplyIsByteIdenticalNoOp(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("the second apply rewrote the file:\n%s\n%s", first, second)
	}
}

// TestIDESettingsApplyWritesOwnershipSidecar makes sure the sidecar records
// what agy-byom replaced, and nothing else.
func TestIDESettingsApplyWritesOwnershipSidecar(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	own, err := loadIDEOwnership(path)
	if err != nil {
		t.Fatalf("the sidecar must exist: %v", err)
	}
	if own.Version != ideStateVersion {
		t.Fatalf("sidecar version = %d", own.Version)
	}
	if _, ok := own.leaf(ideLeafCloudCodeURL); !ok {
		t.Fatal("the cloudCodeUrl leaf must be owned")
	}
	if _, ok := own.leaf(ideLeafEnvAPIKey); !ok {
		t.Fatal("the API key leaf must be owned")
	}
	if _, ok := own.leaf(ideLeafEnvCertFile); ok {
		t.Fatal("a leaf that was not changed must not be owned")
	}
	info, err := os.Stat(ideStatePath(path))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("sidecar perms = %v, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(ideStatePath(path))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-demo") {
		t.Fatalf("the sidecar must not store a provider API key: %s", raw)
	}
	if strings.Contains(string(raw), "secretToken") {
		t.Fatalf("the sidecar must not store unrelated settings: %s", raw)
	}
}

// TestIDESettingsRemoveRestoresOriginalBytes makes sure the rollback puts
// the file back exactly as it was.
func TestIDESettingsRemoveRestoresOriginalBytes(t *testing.T) {
	original := `{"editor.fontSize": 14}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != original {
		t.Fatalf("the rollback did not restore the file:\ngot  %s\nwant %s", raw, original)
	}
	if _, err := os.Stat(ideStatePath(path)); err == nil {
		t.Fatal("the sidecar must be cleaned up after a successful rollback")
	}
}

// TestIDESettingsRemoveRestoresUserValue makes sure a value the user had
// before agy-byom started is restored, not deleted.
func TestIDESettingsRemoveRestoresUserValue(t *testing.T) {
	original := `{"jetski.cloudCodeUrl": "https://ide.example.com", "editor.fontSize": 14}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), EndpointBase(cfg)) {
		t.Fatalf("the gateway URL was not applied:\n%s", raw)
	}
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), "https://ide.example.com") {
		t.Fatalf("the user's own URL was not restored:\n%s", raw)
	}
}

// TestIDESettingsNeverClobbersRealGeminiKey makes sure a real key and a
// user's own base URL are never touched.
func TestIDESettingsNeverClobbersRealGeminiKey(t *testing.T) {
	path := ideWriteSettings(t, `{"codeiumDev.languageServerEnv":{"GEMINI_API_KEY":"real-user-key","GOOGLE_GEMINI_BASE_URL":"https://my-own-proxy.example.com"}}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("apply: %v", err)
	}
	raw, _ := os.ReadFile(path)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	env := doc[ideLSEnvKey].(map[string]any)
	if env["GEMINI_API_KEY"] != "real-user-key" || env["GOOGLE_GEMINI_BASE_URL"] != "https://my-own-proxy.example.com" {
		t.Fatalf("user-provided Gemini env was clobbered: %v", env)
	}
	// Remove must also leave the user's real values alone.
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(path)
	var doc2 map[string]any
	_ = json.Unmarshal(raw2, &doc2)
	env2 := doc2[ideLSEnvKey].(map[string]any)
	if env2["GEMINI_API_KEY"] != "real-user-key" {
		t.Fatalf("remove clobbered real key: %v", env2)
	}
	// The real key must never reach the sidecar.
	own, err := loadIDEOwnership(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := own.leaf(ideLeafEnvAPIKey); ok {
		t.Fatal("the sidecar must not own a leaf it did not change")
	}
}

// TestIDESettingsUserOverrideIsReported makes sure a value the user set is a
// warning, not a silent failure.
func TestIDESettingsUserOverrideIsReported(t *testing.T) {
	path := ideWriteSettings(t, `{"codeiumDev.languageServerEnv":{"GOOGLE_GEMINI_BASE_URL":"https://my-own-proxy.example.com"}}`)
	cfg := ideTestConfig(t, path)

	st := GetIDESyncStatus(cfg)
	if !st.UserOverride {
		t.Fatalf("the user override must be reported: %+v", st)
	}
	if st.SettingsState != IDESettingsStateUserOverride {
		t.Fatalf("settings state = %q, want %q", st.SettingsState, IDESettingsStateUserOverride)
	}
	if len(st.UserOverrideKeys) != 1 || st.UserOverrideKeys[0] != string(ideLeafEnvBaseURL) {
		t.Fatalf("user override keys = %v", st.UserOverrideKeys)
	}
}

// TestIDESettingsStatusStates covers the states a machine-readable consumer
// needs.
func TestIDESettingsStatusStates(t *testing.T) {
	dir := t.TempDir()
	cfg := ideTestConfig(t, filepath.Join(dir, "settings.json"))

	// MISSING: the file does not exist.
	st := GetIDESyncStatus(cfg)
	if st.SettingsState != IDESettingsStateMissing {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateMissing)
	}
	if st.SettingsExists || st.InSync {
		t.Fatalf("a missing file must not be in sync: %+v", st)
	}

	// MALFORMED: the file exists but cannot be parsed.
	cfg = ideTestConfig(t, ideWriteSettings(t, `{"editor.fontSize": 14,,}`))
	st = GetIDESyncStatus(cfg)
	if st.SettingsState != IDESettingsStateMalformed {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateMalformed)
	}
	if !st.RepairBlocked {
		t.Fatal("a malformed file must block the automatic repair")
	}
	if st.InSync {
		t.Fatal("a malformed file must never be reported as in sync")
	}

	// UNREADABLE: the path is a directory.
	unreadable := filepath.Join(dir, "unreadable.json")
	if err := os.MkdirAll(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	st = GetIDESyncStatus(ideTestConfig(t, unreadable))
	if st.SettingsState != IDESettingsStateUnreadable {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateUnreadable)
	}
	if !st.RepairBlocked {
		t.Fatal("an unreadable file must block the automatic repair")
	}

	// NOT IN SYNC: the file carries another URL.
	cfg = ideTestConfig(t, ideWriteSettings(t, `{"jetski.cloudCodeUrl": "https://ide.example.com"}`))
	st = GetIDESyncStatus(cfg)
	if st.SettingsState != IDESettingsStateNotInSync {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateNotInSync)
	}

	// IN SYNC.
	cfg = ideTestConfig(t, ideWriteSettings(t, `{}`))
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	st = GetIDESyncStatus(cfg)
	if st.SettingsState != IDESettingsStateInSync || !st.InSync {
		t.Fatalf("state = %q inSync = %v", st.SettingsState, st.InSync)
	}
}

// TestIDESettingsInstalledFollowsUserDataDir makes sure the IDE counts as
// installed only when its user-data directory exists.
func TestIDESettingsInstalledFollowsUserDataDir(t *testing.T) {
	cfg := ideTestConfig(t, filepath.Join(t.TempDir(), "settings.json"))
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	if GetIDESyncStatus(cfg).Installed {
		t.Fatal("the IDE is not installed without a user-data directory")
	}
	ideDir := ideUserDataDir()
	if err := os.MkdirAll(ideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !GetIDESyncStatus(cfg).Installed {
		t.Fatal("the IDE is installed when its user-data directory exists")
	}
}

// TestIDESettingsRejectsDuplicateManagedKey makes sure a file with a
// duplicated managed key is refused instead of being patched blindly.
func TestIDESettingsRejectsDuplicateManagedKey(t *testing.T) {
	original := "{\n  \"jetski.cloudCodeUrl\": \"http://127.0.0.1:1\",\n  \"jetski.cloudCodeUrl\": \"http://127.0.0.1:2\",\n}\n"
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err == nil {
		t.Fatal("a duplicate managed key must be refused")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != original {
		t.Fatalf("the file was modified:\n%s", raw)
	}
}

// TestIDESettingsCorruptSidecarBlocksApply makes sure a sidecar that cannot
// be read stops the sync: it is the only record of what agy-byom owns.
func TestIDESettingsCorruptSidecarBlocksApply(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)
	if err := os.WriteFile(ideStatePath(path), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	if _, err := applyIDESettings(cfg); err == nil {
		t.Fatal("a corrupt sidecar must stop the sync")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("the settings file was modified:\n%s", after)
	}
	st := GetIDESyncStatus(cfg)
	if !st.StateCorrupt {
		t.Fatalf("the corrupt sidecar must be reported: %+v", st)
	}
}

// TestIDESettingsNonObjectEnvContainerIsRefused makes sure a container that
// is not an object is left alone.
func TestIDESettingsNonObjectEnvContainerIsRefused(t *testing.T) {
	original := `{"codeiumDev.languageServerEnv": "not-an-object"}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err == nil {
		t.Fatal("a non-object env container must be refused")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != original {
		t.Fatalf("the file was modified:\n%s", raw)
	}
}

// TestIDESettingsOrchestratorOnlyKeepsGatewayURL makes sure the orchestrator
// mode still points the IDE at the gateway and restores the leaves it owns.
func TestIDESettingsOrchestratorOnlyKeepsGatewayURL(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	// BYOM mode first: the model leaves are applied and owned.
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), ideLocalAPIKey) {
		t.Fatalf("the BYOM leaves were not applied:\n%s", raw)
	}

	// Orchestrator-only mode: no BYOM model, but the orchestrator needs the
	// gateway URL.
	orch := ideTestConfig(t, path)
	orch.Providers = nil
	orch.Antigravity.UnlockOrchestrator = true
	if _, err := applyIDESettings(orch); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	got := string(raw)
	if !strings.Contains(got, `"`+EndpointBase(orch)+`"`) {
		t.Fatalf("the gateway URL is missing:\n%s", got)
	}
	if strings.Contains(got, ideLocalAPIKey) {
		t.Fatalf("the model leaves were not restored:\n%s", got)
	}
	st := GetIDESyncStatus(orch)
	if !st.InSync {
		t.Fatalf("the orchestrator mode must be in sync: %+v", st)
	}
	if st.SettingsState != IDESettingsStateInSync {
		t.Fatalf("state = %q", st.SettingsState)
	}
}

// TestIDESettingsPortChangeReapplies makes sure a new port is applied while
// the original value stays recorded.
func TestIDESettingsPortChangeReapplies(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	first := EndpointBase(cfg)

	cfg.Server.Port = cfg.Server.Port + 1
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), EndpointBase(cfg)) {
		t.Fatalf("the new port was not applied:\n%s", raw)
	}
	if strings.Contains(string(raw), first) {
		t.Fatalf("the old port is still there:\n%s", raw)
	}
	if !GetIDESyncStatus(cfg).InSync {
		t.Fatal("expected inSync after the port change")
	}
}

// TestIDESettingsSelectiveRollback makes sure a rollback can restore a
// single leaf and leave the others alone.
func TestIDESettingsSelectiveRollback(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := restoreIDESettingsLeaves(cfg, []string{string(ideLeafEnvBaseURL)}); err != nil {
		t.Fatalf("selective rollback: %v", err)
	}
	raw, _ := os.ReadFile(path)
	got := string(raw)
	if strings.Contains(got, `"GOOGLE_GEMINI_BASE_URL"`) {
		t.Fatalf("the leaf was not restored:\n%s", got)
	}
	if !strings.Contains(got, ideLocalAPIKey) {
		t.Fatalf("the other leaves must stay:\n%s", got)
	}
}

// TestIDESettingsLegacyMigrationIsConservative makes sure a file written by
// an older agy-byom is cleaned up, while an arbitrary localhost URL is
// never reclaimed.
func TestIDESettingsLegacyMigrationIsConservative(t *testing.T) {
	base := EndpointBase(ideTestConfig(t, ""))

	// The signature of an older agy-byom: the local API key sentinel plus
	// the gateway URL.
	legacy := `{"jetski.cloudCodeUrl": "` + base + `", "codeiumDev.disableOneLS": true, "codeiumDev.languageServerEnv": {"GEMINI_API_KEY": "` + ideLocalAPIKey + `", "GOOGLE_GEMINI_BASE_URL": "` + base + `"}}`
	path := ideWriteSettings(t, legacy)
	cfg := ideTestConfig(t, path)
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	got := string(raw)
	if strings.Contains(got, ideLocalAPIKey) || strings.Contains(got, base) {
		t.Fatalf("the legacy entries were not cleaned up:\n%s", got)
	}

	// A user's own localhost URL is never reclaimed.
	user := `{"codeiumDev.languageServerEnv": {"GOOGLE_GEMINI_BASE_URL": "http://localhost:9999"}}`
	path = ideWriteSettings(t, user)
	cfg = ideTestConfig(t, path)
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if string(raw) != user {
		t.Fatalf("a user-owned localhost URL was reclaimed:\n%s", raw)
	}
}

// TestIDESettingsNoEmptySidecarLeftBehind makes sure a first apply that
// changes nothing does not leave an empty sidecar next to the user's
// settings file.
func TestIDESettingsNoEmptySidecarLeftBehind(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	// The file already carries every value the sync wants.
	base := EndpointBase(cfg)
	initial := `{"jetski.cloudCodeUrl": "` + base + `", "codeiumDev.disableOneLS": true, "codeiumDev.languageServerEnv": {"GEMINI_API_KEY": "` + ideLocalAPIKey + `", "GOOGLE_GEMINI_BASE_URL": "` + base + `"}, "editor.fontSize": 14}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("the file was rewritten:\n%s", after)
	}
	own, err := loadIDEOwnership(path)
	if err != nil {
		return // no sidecar at all is fine too
	}
	if own.empty() {
		t.Fatalf("an empty sidecar was left behind: %+v", own)
	}
}

// TestIDESettingsSidecarOnlyWhenItRecordsSomething makes sure the sidecar
// appears only when agy-byom owns something.
func TestIDESettingsSidecarOnlyWhenItRecordsSomething(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	own, err := loadIDEOwnership(path)
	if err != nil {
		t.Fatal(err)
	}
	if own.empty() {
		t.Fatal("the apply owns the leaves it wrote")
	}
	if _, err := os.Stat(ideStatePath(path)); err != nil {
		t.Fatalf("the sidecar must exist after an apply: %v", err)
	}
}

// TestIDESettingsCleanupLeavesNothingBehind runs the REAL flow - apply,
// rollback, status - so the "what was left behind" signal cannot be
// confused with "not in sync": a clean rollback leaves no gateway value in
// the file, and the file is then simply not in sync.
func TestIDESettingsCleanupLeavesNothingBehind(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}

	st := GetIDESyncStatus(cfg)
	if st.GatewayValueLeft {
		t.Fatalf("nothing of ours is left in the file: %+v", st)
	}
	if len(st.GatewayValueKeys) != 0 {
		t.Fatalf("gateway value keys = %v, want none", st.GatewayValueKeys)
	}
	// The file carries nothing of ours any more: that is "not in sync", NOT
	// "something was left behind".
	if st.SettingsState != IDESettingsStateNotInSync {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateNotInSync)
	}
}

// TestIDESettingsCleanupReportsWhatIsLeft makes sure a value of agy-byom's
// that agy-byom does not own is REPORTED, not treated as a failure: the
// user owns that value, so the cleanup leaves it alone.
func TestIDESettingsCleanupReportsWhatIsLeft(t *testing.T) {
	base := EndpointBase(ideTestConfig(t, ""))
	// The user's own env base URL points at the gateway. agy-byom does not
	// own it, so it does not remove it - but the cleanup must say so.
	original := `{"codeiumDev.languageServerEnv": {"GOOGLE_GEMINI_BASE_URL": "` + base + `"}}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	// The user's own value is not a failure: the cleanup succeeds.
	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("a value the user owns must not fail the cleanup: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), base) {
		t.Fatalf("the user's own value was removed:\n%s", raw)
	}

	st := GetIDESyncStatus(cfg)
	if !st.GatewayValueLeft {
		t.Fatalf("the leftover must be reported: %+v", st)
	}
	if len(st.GatewayValueKeys) != 1 || st.GatewayValueKeys[0] != string(ideLeafEnvBaseURL) {
		t.Fatalf("gateway value keys = %v", st.GatewayValueKeys)
	}
}

// TestIDESettingsCorruptSidecarHasItsOwnState makes sure a consumer cannot
// read a corrupt sidecar as a healthy file.
func TestIDESettingsCorruptSidecarHasItsOwnState(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)
	if err := os.WriteFile(ideStatePath(path), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := GetIDESyncStatus(cfg)
	if st.SettingsState != IDESettingsStateStateCorrupt {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateStateCorrupt)
	}
	if !st.StateCorrupt || !st.RepairBlocked {
		t.Fatalf("the corrupt sidecar must be reported: %+v", st)
	}
}

// TestIDESettingsLegacyURLOnlyIsPreserved makes sure a file that only carries
// the gateway URL is not cleaned up on the strength of value equality alone:
// the URL may be the user's own endpoint. It is preserved and reported.
func TestIDESettingsLegacyURLOnlyIsPreserved(t *testing.T) {
	base := EndpointBase(ideTestConfig(t, ""))
	legacy := `{"jetski.cloudCodeUrl": "` + base + `", "editor.fontSize": 14}`
	path := ideWriteSettings(t, legacy)
	cfg := ideTestConfig(t, path)

	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("the cleanup must not fail: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), base) {
		t.Fatalf("the ambiguous endpoint was deleted:\n%s", raw)
	}
	if !strings.Contains(string(raw), "editor.fontSize") {
		t.Fatalf("the user's own key was lost:\n%s", raw)
	}
	st := GetIDESyncStatus(cfg)
	if !st.GatewayValueLeft {
		t.Fatalf("the ambiguous endpoint must be reported: %+v", st)
	}
}

// TestIDESettingsAmbiguousGatewayURLIsPreserved makes sure a preexisting IDE
// endpoint that happens to be the gateway URL survives a full sync: it may be
// the user's own endpoint, and agy-byom cannot prove it wrote it.
func TestIDESettingsAmbiguousGatewayURLIsPreserved(t *testing.T) {
	base := EndpointBase(ideTestConfig(t, ""))
	original := `{"jetski.cloudCodeUrl": "` + base + `"}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("the rollback must not fail: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), base) {
		t.Fatalf("the ambiguous endpoint was deleted:\n%s", raw)
	}
	st := GetIDESyncStatus(cfg)
	if !st.GatewayValueLeft {
		t.Fatalf("the ambiguous endpoint must be reported: %+v", st)
	}
	found := false
	for _, key := range st.GatewayValueKeys {
		if key == string(ideLeafCloudCodeURL) {
			found = true
		}
	}
	if !found {
		t.Fatalf("gateway value keys = %v, want the IDE endpoint", st.GatewayValueKeys)
	}
}

// TestIDESettingsUserOwnGatewayEnvURLSurvivesRollback is the scenario of the
// review: the user points their OWN language server env at the local
// gateway. The rollback restores exactly that and must not fail, must not
// tell the user to remove their own value, and the status must not blame
// the user.
func TestIDESettingsUserOwnGatewayEnvURLSurvivesRollback(t *testing.T) {
	base := EndpointBase(ideTestConfig(t, ""))
	original := `{"codeiumDev.languageServerEnv": {"GOOGLE_GEMINI_BASE_URL": "` + base + `"}}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("the rollback must not fail on the user's own endpoint: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), base) {
		t.Fatalf("the user's own endpoint was removed:\n%s", raw)
	}
	st := GetIDESyncStatus(cfg)
	if st.UserOverride {
		t.Fatalf("the status must not blame the user: %+v", st)
	}
}

// TestIDESettingsUserChangedLeafIsNotReclaimed makes sure a leaf the user
// changed after agy-byom wrote it is never taken over again.
func TestIDESettingsUserChangedLeafIsNotReclaimed(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	// The user replaces the value with one of their own.
	raw, _ := os.ReadFile(path)
	edited := strings.Replace(string(raw), `"GOOGLE_GEMINI_BASE_URL": "`+EndpointBase(cfg)+`"`, `"GOOGLE_GEMINI_BASE_URL": "https://my-own-proxy.example.com"`, 1)
	if edited == string(raw) {
		t.Fatalf("the test could not edit the file:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	// The next sync must not take the leaf back.
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), "https://my-own-proxy.example.com") {
		t.Fatalf("the user's own value was reclaimed:\n%s", raw)
	}
	// The status reports it as a deliberate override.
	st := GetIDESyncStatus(cfg)
	if !st.UserOverride || st.SettingsState != IDESettingsStateUserOverride {
		t.Fatalf("the user override must be reported: %+v", st)
	}
}

// TestIDESettingsRemoveKeepsUserChangedLeaf makes sure the rollback does
// not re-adopt a leaf the user changed, and does not re-create a leaf the
// user deleted.
func TestIDESettingsRemoveKeepsUserChangedLeaf(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	edited := strings.Replace(string(raw), `"GEMINI_API_KEY": "`+ideLocalAPIKey+`"`, `"GEMINI_API_KEY": "real-user-key"`, 1)
	if edited == string(raw) {
		t.Fatalf("the test could not edit the file:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), "real-user-key") {
		t.Fatalf("the user's own key was overwritten:\n%s", raw)
	}
	if strings.Contains(string(raw), ideLocalAPIKey) {
		t.Fatalf("the leaf agy-byom owns was not removed:\n%s", raw)
	}
}

// TestIDESettingsRemoveDoesNotRecreateDeletedLeaf makes sure a leaf the user
// deleted stays deleted.
func TestIDESettingsRemoveDoesNotRecreateDeletedLeaf(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	edited := strings.Replace(string(raw), `"jetski.cloudCodeUrl": "`+EndpointBase(cfg)+`", `, "", 1)
	if edited == string(raw) {
		t.Fatalf("the test could not edit the file:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), ideCloudCodeURLKey) {
		t.Fatalf("the deleted leaf was re-created:\n%s", raw)
	}
}

// TestIDESettingsNonObjectRootIsMalformed makes sure a settings file that is
// not an object is reported as malformed and never rewritten.
func TestIDESettingsNonObjectRootIsMalformed(t *testing.T) {
	original := `["not", "an", "object"]`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	st := GetIDESyncStatus(cfg)
	if st.SettingsState != IDESettingsStateMalformed {
		t.Fatalf("state = %q, want %q", st.SettingsState, IDESettingsStateMalformed)
	}
	if _, err := applyIDESettings(cfg); err == nil {
		t.Fatal("a document that is not an object must be refused")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != original {
		t.Fatalf("the file was modified:\n%s", raw)
	}
}

// TestIDESettingsRemoveReportsMalformedFile makes sure a cleanup that could
// not happen is reported instead of silently succeeding.
func TestIDESettingsRemoveReportsMalformedFile(t *testing.T) {
	original := `{"editor.fontSize": 14,,}`
	path := ideWriteSettings(t, original)
	cfg := ideTestConfig(t, path)

	if err := removeIDESettings(cfg); err == nil {
		t.Fatal("a malformed settings file must be reported")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != original {
		t.Fatalf("the malformed file was rewritten:\n%s", raw)
	}
}

// TestIDESettingsNotInstalledIsNoop makes sure a CLI-only machine is not
// touched.
func TestIDESettingsNotInstalledIsNoop(t *testing.T) {
	cfg := ideTestConfig(t, "")
	// Force auto-detection to a non-existent directory on every supported OS.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	applied, err := applyIDESettings(cfg)
	if err != nil || applied {
		t.Fatalf("expected noop when IDE absent, got applied=%v err=%v", applied, err)
	}
	st := GetIDESyncStatus(cfg)
	if st.Installed || st.InSync {
		t.Fatalf("expected not installed, got %+v", st)
	}
}

// TestIDESettingsBrokenJSONLeftUntouched makes sure a file that cannot be
// parsed is never rewritten.
func TestIDESettingsBrokenJSONLeftUntouched(t *testing.T) {
	broken := `{"editor.fontSize": 14,,}`
	path := ideWriteSettings(t, broken)
	cfg := ideTestConfig(t, path)

	if _, err := applyIDESettings(cfg); err == nil {
		t.Fatal("expected error for unparseable settings")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != broken {
		t.Fatal("broken settings file must be left byte-identical")
	}
}

// TestIDESettingsIPv6ApplyAndRemove makes sure the IPv6 endpoint is applied
// and cleaned up.
func TestIDESettingsIPv6ApplyAndRemove(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	cfg := ideTestConfig(t, path)
	cfg.Server.Host = "::1"
	cfg.Server.Port = 24180

	applied, err := applyIDESettings(cfg)
	if err != nil || !applied {
		t.Fatalf("applyIDESettings IPv6: applied=%v err=%v", applied, err)
	}
	st := GetIDESyncStatus(cfg)
	if !st.InSync || st.CloudCodeURL != "http://[::1]:24180" {
		t.Fatalf("expected inSync with IPv6 URL, got %+v", st)
	}

	// Changing port on IPv6 updates GOOGLE_GEMINI_BASE_URL cleanly, and remove cleans up.
	cfg.Server.Port = 24181
	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("re-apply IPv6 port: %v", err)
	}
	if st2 := GetIDESyncStatus(cfg); !st2.InSync || st2.CloudCodeURL != "http://[::1]:24181" {
		t.Fatalf("expected updated IPv6 port inSync, got %+v", st2)
	}

	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("removeIDESettings IPv6: %v", err)
	}
	raw, _ := os.ReadFile(path)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	if _, ok := doc[ideCloudCodeURLKey]; ok {
		t.Fatalf("expected %s removed for IPv6", ideCloudCodeURLKey)
	}
	if _, ok := doc[ideLSEnvKey]; ok {
		t.Fatalf("expected %s removed for IPv6, got %+v", ideLSEnvKey, doc[ideLSEnvKey])
	}
}

func TestApplyIDESettingsNoOpDoesNotWriteBackup(t *testing.T) {
	path := ideWriteSettings(t, `{"editor.fontSize": 14}`)
	var cfg config.Config
	cfg.Server.Port = 24180
	cfg.Antigravity.IDESettingsPath = path

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("idle applyIDESettings: %v", err)
	}
	if _, err := os.Stat(path + ideBackupSuffix); !os.IsNotExist(err) {
		t.Fatalf("no-op apply must not create backup: %v", err)
	}
}

func TestIDESettingsSidecarWithoutLeavesSkipsLegacyAdoption(t *testing.T) {
	base := EndpointBase(ideTestConfig(t, ""))
	path := ideWriteSettings(t, fmt.Sprintf(`{
  %q: %q,
  %q: true,
  %q: {
    "GEMINI_API_KEY": %q,
    "GOOGLE_GEMINI_BASE_URL": %q
  }
}`, ideCloudCodeURLKey, base, ideDisableOneLSKey, ideLSEnvKey, ideLocalAPIKey, base))
	// Existing sidecar with version 1 and empty leaves must prevent legacy adoption.
	own := &ideOwnership{Version: ideStateVersion, EnvContainerCreated: true}
	if err := saveIDEOwnership(path, own); err != nil {
		t.Fatal(err)
	}
	cfg := ideTestConfig(t, path)
	if err := removeIDESettings(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), ideLocalAPIKey) || !strings.Contains(string(raw), base) {
		t.Fatalf("existing sidecar should block legacy adoption, got:\n%s", raw)
	}
}
