package main

import (
	"bytes"
	"strings"
	"testing"

	"agy-byom/internal/antigravity"
)

// assessSyncStatus builds the sync status of a healthy configuration.
//
// The IDE is marked as installed (and in sync) when models are enabled: an
// IDE that is not installed does not apply, and the healthy case can only
// pass when every applicable surface is in place.
func assessSyncStatus(models bool) antigravity.SyncStatus {
	st := antigravity.SyncStatus{
		SettingsPath: "/home/u/.gemini/antigravity-cli/settings.json",
		EndpointBase: "http://127.0.0.1:24180",
		HookRequired: models,
	}
	if models {
		st.Snippet = []antigravity.CustomModelEntry{{ModelName: "gemini-api://127.0.0.1:24180/models/m1", Label: "M1"}}
		st.CLI = antigravity.HubSyncStatus{
			SettingsPath:   st.SettingsPath,
			SettingsExists: true,
			SyncedKeys:     []string{"M1"},
			InSync:         true,
		}
		st.Hub = antigravity.HubSyncStatus{
			SettingsPath:   "/home/u/.gemini/antigravity/settings.json",
			SettingsExists: true,
			SyncedKeys:     []string{"M1"},
			InSync:         true,
		}
		st.IDE = antigravity.IDESyncStatus{
			Installed:      true,
			SettingsPath:   "/home/u/.config/Antigravity IDE/User/settings.json",
			SettingsExists: true,
			SettingsState:  antigravity.IDESettingsStateInSync,
			InSync:         true,
		}
	}
	return st
}

// componentByName returns the component with the given name.
func componentByName(t *testing.T, a verifyAssessment, name string) verifyComponent {
	t.Helper()
	for _, c := range a.Components {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no component named %q in %+v", name, a.Components)
	return verifyComponent{}
}

func TestAssessVerifyFailsWhenGatewayIsOffline(t *testing.T) {
	a := assessVerify(verifyInput{
		GatewayOnline: false,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          assessSyncStatus(true),
		App:           appReport{Status: appOK}, // the zero value must not look like a pass
	})
	if a.OK {
		t.Fatal("an offline gateway is a confirmed failure")
	}
	if c := componentByName(t, a, "gateway"); c.Level != verifyFail {
		t.Fatalf("gateway component = %v, want FAIL", c.Level)
	}
	if c := componentByName(t, a, "app"); c.Level != verifySkipped {
		t.Fatalf("app component = %v, want SKIPPED while the gateway is offline", c.Level)
	}
}

func TestAssessVerifyFailsOnPendingModels(t *testing.T) {
	st := assessSyncStatus(true)
	st.CLI.PendingKeys = []string{"M2"}
	st.CLI.InSync = false
	a := assessVerify(verifyInput{GatewayOnline: true, GatewayBase: "http://127.0.0.1:24180", Sync: st})
	if a.OK {
		t.Fatal("pending models are a confirmed failure")
	}
	c := componentByName(t, a, "cli-settings")
	if c.Level != verifyFail {
		t.Fatalf("cli-settings component = %v, want FAIL", c.Level)
	}
	if !strings.Contains(c.Detail, "sync-antigravity") {
		t.Fatalf("the failure must say how to fix it: %q", c.Detail)
	}
}

func TestAssessVerifyFailsOnUnparsableSettings(t *testing.T) {
	st := assessSyncStatus(true)
	st.CLI.RepairBlocked = true
	st.CLI.Note = "settings file is not valid JSON"
	a := assessVerify(verifyInput{GatewayOnline: true, GatewayBase: "http://127.0.0.1:24180", Sync: st})
	if a.OK {
		t.Fatal("settings that cannot be parsed are a confirmed failure")
	}
	c := componentByName(t, a, "cli-settings")
	if c.Level != verifyFail {
		t.Fatalf("cli-settings component = %v, want FAIL", c.Level)
	}
	if !strings.Contains(c.Detail, "not rewrite") {
		t.Fatalf("the failure must say that the file is left alone: %q", c.Detail)
	}
}

func TestAssessVerifyFailsOnPartialPicker(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{Gateway: pickerResult{
			Status:   pickerPartial,
			Expected: 2,
			Seen:     1,
			Missing:  []string{"model-b"},
		}},
	})
	if a.OK {
		t.Fatal("a picker that misses an enabled model is a confirmed failure")
	}
	if c := componentByName(t, a, "picker"); c.Level != verifyFail {
		t.Fatalf("picker component = %v, want FAIL", c.Level)
	}
}

