package antigravity

import (
	"reflect"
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

func TestWinEnvScriptQuotesAndDeletes(t *testing.T) {
	got := winEnvScript([]winEnvChange{{"CLOUD_CODE_URL", "http://x/'y"}, {Name: "GEMINI_API_KEY"}})
	want := "$ErrorActionPreference='Stop'; [Environment]::SetEnvironmentVariable('CLOUD_CODE_URL', 'http://x/''y', 'User'); [Environment]::SetEnvironmentVariable('GEMINI_API_KEY', $null, 'User')"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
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

	if _, err := syncWindowsUserEnv(testBase, "", true); err != nil {
		t.Fatal(err)
	}
	if !windowsUserEnvActive() || user["GEMINI_API_KEY"] != winEnvLocalKey {
		t.Fatalf("after install: %v", user)
	}
	if _, err := syncWindowsUserEnv(testBase, "", true); err != nil || *writes != 1 {
		t.Fatalf("a second sync must not write again: writes=%d err=%v", *writes, err)
	}

	t.Setenv("AGY_BYOM_NO_USER_ENV", "1")
	if _, err := syncWindowsUserEnv(testBase, "", true); err != nil {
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
	bundle := `C:\Users\test\AppData\Roaming\agy-byom\certs\ca-bundle.pem`
	release, err := claimWinEnv(cfg, bundle)
	if err != nil {
		t.Fatal(err)
	}
	if user["CLOUD_CODE_URL"] != EndpointBase(cfg) || !windowsUserEnvActive() {
		t.Fatalf("a running gateway must claim the user environment: %v", user)
	}
	if user[winEnvSSLCertVar] != bundle || user[winEnvSSLCertOwnerVar] != bundle {
		t.Fatalf("SSL_CERT_FILE and owner marker must be set to bundlePath: %v", user)
	}
	release()
	if len(user) != 0 {
		t.Fatalf("a clean stop must leave nothing, so Antigravity falls back to Google: %v", user)
	}

	// Before the first BYOM model the gateway still claims it: Antigravity reads
	// its environment only at start, so one opened now must already ask the
	// gateway, or models added later stay hidden until it is reopened.
	cfg.Antigravity.UnlockOrchestrator = false
	release, err = claimWinEnv(cfg, "")
	if err != nil || user["CLOUD_CODE_URL"] != EndpointBase(cfg) {
		t.Fatalf("a running gateway must claim the user environment before the first model: %v %v", user, err)
	}
	release()
	if len(user) != 0 {
		t.Fatalf("a clean stop must leave nothing: %v", user)
	}

	t.Setenv("AGY_BYOM_NO_USER_ENV", "1")
	if _, err := claimWinEnv(cfg, ""); err != nil || len(user) != 0 {
		t.Fatalf("the opt-out must keep the user environment untouched: %v %v", user, err)
	}
}

func TestPlanWinEnvInstallWithBundleKeepsCustomSSLCertFile(t *testing.T) {
	const bundle = `C:\Users\test\AppData\Roaming\agy-byom\certs\ca-bundle.pem`
	user := map[string]string{winEnvSSLCertVar: `C:\custom\ca.pem`}
	changes, kept := planWinEnvInstallWithBundle(user, nil, testBase, bundle)
	for _, c := range changes {
		if c.Name == winEnvSSLCertVar || c.Name == winEnvSSLCertOwnerVar {
			t.Fatalf("must not overwrite user SSL_CERT_FILE: %v", changes)
		}
	}
	if !reflect.DeepEqual(kept, []string{winEnvSSLCertVar}) {
		t.Fatalf("kept=%v, want [%s]", kept, winEnvSSLCertVar)
	}

	// Remove deletes SSL_CERT_FILE only when owned by agy-byom.
	rmOwned := planWinEnvRemoveWithBundle(map[string]string{winEnvSSLCertVar: bundle, winEnvSSLCertOwnerVar: bundle}, "", "")
	if !reflect.DeepEqual(rmOwned, []winEnvChange{{Name: winEnvSSLCertVar}, {Name: winEnvSSLCertOwnerVar}}) {
		t.Fatalf("remove owned: got %v", rmOwned)
	}
	rmCustom := planWinEnvRemoveWithBundle(map[string]string{winEnvSSLCertVar: `C:\custom\ca.pem`, winEnvSSLCertOwnerVar: bundle}, "", "")
	if !reflect.DeepEqual(rmCustom, []winEnvChange{{Name: winEnvSSLCertOwnerVar}}) {
		t.Fatalf("remove custom override: got %v", rmCustom)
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
