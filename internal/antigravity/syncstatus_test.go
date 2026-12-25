package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

// TestCustomModelsFileStatusFlagsMalformedFile makes sure a settings file
// that exists but cannot be parsed is reported as NOT synced. Reporting it
// as "nothing pending" is what made `agy-byom verify` claim success while
// the settings were broken.
func TestCustomModelsFileStatusFlagsMalformedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"customModelsConfig": {`), 0o600); err != nil {
		t.Fatal(err)
	}

	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
	st := customModelsFileStatus(path, desired)

	if !st.SettingsExists {
		t.Fatal("the file exists, so SettingsExists must be true")
	}
	if st.InSync {
		t.Fatal("a malformed settings file must never be reported as in sync")
	}
	if len(st.PendingKeys) != 1 || st.PendingKeys[0] != "M1" {
		t.Fatalf("pending keys = %v, want the model to be pending", st.PendingKeys)
	}
	if st.Note == "" {
		t.Fatal("a malformed file needs a note explaining why it is pending")
	}
}

// TestCustomModelsFileStatusFlagsNullDocument covers a settings file that
// contains the literal `null`: it parses, but it holds no models.
func TestCustomModelsFileStatusFlagsNullDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`null`), 0o600); err != nil {
		t.Fatal(err)
	}

	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
	st := customModelsFileStatus(path, desired)
	if st.InSync {
		t.Fatal("a null settings document must not be reported as in sync")
	}
	if len(st.PendingKeys) != 1 {
		t.Fatalf("pending keys = %v, want the model to be pending", st.PendingKeys)
	}
}

// TestCustomModelsFileStatusFlagsUnreadableFile makes sure a file that
// cannot be read is pending with a note.
func TestCustomModelsFileStatusFlagsUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}

	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
	st := customModelsFileStatus(path, desired)
	if st.InSync {
		t.Fatal("an unreadable settings file must not be reported as in sync")
	}
	if len(st.PendingKeys) != 1 {
		t.Fatalf("pending keys = %v, want the model to be pending", st.PendingKeys)
	}
	if st.Note == "" {
		t.Fatal("an unreadable file needs a note")
	}
}

// TestCustomModelsFileStatusMissingFileIsPending documents the case that was
// already correct: a missing file means the models are pending.
func TestCustomModelsFileStatusMissingFileIsPending(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
	st := customModelsFileStatus(path, desired)
	if st.InSync {
		t.Fatal("a missing settings file must not be reported as in sync")
	}
	if len(st.PendingKeys) != 1 {
		t.Fatalf("pending keys = %v, want the model to be pending", st.PendingKeys)
	}
}

// TestCustomModelsFileStatusBlocksRepairForBrokenFiles makes sure a file
// that cannot be parsed is marked as "repair blocked": `agy-byom fix` must
// not rewrite it, because the bytes may be the only copy of what the user
// put there.
func TestCustomModelsFileStatusBlocksRepairForBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}

	cases := []struct {
		name string
		body string
	}{
		{name: "malformed json", body: `{"customModelsConfig": {`},
		{name: "customModelsConfig is not an object", body: `{"customModelsConfig": "nope"}`},
		{name: "customModels is not a list", body: `{"customModelsConfig": {"customModels": "nope"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			st := customModelsFileStatus(path, desired)
			if !st.RepairBlocked {
				t.Fatal("a broken settings file must block the automatic repair")
			}
			if len(st.PendingKeys) != 1 {
				t.Fatalf("pending keys = %v, want the model to be pending", st.PendingKeys)
			}
			if st.Note == "" {
				t.Fatal("a blocked repair needs a note")
			}
		})
	}
}

// TestCustomModelsFileStatusMissingFileIsRepairable documents the other
// side of the rule: a missing file is a normal pending state that the sync
// creates.
func TestCustomModelsFileStatusMissingFileIsRepairable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
	st := customModelsFileStatus(path, desired)
	if st.RepairBlocked {
		t.Fatal("a missing settings file must not block the repair")
	}
}

