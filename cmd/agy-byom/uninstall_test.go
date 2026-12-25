package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agy-byom/internal/antigravity"
)

// The side effects cmdUninstall performs are injected so the CLI can be
// tested without touching the real service manager, the user's vault or
// their Antigravity settings.
func TestCmdUninstallReportsServiceFailure(t *testing.T) {
	cliEnv(t)
	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) {
		return "", errors.New("the systemd --user unit is still active")
	}
	called := false
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { called = true; return antigravity.SyncStatus{}, nil }
	purged := false
	deps.PurgeVault = func(string) error { purged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a failed service removal must not be reported as success")
	}
	if !strings.Contains(err.Error(), "still active") {
		t.Fatalf("error should explain the failure: %v", err)
	}
	if called {
		t.Fatal("the Antigravity settings must not be cleaned when the service is still running")
	}
	if purged || pluginPurged {
		t.Fatal("nothing may be purged when the service removal failed")
	}
	if strings.Contains(stdout, "✓") {
		t.Fatalf("no success mark may be printed: %q", stdout)
	}
}

func TestCmdUninstallReportsSyncFailure(t *testing.T) {
	cliEnv(t)
	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) {
		return antigravity.SyncStatus{}, errors.New("could not remove the IDE settings")
	}

	stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{}, deps) })
	if err == nil {
		t.Fatal("a failed settings cleanup must not be reported as success")
	}
	if !strings.Contains(err.Error(), "IDE settings") {
		t.Fatalf("error should explain the failure: %v", err)
	}
	if strings.Contains(stdout, "✓ Cleaned") {
		t.Fatalf("no success mark may be printed: %q", stdout)
	}
}

func TestCmdUninstallKeepSettingsSkipsCleanup(t *testing.T) {
	cliEnv(t)
	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	called := false
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { called = true; return antigravity.SyncStatus{}, nil }

	if _, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--keep-settings"}, deps) }); err != nil {
		t.Fatalf("uninstall --keep-settings: %v", err)
	}
	if called {
		t.Fatal("--keep-settings must not clean the Antigravity settings")
	}
}

func TestCmdUninstallPurgeRemovesVaultAndPlugin(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(vault, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return vault, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }

	if _, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) }); err != nil {
		t.Fatalf("uninstall --purge: %v", err)
	}
	if _, err := os.Stat(vault); !os.IsNotExist(err) {
		t.Fatalf("the vault should be gone, stat err = %v", err)
	}
	if _, err := os.Stat(plugin); !os.IsNotExist(err) {
		t.Fatalf("the plugin should be gone, stat err = %v", err)
	}
}

// TestCmdUninstallPurgeKeepsVaultWhenPluginRemovalFails protects the user's
// API keys: if the plugin cannot be removed, the vault must survive so the
// configuration can still be exported.
func TestCmdUninstallPurgeKeepsVaultWhenPluginRemovalFails(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(vault, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return vault, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	deps.PurgePlugin = func(string) error { return errors.New("permission denied") }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a failed plugin removal must fail the uninstall")
	}
	if _, statErr := os.Stat(vault); statErr != nil {
		t.Fatalf("the vault must survive when the plugin removal failed: %v", statErr)
	}
}

// TestCmdUninstallPurgeRefusesUnsafePath makes sure a mistyped --purge
// cannot delete an arbitrary directory, and that nothing is deleted at all
// when one of the targets is unsafe.
func TestCmdUninstallPurgeRefusesUnsafePath(t *testing.T) {
	home := purgeHome(t)
	unsafe := filepath.Join(home, "documents")
	plugin := filepath.Join(home, "plugins", "agy-byom")
	for _, dir := range []string{unsafe, plugin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return unsafe, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("an unsafe purge target must fail the uninstall")
	}
	if _, statErr := os.Stat(unsafe); statErr != nil {
		t.Fatalf("the directory must not be deleted: %v", statErr)
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when one of the targets is unsafe")
	}
	if _, statErr := os.Stat(plugin); statErr != nil {
		t.Fatalf("the plugin must survive an unsafe purge: %v", statErr)
	}
}

