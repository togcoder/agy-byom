package antigravity

import (
	"errors"
	"maps"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

const testBase = "http://127.0.0.1:24180"

func TestPlanWinEnvInstall(t *testing.T) {
	t.Run("fresh machine gets every variable and the owner mark", func(t *testing.T) {
		changes, kept := planWinEnvInstall(map[string]string{}, map[string]string{}, testBase)
		want := []winEnvChange{
			{"CLOUD_CODE_URL", testBase}, {"GOOGLE_GEMINI_BASE_URL", testBase}, {"AICODE_ENDPOINT_URL", testBase},
			{"GEMINI_API_KEY", winEnvLocalKey}, {winEnvOwnerVar, testBase},
		}
		if !reflect.DeepEqual(changes, want) || kept != nil {
			t.Fatalf("changes=%v kept=%v", changes, kept)
		}
	})
	t.Run("already in place writes nothing", func(t *testing.T) {
		user := map[string]string{"CLOUD_CODE_URL": testBase, "GOOGLE_GEMINI_BASE_URL": testBase, "AICODE_ENDPOINT_URL": testBase,
			"GEMINI_API_KEY": winEnvLocalKey, winEnvOwnerVar: testBase}
		if changes, kept := planWinEnvInstall(user, nil, testBase); len(changes) != 0 || kept != nil {
			t.Fatalf("changes=%v kept=%v", changes, kept)
		}
	})
	t.Run("port change moves only what agy-byom wrote", func(t *testing.T) {
		old := "http://127.0.0.1:24999"
		user := map[string]string{"CLOUD_CODE_URL": old, "GOOGLE_GEMINI_BASE_URL": "http://127.0.0.1:24181", "AICODE_ENDPOINT_URL": old,
			"GEMINI_API_KEY": winEnvLocalKey, winEnvOwnerVar: old}
		changes, kept := planWinEnvInstall(user, nil, testBase)
		want := []winEnvChange{{"CLOUD_CODE_URL", testBase}, {"AICODE_ENDPOINT_URL", testBase}, {winEnvOwnerVar, testBase}}
		if !reflect.DeepEqual(changes, want) || !reflect.DeepEqual(kept, []string{"GOOGLE_GEMINI_BASE_URL"}) {
			t.Fatalf("changes=%v kept=%v", changes, kept)
		}
	})
	t.Run("the user's own values and keys are kept", func(t *testing.T) {
		user := map[string]string{"CLOUD_CODE_URL": "http://127.0.0.1:24181", "GOOGLE_API_KEY": "real"}
		machine := map[string]string{"AICODE_ENDPOINT_URL": "http://proxy"}
		changes, kept := planWinEnvInstall(user, machine, testBase)
		want := []winEnvChange{{"GOOGLE_GEMINI_BASE_URL", testBase}, {winEnvOwnerVar, testBase}}
		if !reflect.DeepEqual(changes, want) || !reflect.DeepEqual(kept, []string{"CLOUD_CODE_URL", "AICODE_ENDPOINT_URL"}) {
			t.Fatalf("changes=%v kept=%v", changes, kept)
		}
	})
}

func TestPlanWinEnvRemoveTakesOnlyOwnValues(t *testing.T) {
	user := map[string]string{"CLOUD_CODE_URL": testBase, "GOOGLE_GEMINI_BASE_URL": "http://127.0.0.1:24181", "AICODE_ENDPOINT_URL": testBase,
		"GEMINI_API_KEY": winEnvLocalKey, "GOOGLE_API_KEY": "real", winEnvOwnerVar: testBase}
	got := planWinEnvRemove(user, "")
	want := []winEnvChange{{Name: "CLOUD_CODE_URL"}, {Name: "AICODE_ENDPOINT_URL"}, {Name: "GEMINI_API_KEY"}, {Name: winEnvOwnerVar}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := planWinEnvRemove(map[string]string{"CLOUD_CODE_URL": "http://mine"}, ""); len(got) != 0 {
		t.Fatalf("nothing of agy-byom's to remove, got %v", got)
	}
}

func TestAppendPathEntry(t *testing.T) {
	cases := []struct {
		name      string
		cur       string
		dir       string
		wantNext  string
		wantAdded bool
	}{
		{"empty path", "", `C:\Users\me\bin`, `C:\Users\me\bin`, true},
		{"only semicolons", ";;;", `C:\Users\me\bin`, `C:\Users\me\bin`, true},
		{"append to existing", `C:\a;C:\b`, `C:\Users\me\bin`, `C:\a;C:\b;C:\Users\me\bin`, true},
		{"no duplicate semicolon on trailing", `C:\a;C:\b;`, `C:\Users\me\bin`, `C:\a;C:\b;C:\Users\me\bin`, true},
		{"case-insensitive match", `C:\a;c:\users\me\bin`, `C:\Users\me\bin`, `C:\a;c:\users\me\bin`, false},
		{"trailing slash match", `C:\a;C:\Users\me\bin\`, `C:\Users\me\bin`, `C:\a;C:\Users\me\bin\`, false},
		{"empty dir is no-op", `C:\a`, "", `C:\a`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, added := appendPathEntry(tc.cur, tc.dir)
			if added != tc.wantAdded || got != tc.wantNext {
				t.Fatalf("appendPathEntry(%q, %q) = (%q, %v), want (%q, %v)", tc.cur, tc.dir, got, added, tc.wantNext, tc.wantAdded)
			}
		})
	}
}

func TestEnsureWindowsUserPath(t *testing.T) {
	user := map[string]string{"Path": `C:\Windows\System32`}
	writes := fakeWinEnv(t, user)

	added, err := EnsureWindowsUserPath(`C:\Users\me\.local\bin`)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if added || *writes != 0 {
			t.Fatalf("non-Windows must be no-op: added=%v writes=%d", added, *writes)
		}
		return
	}
	if !added || *writes != 1 || user["Path"] != `C:\Windows\System32;C:\Users\me\.local\bin` {
		t.Fatalf("first call: added=%v writes=%d Path=%q", added, *writes, user["Path"])
	}
	// Idempotent case-insensitive check.
	added2, err := EnsureWindowsUserPath(`c:\users\me\.local\bin\`)
	if err != nil || added2 || *writes != 1 {
		t.Fatalf("second call must be no-op: added=%v writes=%d err=%v", added2, *writes, err)
	}
}

func TestPlanWinEnvInstallWithBundle(t *testing.T) {
	const bundle = `C:\Users\me\.config\agy-byom\certs\ca-bundle.pem`
	t.Run("sets SSL_CERT_FILE and owner mark when unset", func(t *testing.T) {
		changes, kept := planWinEnvInstallWithBundle(map[string]string{}, map[string]string{}, testBase, bundle)
		want := []winEnvChange{
			{"CLOUD_CODE_URL", testBase}, {"GOOGLE_GEMINI_BASE_URL", testBase}, {"AICODE_ENDPOINT_URL", testBase},
			{"GEMINI_API_KEY", winEnvLocalKey}, {winEnvOwnerVar, testBase},
			{winEnvSSLVar, bundle}, {winEnvSSLOwnerVar, bundle},
		}
		if !reflect.DeepEqual(changes, want) || kept != nil {
			t.Fatalf("changes=%v kept=%v", changes, kept)
		}
	})
	t.Run("preserves user override", func(t *testing.T) {
		user := map[string]string{winEnvSSLVar: `C:\corp\ca.pem`}
		changes, kept := planWinEnvInstallWithBundle(user, map[string]string{}, testBase, bundle)
		for _, c := range changes {
			if c.Name == winEnvSSLVar || c.Name == winEnvSSLOwnerVar {
				t.Fatalf("must not overwrite user SSL_CERT_FILE: %v", changes)
			}
		}
		if !reflect.DeepEqual(kept, []string{winEnvSSLVar}) {
			t.Fatalf("kept=%v, want [%s]", kept, winEnvSSLVar)
		}
	})
	t.Run("preserves machine override", func(t *testing.T) {
		machine := map[string]string{winEnvSSLVar: `C:\corp\machine-ca.pem`}
		_, kept := planWinEnvInstallWithBundle(map[string]string{}, machine, testBase, bundle)
		if !reflect.DeepEqual(kept, []string{winEnvSSLVar}) {
			t.Fatalf("kept=%v, want [%s]", kept, winEnvSSLVar)
		}
	})
	t.Run("remove deletes only owned SSL_CERT_FILE", func(t *testing.T) {
		owned := map[string]string{
			winEnvSSLVar:      bundle,
			winEnvSSLOwnerVar: bundle,
		}
		got := planWinEnvRemove(owned, "")
		want := []winEnvChange{{Name: winEnvSSLVar}, {Name: winEnvSSLOwnerVar}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}

		userChanged := map[string]string{
			winEnvSSLVar:      `C:\corp\ca.pem`,
			winEnvSSLOwnerVar: bundle,
		}
		got2 := planWinEnvRemove(userChanged, "")
		want2 := []winEnvChange{{Name: winEnvSSLOwnerVar}}
		if !reflect.DeepEqual(got2, want2) {
			t.Fatalf("user-changed SSL_CERT_FILE must be kept: got %v, want %v", got2, want2)
		}
	})
}

func TestClaimWinEnvWithBundleAndOptOut(t *testing.T) {
	const bundle = `C:\Users\me\.config\agy-byom\certs\ca-bundle.pem`
	user := map[string]string{}
	fakeWinEnv(t, user)

	cfg := config.DefaultConfig()
	release, err := claimWinEnvWithBundle(cfg, bundle)
	if err != nil {
		t.Fatal(err)
	}
	if user[winEnvSSLVar] != bundle || user[winEnvSSLOwnerVar] != bundle {
		t.Fatalf("expected SSL_CERT_FILE and owner var set: %v", user)
	}
	release()
	if len(user) != 0 {
		t.Fatalf("release must clean all owned vars: %v", user)
	}

	t.Setenv("AGY_BYOM_NO_USER_ENV", "1")
	if _, err := claimWinEnvWithBundle(cfg, bundle); err != nil || len(user) != 0 {
		t.Fatalf("opt-out must leave user env empty: %v %v", user, err)
	}
}

func TestSyncWindowsUserEnvReturnsWriteError(t *testing.T) {
	user := map[string]string{"CLOUD_CODE_URL": testBase, winEnvOwnerVar: testBase}
	fakeWinEnv(t, user)
	writeWinEnv = func([]winEnvChange) error { return errors.New("access denied") }

	if _, err := syncWindowsUserEnv("", false); err == nil {
		t.Fatal("expected write error to propagate")
	}
}

// fakeWinEnv stands in for HKCU\Environment.
func fakeWinEnv(t *testing.T, user map[string]string) *int {
	t.Helper()
	writes := 0
	oldR, oldW := readWinEnv, writeWinEnv
	t.Cleanup(func() { readWinEnv, writeWinEnv = oldR, oldW })
	readWinEnv = func(machine bool, names []string) (map[string]string, error) {
		out := map[string]string{}
		if !machine {
			for _, n := range names {
				if v, ok := user[n]; ok {
					out[n] = v
				}
			}
		}
		return out, nil
	}
	writeWinEnv = func(changes []winEnvChange) error {
		writes++
		for _, c := range changes {
			if c.Value == "" {
				delete(user, c.Name)
			} else {
				user[c.Name] = c.Value
			}
		}
		return nil
	}
	return &writes
}

func TestSyncWindowsUserEnvRoundTrip(t *testing.T) {
	user := map[string]string{"PATH": `C:\x`}
	writes := fakeWinEnv(t, user)

	if _, err := syncWindowsUserEnv(testBase, true); err != nil {
		t.Fatal(err)
	}
	if !windowsUserEnvActive() || user["GEMINI_API_KEY"] != winEnvLocalKey {
		t.Fatalf("after install: %v", user)
	}
	if _, err := syncWindowsUserEnv(testBase, true); err != nil || *writes != 1 {
		t.Fatalf("a second sync must not write again: writes=%d err=%v", *writes, err)
	}

	t.Setenv("AGY_BYOM_NO_USER_ENV", "1")
	if _, err := syncWindowsUserEnv(testBase, true); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(user, map[string]string{"PATH": `C:\x`}) || windowsUserEnvActive() {
		t.Fatalf("opt-out must leave only the user's own variables: %v", user)
	}
	for n := range user {
		if strings.HasPrefix(n, "AGY_BYOM") {
			t.Fatalf("owner mark left behind: %v", user)
		}
	}
}

func TestClaimWinEnvFollowsTheGatewayLifetime(t *testing.T) {
	user := map[string]string{}
	fakeWinEnv(t, user)

	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = true
	release, err := claimWinEnv(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if user["CLOUD_CODE_URL"] != EndpointBase(cfg) || !windowsUserEnvActive() {
		t.Fatalf("a running gateway must claim the user environment: %v", user)
	}
	release()
	if len(user) != 0 {
		t.Fatalf("a clean stop must leave nothing, so Antigravity falls back to Google: %v", user)
	}

	// Before the first BYOM model the gateway still claims it: Antigravity reads
	// its environment only at start, so one opened now must already ask the
	// gateway, or models added later stay hidden until it is reopened.
	cfg.Antigravity.UnlockOrchestrator = false
	release, err = claimWinEnv(cfg)
	if err != nil || user["CLOUD_CODE_URL"] != EndpointBase(cfg) {
		t.Fatalf("a running gateway must claim the user environment before the first model: %v %v", user, err)
	}
	release()
	if len(user) != 0 {
		t.Fatalf("a clean stop must leave nothing: %v", user)
	}

	t.Setenv("AGY_BYOM_NO_USER_ENV", "1")
	if _, err := claimWinEnv(cfg); err != nil || len(user) != 0 {
		t.Fatalf("the opt-out must keep the user environment untouched: %v %v", user, err)
	}
}

func TestDesktopHookWantedKeepsWindowsHookBeforeFirstModel(t *testing.T) {
	empty := config.DefaultConfig()
	withModel := config.DefaultConfig()
	withModel.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "m", Enabled: true}}}}
	for _, tc := range []struct {
		goos string
		cfg  config.Config
		want bool
	}{
		{"windows", empty, true},
		{"windows", withModel, true},
		{"linux", empty, false},
		{"darwin", empty, false},
		{"linux", withModel, true},
	} {
		if got := desktopHookWanted(tc.goos, tc.cfg); got != tc.want {
			t.Errorf("desktopHookWanted(%s, models=%d) = %v, want %v", tc.goos, len(tc.cfg.Providers), got, tc.want)
		}
	}
}

// Sync tests must never reach the developer's real HKCU\Environment, where an
// installed agy-byom keeps its gateway variables.
func TestTestBinaryNeverTouchesRealUserEnv(t *testing.T) {
	got, err := readWinEnv(false, []string{"Path", "PATH", "TEMP", "CLOUD_CODE_URL"})
	if err != nil || len(got) != 0 {
		t.Fatalf("a test binary must read an empty user environment, got %v %v", got, err)
	}
	if err := writeWinEnv([]winEnvChange{{Name: "CLOUD_CODE_URL"}}); err != nil {
		t.Fatalf("a test binary's writes must go nowhere: %v", err)
	}
}

// A second `agy-byom serve` (other port or config dir, or opted out) must not
// repoint or remove the variables of a gateway that is still running.
func TestSecondGatewayLeavesRunningGatewaysUserEnv(t *testing.T) {
	const otherBase = "http://127.0.0.1:24999"
	for _, optOut := range []string{"", "1"} {
		t.Run("optOut="+optOut, func(t *testing.T) {
			user := map[string]string{}
			writes := fakeWinEnv(t, user)
			running := map[string]bool{testBase: true}
			old := gatewayAnswers
			t.Cleanup(func() { gatewayAnswers = old })
			gatewayAnswers = func(base string) bool { return running[base] }

			if _, err := syncWindowsUserEnv(testBase, true); err != nil {
				t.Fatal(err)
			}
			want := maps.Clone(user)

			t.Setenv("AGY_BYOM_NO_USER_ENV", optOut)
			other := config.DefaultConfig()
			other.Server.Port = 24999
			release, err := claimWinEnv(other)
			if err != nil || !reflect.DeepEqual(user, want) {
				t.Fatalf("a second serve changed the running gateway's variables: %v %v", user, err)
			}
			// Its sync, with its own gateway up or down.
			for _, up := range []bool{true, false} {
				if _, err := syncWindowsUserEnv(otherBase, up); err != nil || !reflect.DeepEqual(user, want) {
					t.Fatalf("a second sync (up=%v) changed them: %v %v", up, user, err)
				}
			}
			release()
			if !reflect.DeepEqual(user, want) || *writes != 1 {
				t.Fatalf("stopping the second gateway changed them: writes=%d %v", *writes, user)
			}

			// Once that gateway is gone its values are stale and may be replaced or removed.
			running[testBase] = false
			if _, err := syncWindowsUserEnv(otherBase, true); err != nil {
				t.Fatal(err)
			}
			if optOut == "" && user["CLOUD_CODE_URL"] != otherBase || optOut == "1" && len(user) != 0 {
				t.Fatalf("stale values must be taken over: %v", user)
			}
		})
	}
}

// `agy-byom uninstall` and `sync-antigravity --remove` stay unconditional.
func TestExplicitRemoveIgnoresRunningGateway(t *testing.T) {
	user := map[string]string{}
	fakeWinEnv(t, user)
	old := gatewayAnswers
	t.Cleanup(func() { gatewayAnswers = old })
	gatewayAnswers = func(string) bool { return true }
	if _, err := syncWindowsUserEnv(testBase, true); err != nil {
		t.Fatal(err)
	}
	if _, err := syncWindowsUserEnv("", false); err != nil || len(user) != 0 {
		t.Fatalf("remove must take everything out: %v %v", user, err)
	}
}