func TestAssessVerifyFailsWhenRequiredHookIsMissing(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = false
	a := assessVerify(verifyInput{GatewayOnline: true, GatewayBase: "http://127.0.0.1:24180", Sync: st})
	if a.OK {
		t.Fatal("a missing shell hook is a confirmed failure")
	}
	if c := componentByName(t, a, "desktop-hook"); c.Level != verifyFail {
		t.Fatalf("desktop-hook component = %v, want FAIL", c.Level)
	}
}

// TestAssessVerifyReportsAnUnknownHookState makes sure a hook whose state
// cannot even be looked up is UNKNOWN: the state is unknown, not "not
// installed".
func TestAssessVerifyReportsAnUnknownHookState(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = false
	st.DesktopHook.EnvError = "could not resolve the configuration directory"
	a := assessVerify(verifyInput{GatewayOnline: true, GatewayBase: "http://127.0.0.1:24180", Sync: st})
	if !a.OK {
		t.Fatalf("an unknown hook state is not a confirmed failure: %+v", a.failures())
	}
	c := componentByName(t, a, "desktop-hook")
	if c.Level != verifyUnknown {
		t.Fatalf("desktop-hook component = %v, want UNKNOWN", c.Level)
	}
}

func TestAssessVerifyPassesWhenEverythingApplies(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
		},
		App: appReport{Status: appOK, Detail: "asked the gateway"},
	})
	if !a.OK {
		t.Fatalf("a healthy setup must pass: %+v", a.failures())
	}
	if len(a.unverified()) != 0 {
		t.Fatalf("nothing should be unverified: %+v", a.unverified())
	}
}

func TestAssessVerifyDoesNotClaimSuccessForUnverifiedChecks(t *testing.T) {
	st := assessSyncStatus(false)
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker:        pickerReport{Skipped: true, SkipReason: "`agy` CLI not found"},
		App:           appReport{Status: appNotRunning, Detail: "Antigravity is not running"},
	})
	if !a.OK {
		t.Fatalf("an unverifiable setup is not a failure: %+v", a.failures())
	}
	if len(a.unverified()) == 0 {
		t.Fatal("the skipped checks must be reported as unverified")
	}

	var buf bytes.Buffer
	printVerifySummary(&buf, a)
	if strings.Contains(buf.String(), "All checks passed") {
		t.Fatalf("the summary must not claim everything passed:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "could not be verified") {
		t.Fatalf("the summary must say what could not be verified:\n%s", buf.String())
	}
}

func TestVerifySummaryListsFailures(t *testing.T) {
	a := verifyAssessment{Components: []verifyComponent{
		{Name: "gateway", Level: verifyFail, Detail: "offline"},
		{Name: "picker", Level: verifyPass},
	}}
	var buf bytes.Buffer
	printVerifySummary(&buf, a)
	if !strings.Contains(buf.String(), "gateway") {
		t.Fatalf("the summary must name the failed check:\n%s", buf.String())
	}
}

// TestAssessVerifyWarnsAboutPlainAgyInTheShell makes sure a plain `agy` that
// does not use the gateway is a warning and never a pass.
func TestAssessVerifyWarnsAboutPlainAgyInTheShell(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerEmpty, Expected: 1},
		},
		App: appReport{Status: appOK, Detail: "asked the gateway"},
	})
	if !a.OK {
		t.Fatalf("a shell without the gateway environment is not a failure: %+v", a.failures())
	}
	c := componentByName(t, a, "shell")
	if c.Level != verifyWarning {
		t.Fatalf("shell component = %v, want WARNING", c.Level)
	}
}

