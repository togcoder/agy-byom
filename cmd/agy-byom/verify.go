package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
)

// pickerStatus is the outcome of listing models through one agy environment.
type pickerStatus int

const (
	pickerOK      pickerStatus = iota // every enabled model is listed
	pickerPartial                     // some are listed, some are not found by name
	pickerEmpty                       // agy lists no BYOM model at all
	pickerIdle                        // no BYOM model is enabled, so nothing is expected
	pickerError                       // agy could not be run
)

func (s pickerStatus) String() string {
	switch s {
	case pickerOK:
		return "ok"
	case pickerPartial:
		return "partial"
	case pickerEmpty:
		return "empty"
	case pickerIdle:
		return "idle"
	default:
		return "error"
	}
}

func (s pickerStatus) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

type agyModelRow struct {
	ID    string
	Label string
}

type pickerResult struct {
	Status   pickerStatus `json:"status"`
	Expected int          `json:"expected"`
	Seen     int          `json:"seen"`
	Missing  []string     `json:"missing,omitempty"`
	Error    string       `json:"error,omitempty"`
}

// pickerReport compares what `agy models` lists through the gateway
// environment (what `agy-byom agy` and the desktop hook provide) with what it
// lists in the caller's own shell (what a plain `agy` gets).
type pickerReport struct {
	Agy        string       `json:"agy,omitempty"`
	AgyVersion string       `json:"agyVersion,omitempty"`
	Skipped    bool         `json:"skipped,omitempty"`
	SkipReason string       `json:"skipReason,omitempty"`
	Gateway    pickerResult `json:"viaGatewayEnv"`
	AsTyped    pickerResult `json:"asTypedInThisShell"`
}

// Failed reports whether agy cannot show the user's BYOM models even with the
// full gateway environment, i.e. the problem is not just the caller's shell.
func (r pickerReport) Failed() bool {
	if r.Skipped {
		return false
	}
	return r.Gateway.Status == pickerEmpty || r.Gateway.Status == pickerError
}

// PlainAgyGap reports that agy works through the gateway but a plain `agy`
// typed in this shell would not see the BYOM models.
func (r pickerReport) PlainAgyGap() bool {
	if r.Skipped || r.Gateway.Status != pickerOK {
		return false
	}
	return r.AsTyped.Status == pickerEmpty || r.AsTyped.Status == pickerError
}

// Hint names the most likely next step, or "" when nothing needs attention.
func (r pickerReport) Hint() string {
	if r.Skipped {
		return ""
	}
	switch r.Gateway.Status {
	case pickerError:
		return "agy could not be run: " + r.Gateway.Error
	case pickerEmpty:
		return "agy lists no BYOM model even with the gateway environment. Run `agy-byom sync-antigravity`, make sure the gateway is running, and check `agy-byom doctor` for pending keys. If agy was updated recently, update agy-byom too (`agy-byom update`)."
	case pickerPartial:
		return "agy lists the gateway's models but not these enabled ones: " + strings.Join(r.Gateway.Missing, ", ") + ". They may carry a different label, or sync is pending (`agy-byom sync-antigravity`)."
	}
	if (r.AsTyped.Status == pickerEmpty || r.AsTyped.Status == pickerError) && r.Gateway.Status == pickerOK {
		return `agy works through the gateway, but plain ` + "`agy`" + ` in this shell does not receive the gateway environment. Start it with ` + "`agy-byom agy`" + `, or export CLOUD_CODE_URL, GOOGLE_GEMINI_BASE_URL, AICODE_ENDPOINT_URL and GOOGLE_API_KEY="agy-byom-local" (see docs/FAQ.md).`
	}
	return ""
}

// parseAgyModels reads `agy models` output: one tab-separated "id<TAB>label"
// per model. Lines without a tab (progress text) are ignored.
func parseAgyModels(out string) []agyModelRow {
	var rows []agyModelRow
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		id, label, ok := strings.Cut(line, "\t")
		id = strings.TrimSpace(id)
		if !ok || id == "" {
			continue
		}
		rows = append(rows, agyModelRow{ID: id, Label: strings.TrimSpace(label)})
	}
	return rows
}

