package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func fixCfg() config.Config {
	var cfg config.Config
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "m1", Enabled: true}}}}
	cfg.Routing.FallbackOrder = []string{"p/m1", "gone/x", "p/m1", "nope"}
	cfg.Routing.DefaultModel = "gone/default"
	return cfg
}

func cleanRouting(cfg config.Config) config.Config {
	cfg.Routing = config.RoutingConfig{}
	return cfg
}

func TestPruneDanglingFallback(t *testing.T) {
	got, removed := pruneDanglingFallback(fixCfg())
	if strings.Join(got.Routing.FallbackOrder, ",") != "p/m1,p/m1" {
		t.Fatalf("fallbackOrder = %v", got.Routing.FallbackOrder)
	}
	if len(removed) != 2 {
		t.Fatalf("removed = %v", removed)
	}
	if got.Routing.DefaultModel != "gone/default" {
		t.Fatal("single-value routing fields are the user's call and must not be rewritten")
	}
}

type fakeFix struct {
	cfg        config.Config
	saved      *config.Config
	gatewayUp  []bool // successive answers
	restarted  int
	restartErr error
	pending    int
	synced     int
	syncErr    error
	pluginOld  bool
	refreshed  int
	vault      string
}

func (f *fakeFix) build() fixEnv {
	return fixEnv{
		VaultPath:  f.vault,
		Config:     func() config.Config { return f.cfg },
		SaveConfig: func(c config.Config) error { f.saved = &c; f.cfg = c; return nil },
		GatewayUp: func() bool {
			if len(f.gatewayUp) == 0 {
				return true
			}
			v := f.gatewayUp[0]
			if len(f.gatewayUp) > 1 {
				f.gatewayUp = f.gatewayUp[1:]
			}
			return v
		},
		RestartGateway: func() error { f.restarted++; return f.restartErr },
		PendingSync:    func(config.Config) int { return f.pending },
		ApplySync:      func(config.Config) error { f.synced++; f.pending = 0; return f.syncErr },
		PluginOutdated: func() (bool, string) { return f.pluginOld, "plugin v1 vs v2" },
		RefreshPlugin:  func() error { f.refreshed++; f.pluginOld = false; return nil },
		GOOS:           runtime.GOOS,
	}
}

func statusOf(rs []fixResult, name string) fixStatus {
	for _, r := range rs {
		if r.Name == name {
			return r.Status
		}
	}
	return fixStatus(-1)
}

func detailOf(rs []fixResult, name string) string {
	for _, r := range rs {
		if r.Name == name {
			return r.Detail
		}
	}
	return ""
}

func TestRunFixesHealthyChangesNothing(t *testing.T) {
	f := &fakeFix{cfg: cleanRouting(fixCfg())}
	rs := runFixes(f.build())
	for _, r := range rs {
		if r.Status != fixOK {
			t.Fatalf("healthy setup must report ok everywhere: %+v", rs)
		}
	}
	if f.restarted+f.synced+f.refreshed != 0 || f.saved != nil {
		t.Fatalf("nothing should have been touched: %+v", f)
	}
}

func TestRunFixesRestartsDownGateway(t *testing.T) {
	cfg := cleanRouting(fixCfg())
	f := &fakeFix{cfg: cfg, gatewayUp: []bool{false, true}}
	rs := runFixes(f.build())
	if f.restarted != 1 || statusOf(rs, "gateway") != fixFixed {
		t.Fatalf("gateway should be restarted and reported fixed: %+v restarted=%d", rs, f.restarted)
	}
	// a restart that does not bring it up is a failure that needs the user
	f2 := &fakeFix{cfg: cfg, gatewayUp: []bool{false, false}}
	if rs := runFixes(f2.build()); statusOf(rs, "gateway") != fixFailed {
		t.Fatalf("still down after restart must be failed: %+v", rs)
	}
	f3 := &fakeFix{cfg: cfg, gatewayUp: []bool{false}, restartErr: errors.New("systemctl: not found")}
	rs3 := runFixes(f3.build())
	if statusOf(rs3, "gateway") != fixFailed || !strings.Contains(detailOf(rs3, "gateway"), "systemctl") {
		t.Fatalf("restart error must surface: %+v", rs3)
	}
}