func TestCmdUninstallPurgeReportsVaultRemovalFailure(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	if err := os.MkdirAll(vault, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return vault, nil }
	deps.PluginDir = func() (string, error) { return filepath.Join(home, "plugins", "agy-byom"), nil }
	deps.PurgeVault = func(string) error { return errors.New("permission denied") }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a failed vault removal must fail the uninstall")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("error should explain the failure: %v", err)
	}
}

// TestCmdUninstallPurgeRefusesSymlinkTarget makes sure a symbolic link is
// never followed: the link itself and its target must both survive.
func TestCmdUninstallPurgeRefusesSymlinkTarget(t *testing.T) {
	home := purgeHome(t)
	real := filepath.Join(home, "real-vault")
	link := filepath.Join(home, "agy-byom")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}
	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return link, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a symbolic link target must be refused")
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when one of the targets is unsafe")
	}
	if _, statErr := os.Lstat(real); statErr != nil {
		t.Fatalf("the link target must survive: %v", statErr)
	}
	if _, statErr := os.Lstat(link); statErr != nil {
		t.Fatalf("the link must survive: %v", statErr)
	}
}

// TestCmdUninstallPurgeRefusesSymlinkedParent makes sure a directory whose
// parent is a symbolic link is not silently deleted somewhere else.
func TestCmdUninstallPurgeRefusesSymlinkedParent(t *testing.T) {
	home := purgeHome(t)
	elsewhere := filepath.Join(home, "elsewhere")
	alias := filepath.Join(home, "alias")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(elsewhere, "agy-byom"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, alias); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}
	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return filepath.Join(alias, "agy-byom"), nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a target behind a symbolic link parent must be refused")
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when one of the targets is unsafe")
	}
	if _, statErr := os.Stat(filepath.Join(elsewhere, "agy-byom")); statErr != nil {
		t.Fatalf("the directory must survive: %v", statErr)
	}
}

// TestCmdUninstallPurgeRefusesOverlappingTargets covers the case where both
// purge targets point at the same directory, or where one contains the other.
func TestCmdUninstallPurgeRefusesOverlappingTargets(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	nested := filepath.Join(vault, "nested", "agy-byom")
	for _, dir := range []string{vault, nested} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name   string
		plugin string
		vault  string
	}{
		{name: "same directory", plugin: vault, vault: vault},
		{name: "plugin inside vault", plugin: nested, vault: vault},
		{name: "vault inside plugin", plugin: vault, vault: nested},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps := defaultUninstallDeps()
			deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
			deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
			deps.ConfigDir = func() (string, error) { return tc.vault, nil }
			deps.PluginDir = func() (string, error) { return tc.plugin, nil }
			purged := false
			deps.PurgePlugin = func(string) error { purged = true; return nil }
			deps.PurgeVault = func(string) error { purged = true; return nil }

			_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
			if err == nil {
				t.Fatal("overlapping purge targets must be refused")
			}
			if purged {
				t.Fatal("nothing may be purged when the targets overlap")
			}
			if _, statErr := os.Stat(vault); statErr != nil {
				t.Fatalf("the vault must survive: %v", statErr)
			}
		})
	}
}

// TestCmdUninstallPurgeRefusesNonDirectory makes sure a file that happens to
// sit where the vault is expected is not deleted, and that the plugin stays
// untouched because the check happens before any removal.
func TestCmdUninstallPurgeRefusesNonDirectory(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	if err := os.WriteFile(vault, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return vault, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a file in place of the vault must be refused")
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when one of the targets is unsafe")
	}
	if _, statErr := os.Stat(vault); statErr != nil {
		t.Fatalf("the file must survive: %v", statErr)
	}
}

// TestCmdUninstallPurgeRefusesRelativeTarget makes sure a relative path is
// refused instead of being resolved against the current working directory,
// which could delete an unrelated directory that happens to be named
// agy-byom.
func TestCmdUninstallPurgeRefusesRelativeTarget(t *testing.T) {
	home := purgeHome(t)
	other := t.TempDir()
	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return "relative/agy-byom", nil }
	deps.PluginDir = func() (string, error) { return filepath.Join(other, "plugins", "agy-byom"), nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a relative purge target must be refused")
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged for a relative target")
	}
	if _, statErr := os.Stat(filepath.Join(home, "agy-byom")); !os.IsNotExist(statErr) {
		t.Fatalf("nothing may be purged for a relative target: %v", statErr)
	}
}

