package main

import (
	"fmt"
	"io"
	"runtime"
	"strings"

	"agy-byom/internal/antigravity"
)

// verifyLevel is the verdict of one check.
type verifyLevel string

const (
	verifyPass    verifyLevel = "PASS"
	verifyWarning verifyLevel = "WARNING"
	verifyFail    verifyLevel = "FAIL"
	verifySkipped verifyLevel = "SKIPPED"
	verifyUnknown verifyLevel = "UNKNOWN"
)

// verifyComponent is one check of `agy-byom verify`.
type verifyComponent struct {
	Name   string      `json:"name"`
	Level  verifyLevel `json:"level"`
	Detail string      `json:"detail,omitempty"`
}

// verifyAssessment is the verdict of every check. The JSON and the human
// output are both rendered from it, so they can never disagree.
type verifyAssessment struct {
	OK         bool              `json:"ok"`
	Components []verifyComponent `json:"components"`
}

// failures returns the components that confirmed a failure.
func (a verifyAssessment) failures() []verifyComponent {
	var out []verifyComponent
	for _, c := range a.Components {
		if c.Level == verifyFail {
			out = append(out, c)
		}
	}
	return out
}

// unverified returns the components that could not be checked at all, either
// because they do not apply or because there was not enough evidence.
func (a verifyAssessment) unverified() []verifyComponent {
	var out []verifyComponent
	for _, c := range a.Components {
		if c.Level == verifySkipped || c.Level == verifyUnknown {
			out = append(out, c)
		}
	}
	return out
}

// warnings returns the components that hold an advisory remark but are not a
// confirmed failure.
func (a verifyAssessment) warnings() []verifyComponent {
	var out []verifyComponent
	for _, c := range a.Components {
		if c.Level == verifyWarning {
			out = append(out, c)
		}
	}
	return out
}

// verifyInput holds everything the assessment needs. It is filled from the
// live gateway, the settings files and the fake-able probes, so the
// assessment itself stays a pure function.
type verifyInput struct {
	GatewayOnline bool
	GatewayBase   string
	Sync          antigravity.SyncStatus
	Picker        pickerReport
	App           appReport
}