// TestGetSyncStatusMarksHookRequired makes sure the status says when the
// shell hook is needed, so verify does not report a missing hook as fine.
func TestGetSyncStatusMarksHookRequired(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook is not used on Windows; Windows uses user environment variables")
	}
	_, cfg := isolateSyncEnv(t)
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Name: "p", Enabled: true,
		API: "anthropic-messages", BaseURL: "https://p.example.com", APIKey: config.NewSecret("sk-p"),
		Models: []config.ModelConfig{{ID: "m1", Name: "M1", Enabled: true}},
	}}
	if st := GetSyncStatus(cfg); !st.HookRequired {
		t.Fatal("an enabled BYOM model needs the shell hook")
	}

	empty := config.Config{}
	if st := GetSyncStatus(empty); st.HookRequired {
		t.Fatal("an idle configuration needs no shell hook")
	}
}

// TestGetSyncStatusReportsBlockedRepair makes sure the blocked state reaches
// the status the CLI and the Studio read.
func TestGetSyncStatusReportsBlockedRepair(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	if err := os.WriteFile(cfg.Antigravity.SettingsPath, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := GetSyncStatus(cfg)
	if !st.RepairBlocked {
		t.Fatal("a malformed CLI settings file must block the automatic repair")
	}
}

// TestGetSyncStatusReportsMalformedCLIFile is the end-to-end version: the
// status the CLI and the Studio see must show the file as pending.
func TestGetSyncStatusReportsMalformedCLIFile(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	if err := os.WriteFile(cfg.Antigravity.SettingsPath, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Name: "p", Enabled: true,
		API: "anthropic-messages", BaseURL: "https://p.example.com", APIKey: config.NewSecret("sk-p"),
		Models: []config.ModelConfig{{ID: "m1", Name: "M1", Enabled: true}},
	}}

	st := GetSyncStatus(cfg)
	if len(st.PendingKeys) != 1 {
		t.Fatalf("pending keys = %v, want one pending model", st.PendingKeys)
	}
	if st.InSync {
		t.Fatal("a malformed settings file must not be reported as in sync")
	}
	if st.Note == "" {
		t.Fatal("the status needs a note about the malformed file")
	}
	// The payload must stay valid JSON for the Studio plugin.
	if _, err := json.Marshal(st); err != nil {
		t.Fatalf("the sync status must stay serializable: %v", err)
	}
}

// TestGetSyncStatusDemandsOnlyTheApplicableSurfaces makes sure the status
// asks only for the surfaces that apply to the configuration.
func TestGetSyncStatusDemandsOnlyTheApplicableSurfaces(t *testing.T) {
	_, cfg := isolateSyncEnv(t)

	// Nothing is configured: nothing is demanded and the installation stays
	// idle, so the updater and the server API keep their behaviour.
	idle := GetSyncStatus(cfg)
	if idle.InSync || idle.Active() {
		t.Fatalf("an idle installation must stay inactive: %+v", idle)
	}
	if idle.HookRequired {
		t.Fatal("an idle configuration needs no shell hook")
	}
	if len(idle.PendingKeys) != 0 || len(idle.Hub.PendingKeys) != 0 {
		t.Fatalf("an idle configuration demands no model key: %+v", idle)
	}

	// A BYOM model: the CLI and hub settings files are demanded.
	withModel := cfg
	withModel.Providers = []config.ProviderConfig{{
		ID: "p", Name: "p", Enabled: true,
		API: "anthropic-messages", BaseURL: "https://p.example.com", APIKey: config.NewSecret("sk-p"),
		Models: []config.ModelConfig{{ID: "m1", Name: "M1", Enabled: true}},
	}}
	st := GetSyncStatus(withModel)
	if runtime.GOOS != "windows" && !st.HookRequired {
		t.Fatal("an enabled BYOM model needs the shell hook")
	}
	if runtime.GOOS == "windows" && st.HookRequired {
		t.Fatal("Windows does not use a shell hook")
	}
	if len(st.PendingKeys) != 1 || len(st.Hub.PendingKeys) != 1 {
		t.Fatalf("the CLI and hub settings files must be demanded: %+v", st)
	}
	if st.InSync {
		t.Fatal("the settings files do not carry the model yet")
	}
}

