package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
)

// TestIdeSyncPendingRules makes sure only the IDE state agy-byom can repair
// is counted as pending: a missing file, a deliberate user override, an
// unreadable or malformed file and a broken ownership sidecar are the user's
// decision, not a repair.
func TestIdeSyncPendingRules(t *testing.T) {
	cfg := config.Config{Providers: []config.ProviderConfig{{
		ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "m1", Enabled: true}},
	}}}
	cases := []struct {
		name string
		ide  antigravity.IDESyncStatus
		want bool
	}{
		{
			name: "not installed",
			ide:  antigravity.IDESyncStatus{Installed: false},
			want: false,
		},
		{
			name: "in sync",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsExists: true,
				SettingsState: antigravity.IDESettingsStateInSync, InSync: true,
			},
			want: false,
		},
		{
			name: "not in sync",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsExists: true,
				SettingsState: antigravity.IDESettingsStateNotInSync,
			},
			want: true,
		},
		{
			name: "missing file",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsState: antigravity.IDESettingsStateMissing,
			},
			want: false,
		},
		{
			name: "a deliberate user override",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsExists: true, UserOverride: true,
				SettingsState: antigravity.IDESettingsStateUserOverride,
			},
			want: false,
		},
		{
			name: "unreadable file",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsExists: true, RepairBlocked: true,
				SettingsState: antigravity.IDESettingsStateUnreadable,
			},
			want: false,
		},
		{
			name: "malformed file",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsExists: true, RepairBlocked: true,
				SettingsState: antigravity.IDESettingsStateMalformed,
			},
			want: false,
		},
		{
			name: "a corrupt ownership sidecar",
			ide: antigravity.IDESyncStatus{
				Installed: true, SettingsExists: true, RepairBlocked: true, StateCorrupt: true,
				SettingsState: antigravity.IDESettingsStateStateCorrupt,
			},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ideSyncPending(cfg, tc.ide); got != tc.want {
				t.Fatalf("ideSyncPending = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIdeSyncPendingNeedsSomethingToConfigure makes sure the IDE is not
// counted when nothing is configured at all: the sync removes its settings
// in that case.
func TestIdeSyncPendingNeedsSomethingToConfigure(t *testing.T) {
	empty := config.Config{}
	ide := antigravity.IDESyncStatus{
		Installed: true, SettingsExists: true,
		SettingsState: antigravity.IDESettingsStateNotInSync,
	}
	if ideSyncPending(empty, ide) {
		t.Fatal("an IDE that has nothing to sync must not be counted as pending")
	}
}

// TestHookPendingRules makes sure the shell hook is counted only when it is
// really missing: an unknown hook state is never pending.
func TestHookPendingRules(t *testing.T) {
	cases := []struct {
		name string
		st   antigravity.SyncStatus
		want bool
	}{
		{
			name: "not needed",
			st:   antigravity.SyncStatus{},
			want: false,
		},
		{
			name: "needed and installed",
			st: antigravity.SyncStatus{
				HookRequired: true,
				DesktopHook:  antigravity.DesktopHookStatus{Installed: true},
			},
			want: false,
		},
		{
			name: "needed and missing",
			st: antigravity.SyncStatus{
				HookRequired: true,
				DesktopHook:  antigravity.DesktopHookStatus{},
			},
			want: true,
		},
		{
			name: "needed but unknown",
			st: antigravity.SyncStatus{
				HookRequired: true,
				DesktopHook:  antigravity.DesktopHookStatus{EnvError: "cannot resolve the home directory"},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hookPending(tc.st); got != tc.want {
				t.Fatalf("hookPending = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestFixLeavesABlockedSettingsFileUntouched makes sure a settings file that
// exists but cannot be parsed is reported as "manual" and keeps its bytes:
// the repair must not rewrite it.
func TestFixLeavesABlockedSettingsFileUntouched(t *testing.T) {
	home := cliEnv(t)
	cfgPath := writeVault(t, home, closedGatewayPort(t), func(c *config.Config) {
		c.Providers = []config.ProviderConfig{localProvider("p", "m1")}
	})
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()

	settings := filepath.Join(home, "antigravity-settings.json")
	broken := []byte(`{"customModelsConfig": {`)
	if err := os.WriteFile(settings, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	applied := 0
	e := fixEnv{
		VaultPath:      cfgPath,
		Config:         func() config.Config { return cfg },
		SaveConfig:     func(config.Config) error { return nil },
		GatewayUp:      func() bool { return true },
		RestartGateway: func() error { return nil },
		PendingSync:    pendingAntigravityItems,
		ApplySync:      func(config.Config) error { applied++; return nil },
		RepairBlocked:  antigravityRepairBlocked,
		PluginOutdated: func() (bool, string) { return false, "" },
		RefreshPlugin:  func() error { return nil },
		GOOS:           runtime.GOOS,
	}
	rs := runFixes(e)
	if statusOf(rs, "antigravity-sync") != fixManual {
		t.Fatalf("a blocked settings file must be reported as manual: %+v", rs)
	}
	if applied != 0 {
		t.Fatalf("the sync must not run while a settings file is blocked (it ran %d time(s))", applied)
	}
	after, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, broken) {
		t.Fatalf("the blocked settings file must keep its bytes: got %q want %q", after, broken)
	}
	detail := detailOf(rs, "antigravity-sync")
	if !strings.Contains(detail, "JSON") {
		t.Fatalf("the detail must name the short cause: %q", detail)
	}
	if !strings.Contains(detail, "will not rewrite") {
		t.Fatalf("the detail must say that the file is left alone: %q", detail)
	}
}

// TestFixJSONMissingVaultIsOneObject makes sure a missing vault is one JSON
// error object under --json.
func TestFixJSONMissingVaultIsOneObject(t *testing.T) {
	home := cliEnv(t)
	missing := filepath.Join(home, "missing-vault.json")
	stdout, stderr, err := runCLI(t, func() error {
		return cmdFix([]string{"--json", "--config", missing})
	})
	if err != errSilent {
		t.Fatalf("a missing vault must fail silently after reporting itself, got %v", err)
	}
	ok, message := jsonErrorObject(t, stdout)
	if ok || message == "" {
		t.Fatalf("the JSON error object must carry the failure: ok=%v message=%q", ok, message)
	}
	if !strings.Contains(message, "install") {
		t.Fatalf("the error must say what to do: %q", message)
	}
	if stderr != "" {
		t.Fatalf("no human error line next to the JSON object:\n%s", stderr)
	}
}

func TestWindowsUserEnvPending(t *testing.T) {
	cases := []struct {
		name      string
		goos      string
		noUserEnv string
		userEnv   bool
		want      bool
	}{
		{"windows missing user env", "windows", "", false, true},
		{"windows active user env", "windows", "", true, false},
		{"windows opted out", "windows", "1", false, false},
		{"linux ignored", "linux", "", false, false},
		{"darwin ignored", "darwin", "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := antigravity.SyncStatus{DesktopHook: antigravity.DesktopHookStatus{UserEnv: tc.userEnv}}
			if got := windowsUserEnvPending(tc.goos, tc.noUserEnv, st); got != tc.want {
				t.Fatalf("windowsUserEnvPending = %v, want %v", got, tc.want)
			}
		})
	}
}