// assessVerify turns the collected evidence into one verdict per component.
//
// Only a CONFIRMED failure makes the whole check fail. A check that does not
// apply, or that could not be answered, is reported as SKIPPED or UNKNOWN:
// it never turns into a failure, but it also never counts as a pass.
func assessVerify(in verifyInput) verifyAssessment {
	a := verifyAssessment{OK: true}
	add := func(name string, level verifyLevel, detail string) {
		a.Components = append(a.Components, verifyComponent{Name: name, Level: level, Detail: detail})
		if level == verifyFail {
			a.OK = false
		}
	}

	modelsEnabled := len(in.Sync.Snippet) > 0

	// 1. The gateway itself.
	if in.GatewayOnline {
		add("gateway", verifyPass, fmt.Sprintf("running at %s", in.GatewayBase))
	} else {
		add("gateway", verifyFail, fmt.Sprintf("offline at %s: start it with `agy-byom serve` or `agy-byom install`", in.GatewayBase))
	}

	// 2. The CLI settings file that feeds the Antigravity CLI picker.
	cli := in.Sync.CLI
	switch {
	case !modelsEnabled:
		add("cli-settings", verifySkipped, "no BYOM model is enabled")
	case cli.RepairBlocked:
		add("cli-settings", verifyFail, blockedSettingsDetail(cli))
	case len(cli.PendingKeys) > 0:
		add("cli-settings", verifyFail, fmt.Sprintf("%d model(s) are missing from %s: run `agy-byom sync-antigravity`", len(cli.PendingKeys), cli.SettingsPath))
	default:
		add("cli-settings", verifyPass, fmt.Sprintf("%d model(s) are in %s", len(cli.SyncedKeys), cli.SettingsPath))
	}

	// 3. The hub settings file that feeds the Antigravity IDE picker.
	hub := in.Sync.Hub
	switch {
	case !modelsEnabled:
		add("hub-settings", verifySkipped, "no BYOM model is enabled")
	case hub.RepairBlocked:
		add("hub-settings", verifyFail, blockedSettingsDetail(hub))
	case len(hub.PendingKeys) > 0:
		add("hub-settings", verifyFail, fmt.Sprintf("%d model(s) are missing from %s: run `agy-byom sync-antigravity`", len(hub.PendingKeys), hub.SettingsPath))
	default:
		add("hub-settings", verifyPass, fmt.Sprintf("%d model(s) are in %s", len(hub.SyncedKeys), hub.SettingsPath))
	}

	// 4. The shell hook that points Antigravity at the gateway.
	switch {
	case !in.Sync.HookRequired:
		add("desktop-hook", verifySkipped, hookSkipDetail(modelsEnabled))
	case in.Sync.DesktopHook.EnvError != "":
		// The hook cannot even be looked for, so its state is unknown.
		add("desktop-hook", verifyUnknown, "the state of the shell hook is unknown: "+in.Sync.DesktopHook.EnvError)
	case in.Sync.DesktopHook.Installed:
		add("desktop-hook", verifyPass, "installed ("+in.Sync.DesktopHook.EnvFile+")")
	default:
		add("desktop-hook", verifyFail, "the shell hook that points Antigravity at the gateway is missing: run `agy-byom install`")
	}

	// 5. The Antigravity IDE user settings.
	//
	// The IDE reports its own states (see antigravity.IDESyncStatus): a
	// deliberate user override is a warning, a file that exists but cannot
	// be read or parsed is a confirmed problem the user has to fix, and
	// only a broken ownership sidecar leaves the state unknown.
	ide := in.Sync.IDE
	switch {
	case !ide.Installed:
		add("ide-settings", verifySkipped, "the Antigravity IDE is not installed")
	case !modelsEnabled && !in.Sync.HookRequired:
		// Nothing is configured, so the IDE is not supposed to point at the
		// gateway: the sync removes its settings in that case.
		add("ide-settings", verifySkipped, "nothing is configured, so the IDE does not need to point at the gateway")
	case ide.SettingsState == antigravity.IDESettingsStateUserOverride || ide.UserOverride:
		// The user owns the value: agy-byom keeps it, and that is a
		// warning, never a failure.
		add("ide-settings", verifyWarning, "the IDE points somewhere else on purpose ("+ideOverrideDetail(ide)+"); agy-byom keeps your value")
	case ide.SettingsState == antigravity.IDESettingsStateMissing:
		add("ide-settings", verifySkipped, "the Antigravity IDE has no settings.json yet: run `agy-byom sync-antigravity` to point it at the gateway")
	case ide.SettingsState == antigravity.IDESettingsStateStateCorrupt || ide.StateCorrupt:
		// Only agy-byom's own record of the file is broken; the file itself
		// may well be fine, so we cannot say whether it is right.
		add("ide-settings", verifyUnknown, "agy-byom does not know what it owns in the IDE settings ("+ide.Note+"): it left the file untouched")
	case ide.SettingsState == antigravity.IDESettingsStateUnreadable,
		ide.SettingsState == antigravity.IDESettingsStateMalformed,
		ide.RepairBlocked:
		add("ide-settings", verifyFail, ideRepairDetail(ide))
	case ide.SettingsState == antigravity.IDESettingsStateInSync:
		add("ide-settings", verifyPass, "the IDE points at this gateway")
	case ide.SettingsState == "":
		add("ide-settings", verifyUnknown, "the state of the IDE settings was not reported")
	default:
		add("ide-settings", verifyFail, "the IDE settings do not point at this gateway: run `agy-byom sync-antigravity`")
	}

	// 5b. On Windows the user environment takes the role of the shell hook:
	// Antigravity started from the Start menu reads it, not the hook.
	if runtime.GOOS == "windows" {
		switch {
		case in.Sync.DesktopHook.UserEnvError != "":
			add("user-environment", verifyUnknown, "the state of the user environment is unknown: "+in.Sync.DesktopHook.UserEnvError)
		case in.Sync.DesktopHook.UserEnv:
			add("user-environment", verifyPass, "CLOUD_CODE_URL in the user environment points at the gateway, so Antigravity started from the Start menu uses it")
		default:
			add("user-environment", verifyWarning, "CLOUD_CODE_URL is not set to the gateway in the user environment, so Antigravity started from the Start menu skips it (run `agy-byom sync-antigravity`)")
		}
	}

	// 6. The model list `agy` itself shows.
	switch {
	case in.Picker.Skipped:
		add("picker", verifySkipped, in.Picker.SkipReason)
	case in.Picker.Gateway.Status == pickerIdle:
		add("picker", verifySkipped, "no BYOM model is enabled")
	case in.Picker.Gateway.Status == pickerOK:
		add("picker", verifyPass, fmt.Sprintf("agy lists all %d enabled model(s) through the gateway", in.Picker.Gateway.Expected))
	case in.Picker.Gateway.Status == pickerPartial:
		add("picker", verifyFail, fmt.Sprintf("agy lists %d of %d enabled model(s); not listed: %s", in.Picker.Gateway.Expected-len(in.Picker.Gateway.Missing), in.Picker.Gateway.Expected, strings.Join(in.Picker.Gateway.Missing, ", ")))
	case in.Picker.Gateway.Status == pickerEmpty:
		add("picker", verifyFail, "agy lists no BYOM model even with the gateway environment")
	default:
		detail := in.Picker.Gateway.Error
		if detail == "" {
			detail = "agy could not be run"
		}
		add("picker", verifyFail, detail)
	}

	// 7. The Antigravity App itself.
	//
	// The App cannot be asked for its model list from outside. What can be
	// checked is whether it asked the gateway at all: that is evidence, and
	// without it the verdict stays UNKNOWN instead of pretending to pass.
	switch {
	case !in.GatewayOnline:
		add("app", verifySkipped, "the gateway is offline, so the Antigravity App cannot be checked")
	case in.App.Status == appIdle:
		add("app", verifySkipped, "no BYOM model is enabled")
	case in.App.Failed:
		add("app", verifyFail, in.App.Detail)
	case in.App.Status == appNoRequest:
		// The App has not asked the gateway yet: that is missing evidence,
		// not a confirmed failure.
		add("app", verifyUnknown, appDetail(in.App, "the Antigravity App has not asked the gateway for models yet"))
	case in.App.Status == appNotRunning:
		add("app", verifyUnknown, appDetail(in.App, "Antigravity is not running, so there is no evidence about its model picker"))
	case in.App.Status == appOK && in.App.Detail != "":
		add("app", verifyPass, in.App.Detail)
	default:
		add("app", verifyUnknown, appDetail(in.App, "not enough evidence to tell whether the Antigravity App asked the gateway for models"))
	}

	// 8. The caller's own shell: advisory only, it never fails the check.
	//
	// The verdict comes from the run in the caller's own environment: that
	// run is the direct evidence about this shell. It is never reported as a
	// pass unless the plain `agy` really listed the BYOM models.
	switch {
	case in.Picker.Skipped:
		// Nothing could be compared, so there is nothing to say.
	case in.Picker.Gateway.Status == pickerIdle || in.Picker.AsTyped.Status == pickerIdle:
		add("shell", verifySkipped, "no BYOM model is enabled")
	case in.Picker.AsTyped.Status == pickerOK && in.Picker.AsTyped.Seen > 0:
		add("shell", verifyPass, "plain `agy` in this shell reaches the gateway")
	case in.Picker.AsTyped.Status == pickerEmpty:
		add("shell", verifyWarning, "plain `agy` in this shell lists no BYOM model: it does not use the gateway; start it with `agy-byom agy`")
	case in.Picker.AsTyped.Status == pickerPartial:
		add("shell", verifyWarning, "plain `agy` in this shell lists only some of the enabled models; start it with `agy-byom agy`")
	case in.Picker.AsTyped.Status == pickerError:
		add("shell", verifyWarning, "plain `agy` in this shell could not be run, so it did not get the gateway environment")
	default:
		add("shell", verifySkipped, "plain `agy` in this shell could not be compared")
	}

	return a
}

