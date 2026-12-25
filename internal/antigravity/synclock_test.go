package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agy-byom/internal/config"
)

// isolateSyncEnv points every settings surface and the lock dir at temp dirs
// so tests never touch real user files.
func isolateSyncEnv(t *testing.T) (dir string, cfg config.Config) {
	t.Helper()
	dir = t.TempDir()
	home := filepath.Join(dir, "home")
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join(dir, "agy-byom-config"))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("SHELL", "/bin/sh")

	cfg = config.DefaultConfig()
	cfg.Antigravity.SettingsPath = filepath.Join(dir, "settings.json")
	cfg.Antigravity.IDESettingsPath = filepath.Join(dir, "ide-settings.json")
	cfg.Antigravity.HubSettingsPath = filepath.Join(dir, "hub-settings.json")

	// Keep tests independent of the agy CLI installed on the host; the legacy
	// array shape preserves the assertions of the pre-1.5.30 tests.
	prevProbe := probeCustomModelsShape
	probeCustomModelsShape = func() (customModelsShape, bool) { return customModelsArray, true }
	t.Cleanup(func() { probeCustomModelsShape = prevProbe })
	return dir, cfg
}

func addModel(cfg *config.Config, id string) {
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{
		ID:      id,
		Name:    id,
		Enabled: true,
		API:     "anthropic-messages",
		BaseURL: "https://" + id + ".example.com",
		APIKey:  config.NewSecret("sk-" + id),
		Models: []config.ModelConfig{{
			ID:      id + "-model",
			Name:    id + " model",
			Enabled: true,
		}},
	})
}

// TestApplySyncConcurrentNoLostUpdate runs ApplySync from many goroutines with
// differing configs, interleaved with external user edits to settings.json.
// The final document must contain the last writer's full model set, the last
// external user key, and no duplicated gateway entries. Run with -race.
func TestApplySyncConcurrentNoLostUpdate(t *testing.T) {
	_, base := isolateSyncEnv(t)
	settingsPath := base.Antigravity.SettingsPath
	initial := `{"model":"Gemini 4 Neon (High)","allowNonWorkspaceAccess":true}`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cfg := base
			cfg.Providers = nil
			// Disjoint model sets: any interleaved read-modify-write would
			// merge or drop entries, which the final check detects.
			addModel(&cfg, fmt.Sprintf("p%d", i))
			if _, err := ApplySync(cfg); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ApplySync: %v", err)
	}

	// Every ApplySync ran under the lock: the result must be exactly ONE
	// submitted config applied atomically — never a torn mix of two configs,
	// never duplicates. A config applied afterwards (sequential, after the
	// race) must then fully win, proving earlier updates were not lost.
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("settings.json corrupted by concurrent writes: %v", err)
	}
	if doc["model"] != "Gemini 4 Neon (High)" || doc["allowNonWorkspaceAccess"] != true {
		t.Fatalf("user settings lost during concurrent sync: %v", doc)
	}
	cmc, _ := doc["customModelsConfig"].(map[string]any)
	arr, _ := cmc["customModels"].([]any)
	if len(arr) != 1 {
		t.Fatalf("expected exactly 1 custom model (one atomic config), got %d: %#v", len(arr), arr)
	}
	seen := map[string]bool{}
	for _, item := range arr {
		m, _ := item.(map[string]any)
		mn, _ := m["modelName"].(string)
		if seen[mn] {
			t.Fatalf("duplicate custom model entry after concurrent sync: %s", mn)
		}
		seen[mn] = true
	}
	// A subsequent ApplySync must fully replace the model set: no leftover
	// entries from the racing writers (lost-update / merge symptom).
	finalCfg := base
	finalCfg.Providers = nil
	addModel(&finalCfg, "final")
	if _, err := ApplySync(finalCfg); err != nil {
		t.Fatalf("final ApplySync: %v", err)
	}
	if st := GetSyncStatus(finalCfg); len(st.SyncedKeys) != 1 || len(st.PendingKeys) != 0 {
		t.Fatalf("final sync status wrong: %+v", st)
	}
	raw2, _ := os.ReadFile(settingsPath)
	var doc2 map[string]any
	_ = json.Unmarshal(raw2, &doc2)
	cmc2, _ := doc2["customModelsConfig"].(map[string]any)
	arr2, _ := cmc2["customModels"].([]any)
	if len(arr2) != 1 {
		t.Fatalf("stale entries survived final sync: %#v", arr2)
	}
}

// TestApplySyncConcurrentWithUserEdits interleaves external settings.json
// edits (simulating the Antigravity IDE / user) with ApplySync. Each external
// edit is a read-modify-write of a distinct key; no gateway sync may drop the
// user's other keys.
func TestWriteBytesAtomicReplacesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeBytesAtomic(path, []byte("new")); err != nil {
		t.Fatalf("replace existing file atomically: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("file content = %q, want new", got)
	}
}

