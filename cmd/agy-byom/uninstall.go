package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
)

// uninstallDeps are the side effects `agy-byom uninstall` performs. They are
// injected so the command can be tested without touching the real service
// manager, the user's vault or their Antigravity settings.
type uninstallDeps struct {
	UninstallService func() (string, error)
	RemoveSync       func() (antigravity.SyncStatus, error)
	PurgeVault       func(path string) error
	PurgePlugin      func(path string) error
	ConfigDir        func() (string, error)
	PluginDir        func() (string, error)
}

func defaultUninstallDeps() uninstallDeps {
	return uninstallDeps{
		UninstallService: antigravity.UninstallService,
		RemoveSync:       realRemoveSync,
		PurgeVault:       os.RemoveAll,
		PurgePlugin:      os.RemoveAll,
		ConfigDir:        config.DefaultConfigDir,
		PluginDir:        defaultPluginDir,
	}
}

// realRemoveSync removes the BYOM entries from the user's Antigravity
// settings and reports the state of every surface it touched.
func realRemoveSync() (antigravity.SyncStatus, error) {
	store, err := config.NewStore("")
	if err != nil {
		return antigravity.SyncStatus{}, err
	}
	return antigravity.RemoveSync(store.Get())
}

// defaultPluginDir is where the BYOM Studio plugin lives.
func defaultPluginDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return installedPluginDir(home), nil
}

// cmdUninstall removes the background service and, on request, the user's
// settings, vault and plugin.
//
// Every step reports what really happened: a step that fails aborts the
// remaining destructive steps and makes the command exit non-zero, so a
// failed cleanup is never printed as a success.
func cmdUninstall(args []string, deps uninstallDeps) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	keep := fs.Bool("keep-settings", false, "Keep customModelsConfig in Antigravity settings.json")
	purge := fs.Bool("purge", false, "Delete vault config, telemetry data, and installed Antigravity plugin")
	_ = fs.Parse(args)

	msg, err := deps.UninstallService()
	if err != nil {
		return fmt.Errorf("remove the background service: %w", err)
	}
	fmt.Println("✓", msg)

	if !*keep {
		st, err := deps.RemoveSync()
		if err != nil {
			return fmt.Errorf("clean the Antigravity settings: %w", err)
		}
		printSyncResult(st)
	}

	if !*purge {
		return nil
	}

	// Both targets are resolved, validated and inspected BEFORE anything is
	// deleted, so an unsafe or unreadable path cannot leave the machine
	// half-uninstalled.
	pluginDir, err := deps.PluginDir()
	if err != nil {
		return fmt.Errorf("locate the installed plugin: %w", err)
	}
	cfgDir, err := deps.ConfigDir()
	if err != nil {
		return fmt.Errorf("locate the configuration directory: %w", err)
	}

	plugin, err := preparePurgeTarget(pluginDir, "Antigravity plugin")
	if err != nil {
		return err
	}
	vault, err := preparePurgeTarget(cfgDir, "configuration vault")
	if err != nil {
		return err
	}
	if err := checkPurgeTargetsDistinct(plugin, vault); err != nil {
		return err
	}

	// The plugin goes first: if it cannot be removed, the vault stays so the
	// configuration can still be exported and re-installed later.
	if !plugin.exists {
		fmt.Printf("- No Antigravity plugin installed at %s\n", plugin.path)
	} else if err := deps.PurgePlugin(plugin.path); err != nil {
		return fmt.Errorf("remove the Antigravity plugin at %s: %w", plugin.path, err)
	} else {
		fmt.Printf("✓ Removed Antigravity plugin: %s\n", plugin.path)
	}

	if !vault.exists {
		fmt.Printf("- No configuration vault at %s\n", vault.path)
	} else if err := deps.PurgeVault(vault.path); err != nil {
		return fmt.Errorf("purge the configuration & telemetry vault at %s: %w", vault.path, err)
	} else {
		fmt.Printf("✓ Purged config & telemetry vault: %s\n", vault.path)
	}
	return nil
}