// pickerKey folds a model ID or alias into the form agy lists it in:
// lower case, with anything outside [a-z0-9.] collapsed into single dashes.
func pickerKey(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "models/")) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// pickerEffortSuffixes are the effort variants the gateway appends to a
// catalog key (see internal/server/cloudcode.go).
var pickerEffortSuffixes = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

// expectedPickerModel is one model the user expects to see in the picker.
type expectedPickerModel struct {
	// Key is the catalog key the model is listed under.
	Key string
	// AltKey is the other form the same model may be listed under: the
	// provider-qualified key the catalog uses when an alias collides with
	// another model or with an effort variant.
	AltKey string
	// AliasKey is the normalized alias (or model ID) of the model.
	AliasKey string
	// Label is the name of the model, used in the messages.
	Label string
}

// pickerAlias returns the name the catalog lists a model under.
func pickerAlias(m config.ModelConfig) string {
	if m.Alias != "" {
		return m.Alias
	}
	return strings.ToLower(m.ID)
}

// expectedPickerModels lists the models the user expects to see: enabled, in
// an enabled provider, and not hidden.
//
// The keys mirror the catalog the gateway publishes (see
// internal/server/cloudcode.go): the first model with an alias keeps it, and
// a model whose alias is already taken - by another model or by the effort
// variant of an earlier one - is listed under its provider-qualified id
// instead.
func expectedPickerModels(cfg config.Config) []expectedPickerModel {
	var out []expectedPickerModel
	used := map[string]bool{}
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled || m.Hidden {
				continue
			}
			alias := pickerAlias(m)
			if strings.TrimSpace(alias) == "" {
				continue
			}
			levels := pickerThinkingLevels(m)
			variants := m.Reasoning && len(levels) > 1
			base := alias
			alt := p.ID + "/" + strings.ToLower(m.ID)
			if !pickerKeyAvailable(used, base, levels, variants) {
				// The alias belongs to another model (or to the effort
				// variant of one), so the catalog lists this model under
				// its provider-qualified id.
				base = alt
				for !pickerKeyAvailable(used, base, levels, variants) {
					base += "-"
				}
				alt = ""
			}
			reservePickerKeys(used, base, levels, variants)
			out = append(out, expectedPickerModel{
				Key:      pickerKey(base),
				AltKey:   pickerKey(alt),
				AliasKey: pickerKey(alias),
				Label:    alias,
			})
		}
	}
	return out
}

// pickerThinkingLevels mirrors the effort levels the catalog publishes for a
// model (see pickDisplayThinkingLevels in internal/server/cloudcode.go).
// The order and the fallbacks must stay the same, because the catalog
// reserves one catalog key per level.
func pickerThinkingLevels(m config.ModelConfig) []string {
	if !m.Reasoning || strings.EqualFold(m.Thinking.Mode, "off") {
		return nil
	}
	if len(m.Thinking.Efforts) == 0 {
		return []string{"low", "high"}
	}
	supported := map[string]bool{}
	for _, e := range m.Thinking.Efforts {
		supported[strings.ToLower(strings.TrimSpace(e))] = true
	}
	var out []string
	for _, suffix := range pickerEffortSuffixes {
		if suffix == "minimal" && !supported["off"] {
			continue
		}
		if supported[suffix] {
			out = append(out, suffix)
		}
	}
	if len(out) == 0 {
		return []string{"high"}
	}
	return out
}

// pickerKeyAvailable mirrors the catalog's key reservation: a catalog key is
// taken when the key itself or one of its effort variants is already used.
func pickerKeyAvailable(used map[string]bool, base string, levels []string, variants bool) bool {
	if used[base] {
		return false
	}
	if variants {
		for _, lvl := range levels {
			if used[base+"-"+lvl] {
				return false
			}
		}
	}
	return true
}