// TestGetSyncStatusNeedsTheHookForTheOrchestratorOnlyCase makes sure an
// orchestrator override demands the shell hook even though no BYOM model is
// enabled.
func TestGetSyncStatusNeedsTheHookForTheOrchestratorOnlyCase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook is not used on Windows; Windows uses user environment variables")
	}
	_, cfg := isolateSyncEnv(t)

	cfg.Antigravity.UnlockOrchestrator = true
	st := GetSyncStatus(cfg)
	if !st.HookRequired {
		t.Fatal("an orchestrator override needs the shell hook")
	}
	if len(st.PendingKeys) != 0 || len(st.Hub.PendingKeys) != 0 {
		t.Fatalf("no model is enabled, so no model key is demanded: %+v", st)
	}
	if st.InSync {
		t.Fatal("the shell hook is missing, so the status is not in sync")
	}

	extra := cfg
	extra.Antigravity.UnlockOrchestrator = false
	extra.Antigravity.ExtraOrchestrators = []string{"gemini-4-hydrogen"}
	if st := GetSyncStatus(extra); !st.HookRequired {
		t.Fatal("extra orchestrators need the shell hook too")
	}
}

// TestCustomModelsFileStatusNoteDoesNotLeakTheFile makes sure a broken
// settings file never puts its content (which may hold a token) into the
// note: the note carries a short cause, nothing else.
func TestCustomModelsFileStatusNoteDoesNotLeakTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	const secret = "sk-super-secret-value"
	if err := os.WriteFile(path, []byte(`{"apiKey": "`+secret+`",`), 0o600); err != nil {
		t.Fatal(err)
	}

	desired := []CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
	st := customModelsFileStatus(path, desired)
	if !st.RepairBlocked {
		t.Fatal("a broken settings file must block the automatic repair")
	}
	if st.Note == "" {
		t.Fatal("a broken settings file needs a note")
	}
	if strings.Contains(st.Note, secret) {
		t.Fatalf("the note must not contain the file content: %q", st.Note)
	}
}

func TestIdleSyncStatusWithExistingIDESettingsIsNotActive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join(home, "agy-byom-config"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	ideSettings := filepath.Join(home, ".config", "Antigravity IDE", "User", "settings.json")
	if err := os.MkdirAll(filepath.Dir(ideSettings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ideSettings, []byte(`{"editor.fontSize": 14}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	cfg.Server.Port = 24180
	cfg.Antigravity.SettingsPath = filepath.Join(home, "cli-settings.json")
	cfg.Antigravity.HubSettingsPath = filepath.Join(home, "hub-settings.json")
	cfg.Antigravity.IDESettingsPath = ideSettings

	st := GetSyncStatus(cfg)
	if st.IDE.InSync {
		t.Fatalf("idle IDE settings must not be reported inSync: %+v", st.IDE)
	}
	if st.Active() {
		t.Fatalf("idle SyncStatus with existing IDE settings.json must not be Active: %+v", st)
	}
}

func TestApplyCustomModelsRefusesUnexpectedShape(t *testing.T) {
	dir := t.TempDir()
	var cfg config.Config
	cfg.Server.Port = 24180
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Enabled: true, API: "openai-compatible", BaseURL: "https://x.test/v1",
		Models: []config.ModelConfig{{ID: "m1", Enabled: true}},
	}}
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "customModelsConfig-string", body: `{"customModelsConfig": "keep-me"}`},
		{name: "customModels-string", body: `{"customModelsConfig": {"customModels": "keep-me"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := applyCustomModelsWithChange(cfg, path); err == nil {
				t.Fatal("expected error for unexpected customModelsConfig shape")
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != tc.body {
				t.Fatalf("file was modified: got %s, want %s", after, tc.body)
			}
			if _, err := os.Stat(path + ".agy-byom.bak"); !os.IsNotExist(err) {
				t.Fatalf("backup should not be written for a blocked file: %v", err)
			}
		})
	}
}