// printSyncResult reports the settings cleanup.
//
// A cleanup that left something behind is NOT a complete cleanup, so the
// message says what is left and where instead of claiming success.
func printSyncResult(st antigravity.SyncStatus) {
	left := ideCleanupLeftovers(st.IDE)
	switch {
	case st.SettingsPath != "" && left == "":
		fmt.Printf("✓ Cleaned agy-byom entries from %s\n", st.SettingsPath)
	case st.SettingsPath != "":
		fmt.Printf("! Cleaned agy-byom entries from %s, but %s\n", st.SettingsPath, left)
	case left != "":
		fmt.Printf("! %s\n", left)
	}
}

// ideCleanupLeftovers describes what the Antigravity IDE settings still
// carry after the cleanup. An empty result means nothing was left behind.
//
// It is derived from the status, not from a guess. The IDE state alone cannot
// say it: a file that carries nothing of agy-byom's is "not in sync" after
// the cleanup, and a file that still points at the gateway is "in sync" - so
// the leftover is the leaves that still carry a value of agy-byom's, which
// the status reports on its own.
//
// A file that could not be read or parsed, and an ownership sidecar that
// could not be read, are not reported here: the cleanup fails for them, so
// the command stops with that error instead.
func ideCleanupLeftovers(ide antigravity.IDESyncStatus) string {
	if !ide.Installed || ide.SettingsPath == "" {
		return ""
	}
	var left []string
	if ide.GatewayValueLeft {
		left = append(left, fmt.Sprintf("the Antigravity IDE settings at %s still carry a value that points at this gateway (%s); agy-byom does not own that value, so it left it as it is",
			ide.SettingsPath, joinLeafKeys(ide.GatewayValueKeys)))
	}
	if ide.UserOverride {
		left = append(left, fmt.Sprintf("the Antigravity IDE settings at %s still carry the value you set yourself (%s) - agy-byom leaves it alone",
			ide.SettingsPath, joinLeafKeys(ide.UserOverrideKeys)))
	}
	return strings.Join(left, "; ")
}

// joinLeafKeys names the leaves in a message.
func joinLeafKeys(keys []string) string {
	if len(keys) == 0 {
		return "one managed value"
	}
	return strings.Join(keys, ", ")
}

// purgeTarget is a directory that has been checked and may be deleted.
type purgeTarget struct {
	path      string // the exact, already-clean absolute path
	canonical string // the same path with every symbolic link resolved
	what      string
	exists    bool
}