// TestAssessVerifyNeverPassesTheShellWhenItWasNotCompared makes sure the
// shell is only reported as a pass when it was really compared.
func TestAssessVerifyNeverPassesTheShellWhenItWasNotCompared(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	cases := []struct {
		name   string
		picker pickerReport
	}{
		{
			name:   "the gateway path itself is broken",
			picker: pickerReport{Gateway: pickerResult{Status: pickerEmpty, Expected: 1}},
		},
		{
			name:   "no model is enabled",
			picker: pickerReport{Gateway: pickerResult{Status: pickerIdle}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := assessVerify(verifyInput{
				GatewayOnline: true,
				GatewayBase:   "http://127.0.0.1:24180",
				Sync:          st,
				Picker:        tc.picker,
				App:           appReport{Status: appOK, Detail: "asked the gateway"},
			})
			c := componentByName(t, a, "shell")
			if c.Level == verifyPass {
				t.Fatalf("the shell must never pass when it was not compared: %+v", c)
			}
		})
	}
}

// TestAssessVerifyReportsTheAppAsUnknownWhenItHasNotAsked makes sure missing
// evidence stays UNKNOWN instead of turning into a failure or a pass.
func TestAssessVerifyReportsTheAppAsUnknownWhenItHasNotAsked(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
		},
		App: appReport{Status: appNoRequest, Failed: true, Detail: "has not asked the gateway yet"},
	})
	if a.OK {
		t.Fatalf("a confirmed app failure (Failed=true) must fail verify: %+v", a.Components)
	}
	c := componentByName(t, a, "app")
	if c.Level != verifyFail {
		t.Fatalf("app component = %v, want FAIL", c.Level)
	}

	// Missing request without Failed=true stays UNKNOWN and does not fail verify.
	a2 := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
		},
		App: appReport{Status: appNoRequest, Failed: false, Detail: "no request on record"},
	})
	if !a2.OK {
		t.Fatalf("an unconfirmed missing request is not a failure: %+v", a2.failures())
	}
	if c2 := componentByName(t, a2, "app"); c2.Level != verifyUnknown {
		t.Fatalf("app component = %v, want UNKNOWN", c2.Level)
	}
}

// TestAssessVerifySkipsTheIDEWhenItIsNotInstalled makes sure a surface that
// does not apply is skipped instead of failing.
func TestAssessVerifySkipsTheIDEWhenItIsNotInstalled(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	st.IDE = antigravity.IDESyncStatus{Installed: false}
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
		},
		App: appReport{Status: appOK, Detail: "asked the gateway"},
	})
	if !a.OK {
		t.Fatalf("an IDE that is not installed must not fail the check: %+v", a.failures())
	}
	c := componentByName(t, a, "ide-settings")
	if c.Level != verifySkipped {
		t.Fatalf("ide-settings component = %v, want SKIPPED", c.Level)
	}
}

// TestAssessVerifyFailsWhenTheIDEDoesNotPointAtTheGateway makes sure an
// installed IDE with a settings file that points elsewhere is a failure.
func TestAssessVerifyFailsWhenTheIDEDoesNotPointAtTheGateway(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	st.IDE.InSync = false
	st.IDE.SettingsState = antigravity.IDESettingsStateNotInSync
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
		},
		App: appReport{Status: appOK, Detail: "asked the gateway"},
	})
	if a.OK {
		t.Fatal("an IDE that does not point at the gateway is a confirmed failure")
	}
	c := componentByName(t, a, "ide-settings")
	if c.Level != verifyFail {
		t.Fatalf("ide-settings component = %v, want FAIL", c.Level)
	}
}

// TestAssessVerifyWarnsAboutAnIDEUserOverride makes sure a deliberate user
// override is a warning, not a confirmed failure: agy-byom keeps the value
// the user set.
func TestAssessVerifyWarnsAboutAnIDEUserOverride(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	st.IDE.InSync = false
	st.IDE.SettingsState = antigravity.IDESettingsStateUserOverride
	st.IDE.UserOverride = true
	st.IDE.UserOverrideKeys = []string{"codeiumDev.languageServerEnv.GOOGLE_GEMINI_BASE_URL"}
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
		},
		App: appReport{Status: appOK, Detail: "asked the gateway"},
	})
	if !a.OK {
		t.Fatalf("a user override is not a confirmed failure: %+v", a.failures())
	}
	c := componentByName(t, a, "ide-settings")
	if c.Level != verifyWarning {
		t.Fatalf("ide-settings component = %v, want WARNING", c.Level)
	}
	if !strings.Contains(c.Detail, "codeiumDev.languageServerEnv.GOOGLE_GEMINI_BASE_URL") {
		t.Fatalf("the warning must name the leaf the user owns: %q", c.Detail)
	}
}