// appDetail returns the report's own explanation, or the given fallback when
// the report carries none.
func appDetail(r appReport, fallback string) string {
	if strings.TrimSpace(r.Detail) != "" {
		return r.Detail
	}
	return fallback
}

// hookSkipDetail explains why the shell hook does not apply.
func hookSkipDetail(modelsEnabled bool) string {
	if runtime.GOOS == "windows" && modelsEnabled {
		return "on Windows the user environment takes the role of the shell hook"
	}
	return "no BYOM model or orchestrator override needs the hook"
}

// ideOverrideDetail names the leaves the user owns in the IDE settings.
func ideOverrideDetail(ide antigravity.IDESyncStatus) string {
	if len(ide.UserOverrideKeys) > 0 {
		return strings.Join(ide.UserOverrideKeys, ", ")
	}
	if strings.TrimSpace(ide.Note) != "" {
		return ide.Note
	}
	return "the user set their own value"
}

// ideRepairDetail explains why the IDE settings file cannot be used: the
// file exists and is broken, and agy-byom will not rewrite it.
func ideRepairDetail(ide antigravity.IDESyncStatus) string {
	detail := "the IDE settings.json cannot be used"
	if strings.TrimSpace(ide.Note) != "" {
		detail += " (" + ide.Note + ")"
	}
	return detail + ": agy-byom will not rewrite this file automatically; fix or move it aside"
}