// preparePurgeTarget refuses paths that must never be deleted recursively and
// reports whether the target currently exists.
//
// A target is only accepted when it is an absolute, already-clean path whose
// last element is exactly "agy-byom", when no element of the path is a
// symbolic link, and when it resolves neither to the home directory nor to an
// ancestor of it. An input that is not already clean is refused instead of
// being rewritten into a different path, and anything that cannot be
// resolved fails closed.
func preparePurgeTarget(path, what string) (purgeTarget, error) {
	target := purgeTarget{what: what}
	if strings.TrimSpace(path) == "" {
		return target, fmt.Errorf("refusing to purge an empty %s path", what)
	}
	if !filepath.IsAbs(path) {
		return target, fmt.Errorf("refusing to purge %q: the %s path must be absolute", path, what)
	}
	if hasDotDot(path) {
		return target, fmt.Errorf("refusing to purge %q: the %s path must not contain %q", path, what, "..")
	}
	if clean := filepath.Clean(path); clean != path {
		return target, fmt.Errorf("refusing to purge %q: the %s path must be an exact, already-clean path (use %q)", path, what, clean)
	}
	if filepath.Base(path) != "agy-byom" {
		return target, fmt.Errorf("refusing to purge %q: it is not an agy-byom directory; remove it manually if that is what you want", path)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return target, fmt.Errorf("refusing to purge %q: cannot resolve the home directory: %w", path, err)
	}
	homeAbs, err := filepath.Abs(home)
	if err != nil {
		return target, fmt.Errorf("refusing to purge %q: cannot resolve the home directory: %w", path, err)
	}
	homeAbs = filepath.Clean(homeAbs)

	// A symbolic link anywhere in the path - the target itself or any of its
	// ancestors, also outside the home directory - can redirect the recursive
	// delete to unrelated data, so the whole path must be free of links.
	if err := rejectSymlinkedPath(path); err != nil {
		return target, fmt.Errorf("refusing to purge %q: %w", path, err)
	}

	canonicalHome, err := canonicalPath(homeAbs)
	if err != nil {
		return target, fmt.Errorf("refusing to purge %q: cannot resolve the home directory %q: %w", path, homeAbs, err)
	}
	canonical, err := canonicalPath(path)
	if err != nil {
		return target, fmt.Errorf("refusing to purge %q: cannot resolve the path: %w", path, err)
	}
	if canonical == canonicalHome || path == homeAbs {
		return target, fmt.Errorf("refusing to purge the home directory %q", path)
	}
	if isWithin(canonicalHome, canonical) {
		return target, fmt.Errorf("refusing to purge %q: it contains the home directory %q", path, homeAbs)
	}

	info, statErr := os.Lstat(path)
	switch {
	case statErr == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return target, fmt.Errorf("refusing to purge %q: the %s path is a symbolic link", path, what)
		}
		if !info.IsDir() {
			return target, fmt.Errorf("refusing to purge %q: the %s path is not a directory", path, what)
		}
		target.exists = true
	case errors.Is(statErr, os.ErrNotExist):
		// Nothing to delete; the path was still validated above.
	default:
		return target, fmt.Errorf("inspect the %s at %s: %w", what, path, statErr)
	}

	target.path = path
	target.canonical = canonical
	return target, nil
}

// hasDotDot reports whether one of the path elements is "..".
func hasDotDot(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// rejectSymlinkedPath refuses a path whose own element or any of its
// ancestors is a symbolic link.
//
// There is no exception for links outside the home directory: a link in the
// path can point the recursive delete at somebody else's data, so the whole
// path must be free of links.
func rejectSymlinkedPath(path string) error {
	clean := filepath.Clean(path)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	current := vol + string(filepath.Separator)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// The remaining elements cannot exist either.
				return nil
			}
			return fmt.Errorf("cannot inspect %q: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("the path contains the symbolic link %q; remove the link by hand if you want the directory deleted", current)
		}
	}
	return nil
}

// canonicalPath resolves the symbolic links of the longest existing prefix
// of path and re-appends the missing parts, so a directory that does not
// exist yet can still be checked.
func canonicalPath(path string) (string, error) {
	missing := []string{}
	current := path
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for _, part := range missing {
				resolved = filepath.Join(resolved, part)
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append([]string{filepath.Base(current)}, missing...)
		current = parent
	}
}

// checkPurgeTargetsDistinct refuses two purge targets that are the same
// directory or where one contains the other, so a single removal can never
// delete the other by accident.
func checkPurgeTargetsDistinct(a, b purgeTarget) error {
	if a.canonical == b.canonical {
		return fmt.Errorf("refusing to purge: the %s and the %s resolve to the same directory %q", a.what, b.what, a.path)
	}
	if isWithin(a.canonical, b.canonical) {
		return fmt.Errorf("refusing to purge: the %s at %q is inside the %s at %q", a.what, a.path, b.what, b.path)
	}
	if isWithin(b.canonical, a.canonical) {
		return fmt.Errorf("refusing to purge: the %s at %q is inside the %s at %q", b.what, b.path, a.what, a.path)
	}
	return nil
}

// isWithin reports whether child is strictly inside parent.
func isWithin(child, parent string) bool {
	if parent == "" || child == "" {
		return false
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