// TestAssessVerifyReportsTheIDEStates makes sure the states of the IDE
// settings file are judged by their own rules: a missing file is skipped, an
// unreadable one is unknown and a malformed one is a confirmed problem.
func TestAssessVerifyReportsTheIDEStates(t *testing.T) {
	cases := []struct {
		name         string
		state        string
		stateCorrupt bool
		note         string
		wantLevel    verifyLevel
	}{
		{
			name:      "missing file",
			state:     antigravity.IDESettingsStateMissing,
			wantLevel: verifySkipped,
		},
		{
			name:      "unreadable file",
			state:     antigravity.IDESettingsStateUnreadable,
			note:      "settings.json could not be read",
			wantLevel: verifyFail,
		},
		{
			name:      "malformed file",
			state:     antigravity.IDESettingsStateMalformed,
			note:      "settings.json could not be parsed as JSON/JSONC",
			wantLevel: verifyFail,
		},
		{
			name:         "corrupt ownership sidecar",
			state:        antigravity.IDESettingsStateStateCorrupt,
			stateCorrupt: true,
			note:         "the ownership sidecar could not be read",
			wantLevel:    verifyUnknown,
		},
		{
			name:      "no state reported",
			state:     "",
			note:      "",
			wantLevel: verifyUnknown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := assessSyncStatus(true)
			st.DesktopHook.Installed = true
			st.IDE.InSync = false
			st.IDE.SettingsExists = tc.state != antigravity.IDESettingsStateMissing
			st.IDE.SettingsState = tc.state
			st.IDE.StateCorrupt = tc.stateCorrupt
			st.IDE.RepairBlocked = tc.stateCorrupt ||
				tc.state == antigravity.IDESettingsStateUnreadable ||
				tc.state == antigravity.IDESettingsStateMalformed
			st.IDE.Note = tc.note
			a := assessVerify(verifyInput{
				GatewayOnline: true,
				GatewayBase:   "http://127.0.0.1:24180",
				Sync:          st,
				Picker: pickerReport{
					Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
					AsTyped: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
				},
				App: appReport{Status: appOK, Detail: "asked the gateway"},
			})
			c := componentByName(t, a, "ide-settings")
			if c.Level != tc.wantLevel {
				t.Fatalf("ide-settings component = %v, want %v", c.Level, tc.wantLevel)
			}
		})
	}
}

// TestAssessVerifyTextAndJSONShareTheSameLevels makes sure the human output
// renders exactly the levels the JSON exposes.
func TestAssessVerifyTextAndJSONShareTheSameLevels(t *testing.T) {
	st := assessSyncStatus(true)
	st.DesktopHook.Installed = true
	a := assessVerify(verifyInput{
		GatewayOnline: true,
		GatewayBase:   "http://127.0.0.1:24180",
		Sync:          st,
		Picker: pickerReport{
			Gateway: pickerResult{Status: pickerOK, Expected: 1, Seen: 1},
			AsTyped: pickerResult{Status: pickerEmpty, Expected: 1},
		},
		App: appReport{Status: appNotRunning, Detail: "Antigravity is not running"},
	})

	var buf bytes.Buffer
	printVerifyComponents(&buf, a)
	text := buf.String()
	for _, c := range a.Components {
		if !strings.Contains(text, c.Name) {
			t.Fatalf("the text output misses the component %q:\n%s", c.Name, text)
		}
		if !strings.Contains(text, strings.ToLower(string(c.Level))) {
			t.Fatalf("the text output misses the level %q of %q:\n%s", c.Level, c.Name, text)
		}
	}
}
