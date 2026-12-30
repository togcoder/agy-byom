package antigravity

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/config"
)

func TestApplyAndRemoveSyncPreservesUserSettings(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	t.Setenv("ZDOTDIR", "")
	settingsPath := cfg.Antigravity.SettingsPath

	initial := `{
  "allowNonWorkspaceAccess": true,
  "model": "Gemini 4 Neon (High)",
  "trustedWorkspaces": ["/home/lucas/Documents/agy-byom"]
}`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial settings: %v", err)
	}
	cfg.Providers = []config.ProviderConfig{
		{
			ID:      "minimax",
			Name:    "Minimax",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.minimax.example.com",
			APIKey:  config.NewSecret("sk-mm"),
			Models: []config.ModelConfig{{
				ID:            "MiniMax-M3.1-Flash",
				Alias:         "minimax-m3.1-flash",
				Name:          "MiniMax M3.1 Flash",
				Enabled:       true,
				ContextWindow: 1000000,
				MaxTokens:     512000,
			}},
		},
		{
			ID:      "qwen",
			Name:    "Qwen",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.qwen.example.com",
			APIKey:  config.NewSecret("sk-qw"),
			Models: []config.ModelConfig{{
				ID:            "qwen4-max",
				Alias:         "qwen4-max",
				Name:          "Qwen 4 Max",
				Enabled:       true,
				Inputs:        []string{"text", "image", "video"},
				ContextWindow: 1000000,
				MaxTokens:     393216,
			}},
		},
	}
	config.AutoConfigureSmartRouting(&cfg)

	if err := applyCLISettings(cfg); err != nil {
		t.Fatalf("applyCLISettings: %v", err)
	}
	st := GetSyncStatus(cfg)
	if !st.BackupExists || len(st.SyncedKeys) != 2 || len(st.PendingKeys) != 0 {
		t.Fatalf("expected 2 synced models (MiniMax & Qwen) and backup, got %+v", st)
	}

	// Ensure original user settings were untouched AND customModels is a JSON array
	raw, _ := os.ReadFile(settingsPath)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	if doc["model"] != "Gemini 4 Neon (High)" {
		t.Fatalf("user model setting was clobbered: %+v", doc)
	}
	cmc := doc["customModelsConfig"].(map[string]any)
	arr, ok := cmc["customModels"].([]any)
	if !ok || len(arr) != 2 {
		t.Fatalf("expected customModels to be JSON array of length 2, got %#v", cmc["customModels"])
	}

	// Remove sync and verify cleanup
	st2, err := RemoveSync(cfg)
	if err != nil {
		t.Fatalf("RemoveSync: %v", err)
	}
	if len(st2.SyncedKeys) != 0 {
		t.Fatalf("expected 0 synced keys after remove, got %+v", st2)
	}
	raw2, _ := os.ReadFile(settingsPath)
	var doc2 map[string]any
	_ = json.Unmarshal(raw2, &doc2)
	if doc2["allowNonWorkspaceAccess"] != true {
		t.Fatalf("user setting lost after remove")
	}
}

func TestInteractiveHangRiskDetector(t *testing.T) {
	if r := detectInteractiveHangRisk("vim main.go"); r == "" {
		t.Fatalf("expected vim to be flagged")
	}
	if r := detectInteractiveHangRisk("git commit"); r == "" {
		t.Fatalf("expected bare git commit to be flagged")
	}
	if r := detectInteractiveHangRisk(`git commit -m "fix bug"`); r != "" {
		t.Fatalf("expected git commit -m to be allowed, got: %s", r)
	}
	if r := detectInteractiveHangRisk("go test ./..."); r != "" {
		t.Fatalf("expected go test to be allowed, got: %s", r)
	}
}

func TestCrossPlatformServiceTemplates(t *testing.T) {
	plist := buildLaunchAgentPlist(`/Users/dev/My & Apps/agy-byom`, `/Users/dev/Library/Logs/agy-byom.log`)
	if !strings.Contains(plist, `My &amp; Apps`) || !strings.Contains(plist, `<key>StandardOutPath</key>`) {
		t.Fatalf("unexpected LaunchAgent plist: %s", plist)
	}
	if err := xmlEscape(`/Users/dev/My & Apps/agy-byom`); err != `/Users/dev/My &amp; Apps/agy-byom` {
		t.Fatalf("unexpected xmlEscape: %s", err)
	}
	if q := quoteSystemdArg(`/opt/My "Apps"/agy-byom`); q != `"/opt/My \"Apps\"/agy-byom"` {
		t.Fatalf("unexpected quoteSystemdArg: %s", q)
	}
	winCmd, winArgs, err := buildWindowsRunCommand(`C:\Program Files\agy-byom\agy-byom.exe`)
	if err != nil || !strings.Contains(winCmd, `C:\Program Files\agy-byom\agy-byom.exe`) || !strings.Contains(winCmd, `serve --supervise`) || len(winArgs) < 2 {
		t.Fatalf("unexpected Windows Run command: %q %v (err=%v)", winCmd, winArgs, err)
	}
}