// reservePickerKeys records the catalog keys a model occupies.
func reservePickerKeys(used map[string]bool, base string, levels []string, variants bool) {
	used[base] = true
	if variants {
		for _, lvl := range levels {
			used[base+"-"+lvl] = true
		}
	}
}

// pickerRowKey folds a picker row id into the same form the expected keys
// use.
func pickerRowKey(id string) string {
	return pickerKey(strings.TrimPrefix(strings.TrimSpace(id), "byom/"))
}

// stripPickerEffort removes a terminal effort variant from a folded key.
func stripPickerEffort(key string) string {
	for _, suffix := range pickerEffortSuffixes {
		if strings.HasSuffix(key, "-"+suffix) {
			return strings.TrimSuffix(key, "-"+suffix)
		}
	}
	return key
}

// rowMatches reports whether a picker row shows the expected model.
//
// Only the exact catalog key counts, optionally with one of the documented
// effort variants appended. A model whose name merely starts or ends with
// the expected name ("model-a" against "model-a-pro") is a different model
// and must not satisfy the check.
func rowMatches(rowID string, want expectedPickerModel, allowAlt, stripEffort bool) bool {
	key := pickerRowKey(rowID)
	if key == "" {
		return false
	}
	if stripEffort {
		key = stripPickerEffort(key)
	}
	if key == want.Key {
		return true
	}
	if allowAlt && want.AltKey != "" && key == want.AltKey {
		return true
	}
	return false
}

// evaluatePicker decides how well agy's model list covers the enabled models.
func evaluatePicker(cfg config.Config, rows []agyModelRow) pickerResult {
	expected := expectedPickerModels(cfg)
	res := pickerResult{Expected: len(expected)}
	var byom []agyModelRow
	for _, r := range rows {
		if strings.HasPrefix(r.ID, "byom/") {
			byom = append(byom, r)
		}
	}
	res.Seen = len(byom)
	if len(expected) == 0 {
		res.Status = pickerIdle
		return res
	}

	// Every model is matched against the rows that are still free. The
	// passes matter: the exact catalog key wins over the alternative form,
	// and a model that owns an effort suffix ("model-low") must not lose its
	// row to the base model ("model") when the rows come in another order.
	matched := make([]bool, len(byom))
	found := make([]bool, len(expected))
	passes := []struct {
		allowAlt    bool
		stripEffort bool
	}{
		{false, false}, // the exact catalog key
		{false, true},  // the same key with one effort variant
		{true, false},  // the provider-qualified key
		{true, true},   // the provider-qualified key with one effort variant
	}
	for _, pass := range passes {
		for i, want := range expected {
			if found[i] {
				continue
			}
			for j, r := range byom {
				if matched[j] {
					continue
				}
				if rowMatches(r.ID, want, pass.allowAlt, pass.stripEffort) {
					matched[j] = true
					found[i] = true
					break
				}
			}
		}
	}
	for i, want := range expected {
		if found[i] {
			continue
		}
		// Report the key the catalog really uses for this model: the plain
		// alias when the model owns it, the provider-qualified key when the
		// alias belongs to another model. Naming the alias of a model that
		// is listed under a qualified key would point at the wrong model.
		name := want.Key
		if name == "" {
			name = want.AliasKey
		}
		res.Missing = append(res.Missing, name)
	}
	switch {
	case len(byom) == 0:
		res.Status = pickerEmpty
		res.Missing = nil // everything is missing; the status already says so
	case len(res.Missing) > 0:
		res.Status = pickerPartial
	default:
		res.Status = pickerOK
	}
	return res
}

// defaultPickerDeps supplies the real agy lookup and runner. Tests replace it
// so doctor and verify never execute the developer's own agy binary.
var defaultPickerDeps = func() pickerDeps { return pickerDeps{} }