// blockedSettingsDetail explains why a settings file cannot be repaired
// automatically. The note carries the short cause (never the file content).
func blockedSettingsDetail(st antigravity.HubSyncStatus) string {
	cause := strings.TrimSpace(st.Note)
	if cause == "" {
		cause = "the file could not be read"
	}
	return fmt.Sprintf("%s: %s; agy-byom will not rewrite that file automatically, fix it by hand or move it aside, then run `agy-byom fix` again", st.SettingsPath, cause)
}

// printVerifyComponents renders the assessment for humans.
func printVerifyComponents(w io.Writer, a verifyAssessment) {
	for _, c := range a.Components {
		mark := map[verifyLevel]string{
			verifyPass:    "✓",
			verifyWarning: "!",
			verifyFail:    "✗",
			verifySkipped: "-",
			verifyUnknown: "?",
		}[c.Level]
		line := fmt.Sprintf("%s %-14s %s", mark, c.Name, strings.ToLower(string(c.Level)))
		if c.Detail != "" {
			line += ": " + c.Detail
		}
		fmt.Fprintln(w, line)
	}
}

// printVerifySummary closes the report. It never claims that everything passed
// while a component could not be verified.
func printVerifySummary(w io.Writer, a verifyAssessment) {
	failures := a.failures()
	unverified := a.unverified()
	switch {
	case len(failures) > 0:
		fmt.Fprintf(w, "\n%d check(s) failed: %s\n", len(failures), strings.Join(componentNames(failures), ", "))
		if len(unverified) > 0 {
			fmt.Fprintf(w, "%d check(s) could not be verified: %s\n", len(unverified), strings.Join(componentNames(unverified), ", "))
		}
	case len(unverified) > 0:
		fmt.Fprintf(w, "\nNo confirmed failure, but %d check(s) could not be verified: %s\n", len(unverified), strings.Join(componentNames(unverified), ", "))
	case len(a.warnings()) > 0:
		fmt.Fprintf(w, "\nAll checks passed, but %d check(s) warned: %s\n", len(a.warnings()), strings.Join(componentNames(a.warnings()), ", "))
	default:
		fmt.Fprintln(w, "\nAll checks passed.")
	}
}

// componentNames lists the names of the given components.
func componentNames(components []verifyComponent) []string {
	names := make([]string, 0, len(components))
	for _, c := range components {
		names = append(names, c.Name)
	}
	return names
}