func TestRunFixesSyncPluginAndRouting(t *testing.T) {
	dir := t.TempDir()
	vault := filepath.Join(dir, "config.json")
	if err := os.WriteFile(vault, []byte(`{"secret":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeFix{cfg: fixCfg(), pending: 3, pluginOld: true, vault: vault}
	rs := runFixes(f.build())
	if statusOf(rs, "antigravity-sync") != fixFixed || f.synced != 1 {
		t.Fatalf("pending sync must be applied: %+v", rs)
	}
	if statusOf(rs, "plugin") != fixFixed || f.refreshed != 1 {
		t.Fatalf("outdated plugin must be refreshed: %+v", rs)
	}
	if statusOf(rs, "routing") != fixFixed || f.saved == nil || len(f.saved.Routing.FallbackOrder) != 2 {
		t.Fatalf("dangling fallback entries must be pruned: %+v saved=%+v", rs, f.saved)
	}
	matches, _ := filepath.Glob(vault + ".bak-fix-*")
	if len(matches) != 1 {
		t.Fatalf("the vault must be backed up before it is rewritten, got %v", matches)
	}
	if got, _ := os.ReadFile(matches[0]); string(got) != `{"secret":"x"}` {
		t.Fatalf("backup content differs: %q", got)
	}
	// the dangling defaultModel is reported, not rewritten
	if statusOf(rs, "routing-refs") != fixManual {
		t.Fatalf("a dangling single-value ref needs the user: %+v", rs)
	}
	if !hasUnresolved(rs) {
		t.Fatal("manual items count as unresolved")
	}
}

func TestRunFixesSyncFailureIsReported(t *testing.T) {
	f := &fakeFix{cfg: cleanRouting(fixCfg()), pending: 2, syncErr: errors.New("settings.json is read-only")}
	rs := runFixes(f.build())
	if statusOf(rs, "antigravity-sync") != fixFailed || !hasUnresolved(rs) {
		t.Fatalf("a failed sync must be unresolved: %+v", rs)
	}
}

func TestFixVaultPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	dir := t.TempDir()
	vault := filepath.Join(dir, "config.json")
	if err := os.WriteFile(vault, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeFix{cfg: cleanRouting(fixCfg()), vault: vault}
	rs := runFixes(f.build())
	if statusOf(rs, "vault-permissions") != fixFixed {
		t.Fatalf("loose vault permissions must be tightened: %+v", rs)
	}
	if st, _ := os.Stat(vault); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
}

func TestPruneDanglingFallbackPrunesPools(t *testing.T) {
	cfg := fixCfg()
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"keep": {Models: []string{"p/m1", "gone/missing"}},
		"drop": {Models: []string{"gone/only"}},
	}

	got, removed := pruneDanglingFallback(cfg)
	if len(removed) != 4 {
		t.Fatalf("removed = %v, want 4 dangling refs across fallbackOrder and fallbackPools", removed)
	}
	keepPool, ok := got.Routing.FallbackPools["keep"]
	if !ok || strings.Join(keepPool.Models, ",") != "p/m1" {
		t.Fatalf("keep pool = %+v, want [p/m1]", keepPool)
	}
	if _, exists := got.Routing.FallbackPools["drop"]; exists {
		t.Fatalf("expected all-dangling pool 'drop' removed, got %+v", got.Routing.FallbackPools)
	}
}

// Pool entries match only as full provider/model refs in the router, so doctor
// and fix must treat anything else (bare model ID or alias) as dangling.
func TestPoolRefsMustBeFullProviderModelRefs(t *testing.T) {
	cfg := fixCfg()
	cfg.Routing = config.RoutingConfig{}
	cfg.Providers[0].Models = []config.ModelConfig{{ID: "m1", Enabled: true}, {ID: "vendor/m2", Alias: "short", Enabled: true}}
	cfg.Routing.FallbackPools = map[string]config.FallbackPoolConfig{
		"a": {Models: []string{"P/m1", "p/vendor/m2", "vendor/m2", "p/short"}},
	}

	if got := danglingRoutingRefs(cfg); len(got) != 2 {
		t.Fatalf("dangling = %v, want vendor/m2 and p/short", got)
	}
	pruned, _ := pruneDanglingFallback(cfg)
	if got := strings.Join(pruned.Routing.FallbackPools["a"].Models, ","); got != "P/m1,p/vendor/m2" {
		t.Fatalf("pool = %s", got)
	}
}