type pickerDeps struct {
	lookPath func(string) (string, error)
	run      func(ctx context.Context, bin string, args []string, env []string) (string, error)
	environ  func() []string
}

func (d pickerDeps) withDefaults() pickerDeps {
	if d.lookPath == nil {
		d.lookPath = lookPathAgy
	}
	if d.environ == nil {
		d.environ = os.Environ
	}
	if d.run == nil {
		d.run = func(ctx context.Context, bin string, args []string, env []string) (string, error) {
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Env = env
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				msg := strings.TrimSpace(stderr.String())
				if msg == "" {
					msg = err.Error()
				}
				return string(out), fmt.Errorf("%s", firstLine(msg))
			}
			return string(out), nil
		}
	}
	return d
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

const pickerProbeTimeout = 25 * time.Second

// probeAgyPicker runs `agy models` twice, concurrently: with the gateway
// environment and with the caller's own environment. It reads state only and
// never starts an agent turn, so it costs no tokens.
func probeAgyPicker(ctx context.Context, cfg config.Config, base, bundlePath string, deps pickerDeps) pickerReport {
	deps = deps.withDefaults()
	bin, err := deps.lookPath("agy")
	if err != nil {
		return pickerReport{Skipped: true, SkipReason: "`agy` CLI not found in PATH or ~/.gemini/bin (App-only install)"}
	}
	rep := pickerReport{Agy: bin}
	ctx, cancel := context.WithTimeout(ctx, pickerProbeTimeout)
	defer cancel()

	if out, err := deps.run(ctx, bin, []string{"--version"}, deps.environ()); err == nil {
		rep.AgyVersion = firstLine(out)
	}

	list := func(env []string) pickerResult {
		out, err := deps.run(ctx, bin, []string{"models"}, env)
		if err != nil {
			return pickerResult{Status: pickerError, Expected: len(expectedPickerModels(cfg)), Error: err.Error()}
		}
		return evaluatePicker(cfg, parseAgyModels(out))
	}
	gatewayEnv := append(deps.environ(), agyChildEnv(base, bundlePath)...)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); rep.Gateway = list(gatewayEnv) }()
	go func() { defer wg.Done(); rep.AsTyped = list(deps.environ()) }()
	wg.Wait()
	return rep
}

// existingCertBundle returns the local CA bundle path only if it already
// exists; verifying must not create files.
func existingCertBundle(vaultPath string) string {
	p := doctorTrustStoreBundlePath(vaultPath)
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return ""
}

// pickerResultLine renders one picker result.
//
// failMark is the mark used when the result is a confirmed failure. The line
// for the caller's own shell uses the warning mark instead: a shell without
// the gateway environment is advisory, never a failure.
func pickerResultLine(label string, r pickerResult, failMark string) string {
	switch r.Status {
	case pickerOK:
		return fmt.Sprintf("  ✓ %s: %d BYOM entries listed, all %d enabled models found", label, r.Seen, r.Expected)
	case pickerPartial:
		return fmt.Sprintf("  %s %s: %d BYOM entries listed, %d of %d enabled models not found by name", failMark, label, r.Seen, len(r.Missing), r.Expected)
	case pickerEmpty:
		return fmt.Sprintf("  %s %s: no BYOM models listed (%d enabled)", failMark, label, r.Expected)
	case pickerIdle:
		return fmt.Sprintf("  - %s: no BYOM model is enabled, nothing to list", label)
	default:
		return fmt.Sprintf("  %s %s: agy failed: %s", failMark, label, r.Error)
	}
}