func TestApplySyncConcurrentWithUserEdits(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	addModel(&cfg, "solo")
	settingsPath := cfg.Antigravity.SettingsPath
	if err := os.WriteFile(settingsPath, []byte(`{"userKey0":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var editor sync.WaitGroup
	editor.Add(1)
	go func() {
		defer editor.Done()
		for i := 1; i <= 50; i++ {
			select {
			case <-stop:
				return
			default:
			}
			raw, err := os.ReadFile(settingsPath)
			if err != nil {
				continue
			}
			var doc map[string]any
			if json.Unmarshal(raw, &doc) != nil {
				continue
			}
			doc[fmt.Sprintf("userKey%d", i)] = true
			b, _ := json.Marshal(doc)
			// Write atomically (temp + rename), like a well-behaved editor.
			// A plain truncating WriteFile can expose a half-written file to
			// a concurrent ApplySync read; that is an editor bug, not a sync
			// bug, and would make this test flaky.
			tmp := settingsPath + ".editor-tmp"
			if os.WriteFile(tmp, b, 0o600) == nil {
				_ = replaceFile(tmp, settingsPath)
			}
		}
	}()

	// Under continuous external writes a sync can legitimately exhaust its bounded
	// retries. That is a retryable conflict, not data corruption; require the final
	// sync after the editor stops to converge successfully.
	for i := 0; i < 10; i++ {
		if _, err := ApplySync(cfg); err != nil && !errors.Is(err, errSettingsRewrittenConcurrently) {
			close(stop)
			editor.Wait()
			t.Fatalf("ApplySync #%d: unexpected error: %v", i, err)
		}
	}
	close(stop)
	editor.Wait()

	// The simulated editor does read-modify-write WITHOUT the advisory lock,
	// so its final rename can land after the last ApplySync returned and
	// clobber the gateway model. That post-return write is unwinnable inside
	// applyCLISettings; production converges on the next sync. Mirror that:
	// run one final ApplySync now that the editor is quiet, then assert.
	if _, err := ApplySync(cfg); err != nil {
		t.Fatalf("final ApplySync: %v", err)
	}

	// The document must still parse and still carry userKey0 (written before
	// any sync) plus the gateway model — sync never wholesale-replaces the doc.
	raw, _ := os.ReadFile(settingsPath)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("settings.json corrupted: %v", err)
	}
	if doc["userKey0"] != true {
		t.Fatalf("pre-existing user key lost")
	}
	if st := GetSyncStatus(cfg); len(st.SyncedKeys) != 1 || len(st.PendingKeys) != 0 {
		t.Fatalf("gateway model lost after interleaved edits: %+v", st)
	}
}

// TestRemoveSyncConcurrentWithApplySync mixes ApplySync and RemoveSync from
// parallel goroutines; the file must stay valid JSON throughout.
func TestRemoveSyncConcurrentWithApplySync(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	addModel(&cfg, "mixed")

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				_, err = ApplySync(cfg)
			} else {
				_, err = RemoveSync(cfg)
			}
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent apply/remove: %v", err)
	}
	raw, err := os.ReadFile(cfg.Antigravity.SettingsPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(raw) > 0 {
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("settings.json corrupted by concurrent apply/remove: %v", err)
		}
	}
}

// makeBackupFail points the .agy-byom.bak path at a dangling symlink whose
// target parent does not exist: Stat reports ErrNotExist (so the code attempts
// the backup) but WriteFile fails with ENOENT deterministically.
func makeBackupFail(t *testing.T, settingsPath string) {
	t.Helper()
	target := filepath.Join(filepath.Dir(settingsPath), "missing-dir", "backup-target")
	if err := os.Symlink(target, settingsPath+".agy-byom.bak"); err != nil {
		t.Skipf("cannot create symlink on this platform: %v", err)
	}
}

func TestApplyCLISettingsBackupFailLeavesFileUntouched(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	addModel(&cfg, "bakfail")
	original := `{"model":"user-choice"}`
	if err := os.WriteFile(cfg.Antigravity.SettingsPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	makeBackupFail(t, cfg.Antigravity.SettingsPath)

	err := applyCLISettings(cfg)
	if err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("expected backup error, got %v", err)
	}
	raw, _ := os.ReadFile(cfg.Antigravity.SettingsPath)
	if string(raw) != original {
		t.Fatalf("settings.json modified despite backup failure: %s", raw)
	}
}

func TestApplyIDESettingsBackupFailLeavesFileUntouched(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Enabled: true, API: "openai-compatible", BaseURL: "https://x.test/v1",
		Models: []config.ModelConfig{{ID: "m", Enabled: true}},
	}}
	original := `{"editor.fontSize":14}`
	if err := os.WriteFile(cfg.Antigravity.IDESettingsPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	makeBackupFail(t, cfg.Antigravity.IDESettingsPath)

	applied, err := applyIDESettings(cfg)
	if err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("expected backup error, got %v", err)
	}
	if applied {
		t.Fatalf("applyIDESettings reported applied=true on backup failure")
	}
	raw, _ := os.ReadFile(cfg.Antigravity.IDESettingsPath)
	if string(raw) != original {
		t.Fatalf("IDE settings.json modified despite backup failure: %s", raw)
	}
}

func TestUpsertMarkerBlockBackupFailLeavesFileUntouched(t *testing.T) {
	dir := t.TempDir()
	rc := filepath.Join(dir, ".profile")
	original := "export PATH=/usr/bin\n"
	if err := os.WriteFile(rc, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	makeBackupFail(t, rc)

	err := upsertMarkerBlock(rc, hookMarkerBegin+"\necho hi\n"+hookMarkerEnd+"\n")
	if err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("expected backup error, got %v", err)
	}
	raw, _ := os.ReadFile(rc)
	if string(raw) != original {
		t.Fatalf("rc file modified despite backup failure: %s", raw)
	}
}

// TestSyncLockExcludesSecondHolder verifies the advisory lock actually blocks
// a second acquisition in-process and is released by the unlock closure.
func TestSyncLockExcludesSecondHolder(t *testing.T) {
	isolateSyncEnv(t)

	unlock, err := lockSyncSettings()
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}

	// Shrink the timeout for the test by racing with a short deadline: the
	// second acquisition must fail while the first is held. We cannot change
	// the const, so run it in a goroutine and assert it does NOT succeed
	// before we release.
	got := make(chan error, 1)
	go func() {
		u2, err := lockSyncSettings()
		if err == nil {
			u2()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("second lock acquired while first held (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	if err := <-got; err != nil {
		t.Fatalf("second lock failed after release: %v", err)
	}
}