// TestCmdUninstallPurgeSkipsWhenSettingsFail makes sure the vault survives a
// failed settings cleanup: the API keys must still be exportable.
func TestCmdUninstallPurgeSkipsWhenSettingsFail(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	plugin := filepath.Join(home, "plugins", "agy-byom")
	for _, dir := range []string{vault, plugin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) {
		return antigravity.SyncStatus{}, errors.New("could not remove the IDE settings")
	}
	deps.ConfigDir = func() (string, error) { return vault, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	_, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err == nil {
		t.Fatal("a failed settings cleanup must fail the uninstall")
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when the settings cleanup failed")
	}
}

// TestCmdUninstallPurgeReportsMissingTargets checks that a purge without any
// installed directory succeeds and says so instead of claiming a removal.
func TestCmdUninstallPurgeReportsMissingTargets(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	plugin := filepath.Join(home, "plugins", "agy-byom")

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return vault, nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }

	stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) })
	if err != nil {
		t.Fatalf("uninstall --purge without targets: %v", err)
	}
	if !strings.Contains(stdout, "No Antigravity plugin installed") {
		t.Fatalf("the missing plugin must be reported: %q", stdout)
	}
	if !strings.Contains(stdout, "No configuration vault") {
		t.Fatalf("the missing vault must be reported: %q", stdout)
	}
	if strings.Contains(stdout, "Removed Antigravity plugin") || strings.Contains(stdout, "Purged config") {
		t.Fatalf("nothing may be reported as removed: %q", stdout)
	}
}

// TestCmdUninstallPurgeRefusesRootAndHome covers the two paths that must never
// be deleted recursively.
func TestCmdUninstallPurgeRefusesRootAndHome(t *testing.T) {
	home := purgeHome(t)
	for _, unsafe := range []string{string(filepath.Separator), home} {
		deps := defaultUninstallDeps()
		deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
		deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
		deps.ConfigDir = func() (string, error) { return unsafe, nil }
		deps.PluginDir = func() (string, error) { return filepath.Join(home, "plugins", "agy-byom"), nil }
		vaultPurged := false
		deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
		pluginPurged := false
		deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

		if _, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) }); err == nil {
			t.Fatalf("the unsafe target %q must be refused", unsafe)
		}
		if vaultPurged || pluginPurged {
			t.Fatalf("nothing may be purged for the unsafe target %q", unsafe)
		}
	}
}

// TestCmdUninstallReportsWhatIsLeftInTheIDESettings makes sure a cleanup
// that left something behind is not reported as a complete cleanup: the
// message says what is left and where.
func TestCmdUninstallReportsWhatIsLeftInTheIDESettings(t *testing.T) {
	cliEnv(t)
	idePath := "/home/u/.config/Antigravity/User/settings.json"

	cases := []struct {
		name string
		ide  antigravity.IDESyncStatus
		want string
	}{
		{
			name: "a value the user set on purpose",
			ide: antigravity.IDESyncStatus{
				Installed:        true,
				SettingsPath:     idePath,
				SettingsState:    antigravity.IDESettingsStateUserOverride,
				UserOverride:     true,
				UserOverrideKeys: []string{"codeiumDev.languageServerEnv.GOOGLE_GEMINI_BASE_URL"},
			},
			want: "codeiumDev.languageServerEnv.GOOGLE_GEMINI_BASE_URL",
		},
		{
			name: "a value of agy-byom's that is still there",
			ide: antigravity.IDESyncStatus{
				Installed:        true,
				SettingsPath:     idePath,
				SettingsState:    antigravity.IDESettingsStateInSync,
				GatewayValueLeft: true,
				GatewayValueKeys: []string{"jetski.cloudCodeUrl"},
			},
			want: "jetski.cloudCodeUrl",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps := defaultUninstallDeps()
			deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
			deps.RemoveSync = func() (antigravity.SyncStatus, error) {
				return antigravity.SyncStatus{
					SettingsPath: "cleaned",
					IDE:          tc.ide,
				}, nil
			}

			stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{}, deps) })
			if err != nil {
				t.Fatalf("uninstall: %v", err)
			}
			if strings.Contains(stdout, "✓ Cleaned") {
				t.Fatalf("a partial cleanup must not be reported as complete: %q", stdout)
			}
			if !strings.Contains(stdout, tc.want) {
				t.Fatalf("the message should say what is left (%q): %q", tc.want, stdout)
			}
			if !strings.Contains(stdout, idePath) {
				t.Fatalf("the message should say where it is left: %q", stdout)
			}
		})
	}
}