func printPickerReport(w io.Writer, r pickerReport) {
	if r.Skipped {
		fmt.Fprintf(w, "[Picker (agy CLI)] - skipped: %s\n", r.SkipReason)
		return
	}
	ver := r.AgyVersion
	if ver == "" {
		ver = r.Agy
	}
	fmt.Fprintf(w, "[Picker (agy CLI)] %s\n", ver)
	fmt.Fprintln(w, pickerResultLine("through the gateway environment", r.Gateway, "✗"))
	fmt.Fprintln(w, pickerResultLine("as typed in this shell        ", r.AsTyped, "!"))
	if h := r.Hint(); h != "" {
		fmt.Fprintf(w, "  → %s\n", h)
	}
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON")
	if stop, err := parseDiagnosticFlags(fs, args); stop {
		if errors.Is(err, flag.ErrHelp) {
			// The user asked for the help: print it and stop, like the
			// flag package did with flag.ExitOnError.
			printFlagSetUsage(fs)
			return nil
		}
		// A parse error is one failure: under --json exactly one JSON
		// error object, in human mode the plain message.
		return diagnosticFlagError(hasJSONFlag(args), "verify", err)
	}

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		// Under --json a failure is exactly one JSON error object; in
		// human mode it is the plain message.
		return updateCLIError(*jsonOut, err)
	}
	cfg := store.Get()
	base := antigravity.EndpointBase(cfg)
	st := antigravity.GetSyncStatus(cfg)

	gatewayOnline := false
	client := &http.Client{Timeout: 3 * time.Second}
	if resp, err := client.Get(base + "/healthz"); err == nil {
		resp.Body.Close()
		gatewayOnline = resp.StatusCode == http.StatusOK
	}

	var rep pickerReport
	if gatewayOnline {
		rep = probeAgyPicker(context.Background(), cfg, base, existingCertBundle(store.Path()), defaultPickerDeps())
	} else {
		rep = pickerReport{Skipped: true, SkipReason: "gateway is offline"}
	}
	pending := len(st.PendingKeys) + len(st.Hub.PendingKeys)
	var app appReport
	if gatewayOnline {
		app = evaluateApp(appInputFn(base, len(expectedPickerModels(cfg))), time.Now())
	} else {
		// The zero value of appReport means "the App asked the gateway and
		// got the models"; it must never leak into the report of a gateway
		// that is not even running.
		app = appReport{Status: appUnknown, Detail: "the gateway is offline, so the Antigravity App could not be checked"}
	}

	// One assessment drives both outputs, so the JSON and the text can never
	// tell the user different things.
	assessment := assessVerify(verifyInput{
		GatewayOnline: gatewayOnline,
		GatewayBase:   base,
		Sync:          st,
		Picker:        rep,
		App:           app,
	})
	ok := assessment.OK

	if *jsonOut {
		out := map[string]any{
			"ok":            ok,
			"gatewayOnline": gatewayOnline,
			"endpoint":      base,
			"pendingKeys":   pending,
			"desktopHook":   st.DesktopHook.Installed,
			"userEnv":       st.DesktopHook.UserEnv,
			"picker":        rep,
			"app":           app,
			"components":    assessment.Components,
			"hint":          rep.Hint(),
		}
		// A hook or a user environment whose state could not be looked up
		// is unknown, not "not installed": say so instead of letting the
		// boolean read like a verdict.
		if st.DesktopHook.EnvError != "" {
			out["desktopHookError"] = st.DesktopHook.EnvError
		}
		if st.DesktopHook.UserEnvError != "" {
			out["userEnvError"] = st.DesktopHook.UserEnvError
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println("agy-byom verify — will my models show up?")
		fmt.Println("=========================================")
		printVerifyComponents(os.Stdout, assessment)
		if gatewayOnline {
			printAppReport(os.Stdout, app, time.Now())
		}
		printPickerReport(os.Stdout, rep)
		fmt.Println("The App's picker itself cannot be read from outside; the lines above are the chain that fills it. If they all pass and it is still empty, quit Antigravity completely and reopen it.")
		printVerifySummary(os.Stdout, assessment)
	}
	if !ok {
		if !*jsonOut {
			fmt.Println("\nTry `agy-byom fix` to repair what is safe to repair. If it still fails, `agy-byom report` prepares a redacted report you can send (nothing is sent automatically).")
		}
		return errSilent
	}
	return nil
}