func TestApplyAndRemoveSyncSettingsChanged(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	t.Setenv("ZDOTDIR", "")

	if err := os.WriteFile(cfg.Antigravity.SettingsPath, []byte(`{"model":"Gemini 4 Neon (High)"}`), 0o600); err != nil {
		t.Fatalf("write CLI settings: %v", err)
	}
	if err := os.WriteFile(cfg.Antigravity.IDESettingsPath, []byte(`{"editor.fontSize":14}`), 0o600); err != nil {
		t.Fatalf("write IDE settings: %v", err)
	}

	addModel(&cfg, "alpha")

	// 1. First apply must report SettingsChanged=true across fresh surfaces.
	st, err := ApplySync(cfg)
	if err != nil {
		t.Fatalf("first ApplySync: %v", err)
	}
	if !st.InSync || !st.SettingsChanged {
		t.Fatalf("expected first apply inSync=true settingsChanged=true, got %+v", st)
	}
	rawJSON, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal SyncStatus: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"settingsChanged":true`) {
		t.Fatalf("expected settingsChanged:true in JSON, got %s", rawJSON)
	}

	// Rewind mtimes on CLI and IDE settings to verify idempotent apply does not rewrite them.
	past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(cfg.Antigravity.SettingsPath, past, past); err != nil {
		t.Fatalf("chtimes CLI settings: %v", err)
	}
	if err := os.Chtimes(cfg.Antigravity.IDESettingsPath, past, past); err != nil {
		t.Fatalf("chtimes IDE settings: %v", err)
	}

	// 2. Idempotent second apply must report SettingsChanged=false and leave JSON files untouched.
	st2, err := ApplySync(cfg)
	if err != nil {
		t.Fatalf("second ApplySync: %v", err)
	}
	if !st2.InSync || st2.SettingsChanged {
		t.Fatalf("expected idempotent apply inSync=true settingsChanged=false, got %+v", st2)
	}
	rawJSON2, err := json.Marshal(st2)
	if err != nil {
		t.Fatalf("marshal idempotent SyncStatus: %v", err)
	}
	if strings.Contains(string(rawJSON2), "settingsChanged") {
		t.Fatalf("expected settingsChanged omitted when false, got %s", rawJSON2)
	}
	if info, err := os.Stat(cfg.Antigravity.SettingsPath); err != nil || !info.ModTime().Equal(past) {
		t.Fatalf("CLI settings.json rewritten on idempotent apply: mtime=%v want %v (err=%v)", info.ModTime(), past, err)
	}
	if info, err := os.Stat(cfg.Antigravity.IDESettingsPath); err != nil || !info.ModTime().Equal(past) {
		t.Fatalf("IDE settings.json rewritten on idempotent apply: mtime=%v want %v (err=%v)", info.ModTime(), past, err)
	}

	// 3. Config change that does not affect Antigravity files stays SettingsChanged=false.
	cfg.Providers[0].APIKey = config.NewSecret("sk-rotated-key")
	cfg.Guardrails.MaxConcurrent = 7
	stNoop, err := ApplySync(cfg)
	if err != nil {
		t.Fatalf("non-sync config ApplySync: %v", err)
	}
	if stNoop.SettingsChanged {
		t.Fatalf("expected settingsChanged=false when only API key/guardrails changed, got %+v", stNoop)
	}

	// 4. Adding a model changes CLI settings.json -> SettingsChanged=true, then false on re-apply.
	addModel(&cfg, "beta")
	stAdd, err := ApplySync(cfg)
	if err != nil {
		t.Fatalf("add model ApplySync: %v", err)
	}
	if !stAdd.SettingsChanged || len(stAdd.SyncedKeys) != 2 {
		t.Fatalf("expected settingsChanged=true with 2 synced models, got %+v", stAdd)
	}
	if stAddAgain, err := ApplySync(cfg); err != nil || stAddAgain.SettingsChanged {
		t.Fatalf("expected settingsChanged=false after re-apply, got st=%+v err=%v", stAddAgain, err)
	}

	// 5. Renaming a model label changes CLI settings.json -> SettingsChanged=true.
	cfg.Providers[1].Models[0].Name = "Beta Renamed"
	if stRename, err := ApplySync(cfg); err != nil || !stRename.SettingsChanged {
		t.Fatalf("expected settingsChanged=true on model label rename, got st=%+v err=%v", stRename, err)
	}
	if stRenameAgain, err := ApplySync(cfg); err != nil || stRenameAgain.SettingsChanged {
		t.Fatalf("expected settingsChanged=false after rename re-apply, got st=%+v err=%v", stRenameAgain, err)
	}

	// 6. Disabling a model changes CLI settings.json -> SettingsChanged=true.
	cfg.Providers[1].Models[0].Enabled = false
	if stDisable, err := ApplySync(cfg); err != nil || !stDisable.SettingsChanged || len(stDisable.SyncedKeys) != 1 {
		t.Fatalf("expected settingsChanged=true with 1 model after disable, got st=%+v err=%v", stDisable, err)
	}
	if stDisableAgain, err := ApplySync(cfg); err != nil || stDisableAgain.SettingsChanged {
		t.Fatalf("expected settingsChanged=false after disable re-apply, got st=%+v err=%v", stDisableAgain, err)
	}

	// 7. IDE-only drift is detected -> SettingsChanged=true, then false.
	if err := os.WriteFile(cfg.Antigravity.IDESettingsPath, []byte(`{"editor.fontSize":14}`), 0o600); err != nil {
		t.Fatalf("reset IDE settings: %v", err)
	}
	if stIDE, err := ApplySync(cfg); err != nil || !stIDE.SettingsChanged {
		t.Fatalf("expected settingsChanged=true on IDE-only change, got st=%+v err=%v", stIDE, err)
	}
	if stIDEAgain, err := ApplySync(cfg); err != nil || stIDEAgain.SettingsChanged {
		t.Fatalf("expected settingsChanged=false after IDE re-apply, got st=%+v err=%v", stIDEAgain, err)
	}

	// 8. Desktop-hook-only drift is detected -> SettingsChanged=true, then false.
	if err := os.Remove(st.DesktopHook.EnvFile); err != nil {
		t.Fatalf("remove env hook: %v", err)
	}
	if stHook, err := ApplySync(cfg); err != nil || !stHook.SettingsChanged {
		t.Fatalf("expected settingsChanged=true on desktop-hook-only change, got st=%+v err=%v", stHook, err)
	}
	if stHookAgain, err := ApplySync(cfg); err != nil || stHookAgain.SettingsChanged {
		t.Fatalf("expected settingsChanged=false after desktop-hook re-apply, got st=%+v err=%v", stHookAgain, err)
	}

	// 9. RemoveSync reports true on first cleanup and false when already clean.
	stRem, err := RemoveSync(cfg)
	if err != nil {
		t.Fatalf("first RemoveSync: %v", err)
	}
	if !stRem.SettingsChanged {
		t.Fatalf("expected first RemoveSync settingsChanged=true, got %+v", stRem)
	}
	stRemAgain, err := RemoveSync(cfg)
	if err != nil {
		t.Fatalf("second RemoveSync: %v", err)
	}
	if stRemAgain.SettingsChanged {
		t.Fatalf("expected second RemoveSync settingsChanged=false, got %+v", stRemAgain)
	}
}

func TestApplySyncCleansUpWhenNoEnabledModels(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	t.Setenv("ZDOTDIR", "")

	if err := os.WriteFile(cfg.Antigravity.SettingsPath, []byte(`{"model":"Gemini 4 Neon (High)"}`), 0o600); err != nil {
		t.Fatalf("write CLI settings: %v", err)
	}
	if err := os.WriteFile(cfg.Antigravity.IDESettingsPath, []byte(`{"editor.fontSize":14}`), 0o600); err != nil {
		t.Fatalf("write IDE settings: %v", err)
	}

	addModel(&cfg, "alpha")
	stOn, err := ApplySync(cfg)
	if err != nil || !stOn.InSync {
		t.Fatalf("ApplySync with enabled model: st=%+v err=%v", stOn, err)
	}

	// Disabling all models/providers and re-syncing must strip Gemini proxy env overrides
	// so native Antigravity models are not routed into a disabled BYOM gateway.
	cfg.Providers[0].Models[0].Enabled = false
	stOff, err := ApplySync(cfg)
	if err != nil {
		t.Fatalf("ApplySync after disabling all models: %v", err)
	}
	if !stOff.SettingsChanged {
		t.Fatalf("expected SettingsChanged=true when cleaning up overrides after disabling all models")
	}
	rawIDE, err := os.ReadFile(cfg.Antigravity.IDESettingsPath)
	if err != nil {
		t.Fatalf("read IDE settings: %v", err)
	}
	var ideDoc map[string]any
	if err := json.Unmarshal(rawIDE, &ideDoc); err != nil {
		t.Fatalf("unmarshal IDE settings: %v", err)
	}
	if _, hasURL := ideDoc[ideCloudCodeURLKey]; hasURL {
		t.Fatalf("expected %s removed when no BYOM models are enabled", ideCloudCodeURLKey)
	}
	if _, hasEnv := ideDoc[ideLSEnvKey]; hasEnv {
		t.Fatalf("expected %s removed when no BYOM models are enabled, got %+v", ideLSEnvKey, ideDoc[ideLSEnvKey])
	}
	// Linux/macOS drop the shell hook. On Windows the launcher and the user
	// environment stay, so an Antigravity running now still asks the gateway
	// and re-enabled models show on refresh (desktopHookWanted).
	if want := runtime.GOOS == "windows"; stOff.DesktopHook.Installed != want {
		t.Fatalf("desktop hook installed=%v after disabling every model on %s, want %v", stOff.DesktopHook.Installed, runtime.GOOS, want)
	}
}

func TestEndpointBaseIPv6(t *testing.T) {
	cases := []struct {
		host string
		port int
		want string
	}{
		{"", 0, "http://127.0.0.1:24180"},
		{"127.0.0.1", 24180, "http://127.0.0.1:24180"},
		{"localhost", 8080, "http://localhost:8080"},
		{"::1", 24180, "http://[::1]:24180"},
		{"[::1]", 24181, "http://[::1]:24181"},
	}
	for _, tc := range cases {
		cfg := config.DefaultConfig()
		cfg.Server.Host = tc.host
		cfg.Server.Port = tc.port
		if got := EndpointBase(cfg); got != tc.want {
			t.Errorf("EndpointBase(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}

	cfg := config.DefaultConfig()
	cfg.Server.Host = "::1"
	cfg.Server.Port = 24180
	addModel(&cfg, "ipv6")
	models := BuildCustomModelsList(cfg)
	if len(models) != 1 || models[0].ModelName != "gemini-api://http://[::1]:24180/models/ipv6-model" {
		t.Fatalf("BuildCustomModelsList IPv6 = %+v", models)
	}
}

func TestParseAgyVersion(t *testing.T) {
	cases := []struct {
		in                  string
		major, minor, patch int
		ok                  bool
	}{
		{"1.5.30\n", 1, 5, 30, true},
		{"v1.5.29", 1, 5, 29, true},
		{"1.6.0-rc.1", 1, 6, 0, true},
		{"garbage", 0, 0, 0, false},
		{"", 0, 0, 0, false},
	}
	for _, tc := range cases {
		major, minor, patch, ok := parseAgyVersion(tc.in)
		if ok != tc.ok || major != tc.major || minor != tc.minor || patch != tc.patch {
			t.Errorf("parseAgyVersion(%q) = (%d,%d,%d,%v), want (%d,%d,%d,%v)",
				tc.in, major, minor, patch, ok, tc.major, tc.minor, tc.patch, tc.ok)
		}
	}
}

// TestApplySyncWritesLabelKeyedMapForNewCLI covers agy >= 1.5.30, which
// replaced the customModels array with a label-keyed object. Legacy array
// entries from the same gateway are dropped and foreign entries migrated.
func TestApplySyncWritesLabelKeyedMapForNewCLI(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	probeCustomModelsShape = func() (customModelsShape, bool) { return customModelsMap, true }
	settingsPath := cfg.Antigravity.SettingsPath
	endpoint := EndpointBase(cfg)
	initial := `{
  "model": "user-model",
  "customModelsConfig": {
    "customModels": [
      {"label": "foreign", "modelName": "gemini-api://http://127.0.0.1:9/models/foreign"},
      {"label": "stale", "modelName": "gemini-api://` + endpoint + `/models/stale"}
    ]
  }
}`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial settings: %v", err)
	}
	addModel(&cfg, "one")
	addModel(&cfg, "two")

	if err := applyCLISettings(cfg); err != nil {
		t.Fatalf("applyCLISettings: %v", err)
	}

	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if doc["model"] != "user-model" {
		t.Fatalf("user model setting was clobbered: %+v", doc)
	}
	cmc, _ := doc["customModelsConfig"].(map[string]any)
	models, ok := cmc["customModels"].(map[string]any)
	if !ok {
		t.Fatalf("expected customModels to be a label-keyed object, got %#v", cmc["customModels"])
	}
	if len(models) != 3 {
		t.Fatalf("expected 2 gateway models plus 1 foreign entry, got %#v", models)
	}
	if _, ok := models["stale"]; ok {
		t.Fatalf("legacy gateway entry was not removed: %#v", models)
	}
	if _, ok := models["foreign"]; !ok {
		t.Fatalf("foreign entry was not preserved: %#v", models)
	}
	for _, label := range []string{"one model", "two model"} {
		entry, ok := models[label].(map[string]any)
		if !ok || entry["label"] != label {
			t.Fatalf("missing gateway entry %q: %#v", label, models)
		}
	}

	st := GetSyncStatus(cfg)
	if len(st.SyncedKeys) != 2 || len(st.PendingKeys) != 0 {
		t.Fatalf("expected map-shaped entries to be detected as synced, got %+v", st)
	}

	if _, err := RemoveSync(cfg); err != nil {
		t.Fatalf("RemoveSync: %v", err)
	}
	raw, _ = os.ReadFile(settingsPath)
	var doc2 map[string]any
	_ = json.Unmarshal(raw, &doc2)
	cmc2, _ := doc2["customModelsConfig"].(map[string]any)
	models2, _ := cmc2["customModels"].(map[string]any)
	if len(models2) != 1 {
		t.Fatalf("expected only the foreign entry to remain, got %#v", models2)
	}
	if _, ok := models2["foreign"]; !ok {
		t.Fatalf("foreign entry was removed: %#v", models2)
	}
}

// TestApplySyncReplacesOwnedMapEntries verifies an existing map is updated in
// place without dropping foreign keys.
func TestApplySyncReplacesOwnedMapEntries(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	probeCustomModelsShape = func() (customModelsShape, bool) { return customModelsMap, true }
	settingsPath := cfg.Antigravity.SettingsPath
	endpoint := EndpointBase(cfg)
	initial := `{
  "customModelsConfig": {
    "customModels": {
      "foreign": {"label": "foreign", "modelName": "gemini-api://http://127.0.0.1:9/models/foreign"},
      "one model": {"label": "one model", "modelName": "gemini-api://` + endpoint + `/models/old"}
    }
  }
}`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial settings: %v", err)
	}
	addModel(&cfg, "one")

	if err := applyCLISettings(cfg); err != nil {
		t.Fatalf("applyCLISettings: %v", err)
	}
	raw, _ := os.ReadFile(settingsPath)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	cmc, _ := doc["customModelsConfig"].(map[string]any)
	models, _ := cmc["customModels"].(map[string]any)
	if len(models) != 2 {
		t.Fatalf("expected foreign + refreshed gateway entry, got %#v", models)
	}
	entry, _ := models["one model"].(map[string]any)
	if entry["modelName"] != "gemini-api://"+endpoint+"/models/one-model" {
		t.Fatalf("gateway entry was not refreshed: %#v", entry)
	}
}

// TestCustomModelsShapeFallsBackToExistingMap keeps a map-shaped file when
// the CLI cannot be probed.
func TestCustomModelsShapeFallsBackToExistingMap(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	probeCustomModelsShape = func() (customModelsShape, bool) { return customModelsArray, false }
	settingsPath := cfg.Antigravity.SettingsPath
	initial := `{"customModelsConfig": {"customModels": {"keep": {"label": "keep", "modelName": "gemini-api://http://127.0.0.1:9/models/keep"}}}}`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial settings: %v", err)
	}
	addModel(&cfg, "one")
	if err := applyCLISettings(cfg); err != nil {
		t.Fatalf("applyCLISettings: %v", err)
	}
	raw, _ := os.ReadFile(settingsPath)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	cmc, _ := doc["customModelsConfig"].(map[string]any)
	if _, ok := cmc["customModels"].(map[string]any); !ok {
		t.Fatalf("existing map shape was not preserved: %#v", cmc["customModels"])
	}
}