// TestCmdUninstallReportsCompleteCleanup makes sure a cleanup without a
// leftover is still reported as complete.
func TestCmdUninstallReportsCompleteCleanup(t *testing.T) {
	cliEnv(t)
	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) {
		return antigravity.SyncStatus{
			SettingsPath: "/home/u/.config/Antigravity/settings.json",
			IDE: antigravity.IDESyncStatus{
				Installed:     true,
				SettingsPath:  "/home/u/.config/Antigravity/settings.json",
				SettingsState: antigravity.IDESettingsStateMissing,
			},
		}, nil
	}

	stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{}, deps) })
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if !strings.Contains(stdout, "✓ Cleaned agy-byom entries from") {
		t.Fatalf("a complete cleanup must be reported: %q", stdout)
	}
}

// TestCmdUninstallReportsTheRealIDECleanup runs the REAL cleanup - no
// hand-made status - so the mapping between the IDE state and the message
// cannot be inverted again.
//
// A settings file that carries nothing of agy-byom's is clean after the
// cleanup ("not in sync"), and a file that still carries a gateway value is
// "in sync": the message must follow the leftovers, not the state name.
func TestCmdUninstallReportsTheRealIDECleanup(t *testing.T) {
	cliEnv(t)
	cfgRoot, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	ideDir := filepath.Join(cfgRoot, "Antigravity IDE", "User")
	if err := os.MkdirAll(ideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	idePath := filepath.Join(ideDir, "settings.json")
	// The vault says that the gateway URL is managed, so the URL leaf is
	// agy-byom's business. Using os.UserConfigDir() matches ideUserDataDir()
	// and config.DefaultConfigDir() on Linux, macOS, and Windows.
	vault := filepath.Join(cfgRoot, "agy-byom")
	t.Setenv("AGY_BYOM_CONFIG_DIR", vault)
	if err := os.MkdirAll(vault, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgBytes, err := json.Marshal(map[string]any{
		"antigravity": map[string]any{
			"unlockOrchestrator": true,
			"ideSettingsPath":    idePath,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "config.json"), cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }

	t.Run("a clean IDE file is a complete cleanup", func(t *testing.T) {
		if err := os.WriteFile(idePath, []byte(`{"editor.fontSize": 14}`), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{}, deps) })
		if err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		if !strings.Contains(stdout, "✓ Cleaned agy-byom entries from") {
			t.Fatalf("a clean IDE file must be reported as a complete cleanup: %q", stdout)
		}
		if strings.Contains(stdout, "!") {
			t.Fatalf("a clean IDE file must not produce a warning: %q", stdout)
		}
	})

	t.Run("an IDE file that carries a value agy-byom does not own is reported, not deleted", func(t *testing.T) {
		if err := os.WriteFile(idePath, []byte(`{"jetski.cloudCodeUrl": "http://127.0.0.1:24180"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := runCLI(t, func() error { return cmdUninstall([]string{}, deps) })
		if err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		if strings.Contains(stdout, "✓ Cleaned agy-byom entries from") {
			t.Fatalf("a partial cleanup must not be reported as complete: %q", stdout)
		}
		if !strings.Contains(stdout, "jetski.cloudCodeUrl") {
			t.Fatalf("the message should name the leaf that is left: %q", stdout)
		}
		if !strings.Contains(stdout, idePath) {
			t.Fatalf("the message should say where it is left: %q", stdout)
		}
		after, readErr := os.ReadFile(idePath)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !strings.Contains(string(after), "127.0.0.1:24180") {
			t.Fatalf("a value agy-byom does not own must not be deleted: %s", after)
		}
	})
}

// symlinkFreeDir resolves the symbolic links of dir.
//
// The temporary directory of the operating system can sit behind one (on
// macOS /var is a link to /private/var), and the purge guard refuses a path
// that contains a link: the fixtures must not trip over that rule.
func symlinkFreeDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve the temporary directory %s: %v", dir, err)
	}
	return resolved
}

// purgeHome returns an isolated home directory whose path contains no
// symbolic link, so the purge fixtures exercise the guard's own rules and
// not the temporary directory of the operating system.
func purgeHome(t *testing.T) string {
	t.Helper()
	home := symlinkFreeDir(t, cliEnv(t))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join(home, ".config", "agy-byom"))
	return home
}

// TestCmdUninstallPurgeRefusesUncleanTarget makes sure a purge target that is
// not already the exact, clean path is refused instead of being rewritten
// into a different path that is then deleted.
func TestCmdUninstallPurgeRefusesUncleanTarget(t *testing.T) {
	home := purgeHome(t)
	vault := filepath.Join(home, "agy-byom")
	plugin := filepath.Join(home, "plugins", "agy-byom")
	for _, dir := range []string{vault, plugin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	for _, unclean := range []string{
		vault + "/",
		home + "/./agy-byom",
		vault + "//",
	} {
		deps := defaultUninstallDeps()
		deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
		deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
		deps.ConfigDir = func() (string, error) { return unclean, nil }
		deps.PluginDir = func() (string, error) { return plugin, nil }
		vaultPurged := false
		deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
		pluginPurged := false
		deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

		if _, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) }); err == nil {
			t.Fatalf("the unclean target %q must be refused", unclean)
		}
		if vaultPurged || pluginPurged {
			t.Fatalf("nothing may be purged for the unclean target %q", unclean)
		}
		if _, statErr := os.Stat(vault); statErr != nil {
			t.Fatalf("the vault must survive the unclean target %q: %v", unclean, statErr)
		}
	}
}

// TestCmdUninstallPurgeRefusesSymlinkedAncestorOutsideHome makes sure a
// symbolic link above the home directory cannot redirect the deletion.
func TestCmdUninstallPurgeRefusesSymlinkedAncestorOutsideHome(t *testing.T) {
	home := purgeHome(t)
	elsewhere := symlinkFreeDir(t, t.TempDir())
	real := filepath.Join(elsewhere, "agy-byom")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(elsewhere, "alias")
	if err := os.Symlink(elsewhere, alias); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}
	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return filepath.Join(alias, "agy-byom"), nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	if _, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) }); err == nil {
		t.Fatal("a target behind a symbolic link outside the home directory must be refused")
	} else if !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("the error should name the symbolic link: %v", err)
	} else if !strings.Contains(err.Error(), strconv.Quote(alias)) {
		// The refusal has to come from the link under test, not from a link
		// somewhere else in the path.
		t.Fatalf("the error should name the refused link %q: %v", alias, err)
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when one of the targets is unsafe")
	}
	if _, statErr := os.Lstat(real); statErr != nil {
		t.Fatalf("the directory behind the link must survive: %v", statErr)
	}
}

// TestCmdUninstallPurgeFailsClosedWithoutHome makes sure the purge refuses
// to delete anything when the home directory cannot be resolved.
func TestCmdUninstallPurgeFailsClosedWithoutHome(t *testing.T) {
	home := purgeHome(t)
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	plugin := filepath.Join(home, "plugins", "agy-byom")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}

	deps := defaultUninstallDeps()
	deps.UninstallService = func() (string, error) { return "Removed systemd --user unit", nil }
	deps.RemoveSync = func() (antigravity.SyncStatus, error) { return antigravity.SyncStatus{SettingsPath: "cleaned"}, nil }
	deps.ConfigDir = func() (string, error) { return filepath.Join(home, "agy-byom"), nil }
	deps.PluginDir = func() (string, error) { return plugin, nil }
	vaultPurged := false
	deps.PurgeVault = func(string) error { vaultPurged = true; return nil }
	pluginPurged := false
	deps.PurgePlugin = func(string) error { pluginPurged = true; return nil }

	if _, _, err := runCLI(t, func() error { return cmdUninstall([]string{"--purge"}, deps) }); err == nil {
		t.Fatal("an unresolvable home directory must fail the purge")
	}
	if vaultPurged || pluginPurged {
		t.Fatal("nothing may be purged when the home directory cannot be resolved")
	}
}
