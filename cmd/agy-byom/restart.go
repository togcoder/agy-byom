package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
)

// A running Antigravity App only reads the shell hook (CLOUD_CODE_URL) when it
// starts, so freshly synced models stay invisible until it is restarted.
// restart-antigravity quits it gracefully, reopens every instance that was
// closed and waits for proof that it asked the gateway for the catalog again.
// It never kills with SIGKILL and never restarts without consent.

// appInstance is the main process of a running Antigravity App or IDE.
type appInstance struct {
	PID  int
	Exe  string   // executable (macOS: inside the .app bundle)
	Args []string // original arguments, where the platform can read them
}

// rawProc is one process of the Antigravity family before the main process is
// picked out.
type rawProc struct {
	PID, PPID int
	Exe       string
	Args      []string
}

// rootInstances keeps the processes whose parent is not itself part of the
// Antigravity family: Electron spawns renderers, GPU and utility helpers (and
// a node sidecar) that all share the executable name, but only the root is the
// App. Helpers launched with --type= are never roots.
func rootInstances(procs []rawProc) []appInstance {
	in := make(map[int]bool, len(procs))
	for _, p := range procs {
		in[p.PID] = true
	}
	var out []appInstance
	for _, p := range procs {
		if in[p.PPID] || p.Exe == "" {
			continue
		}
		helper := false
		for _, a := range p.Args {
			if strings.HasPrefix(a, "--type=") {
				helper = true
				break
			}
		}
		if helper {
			continue
		}
		out = append(out, appInstance{PID: p.PID, Exe: p.Exe, Args: p.Args})
	}
	return out
}

type restartOptions struct {
	Assume      bool // --yes: do not ask
	Interactive bool // a person can answer a prompt
	Base        string
	Bundle      string
	QuitTimeout time.Duration
	WaitTimeout time.Duration
	LaunchLog   string // where the reopened App's output goes, for the error message
}

type restartHost struct {
	// Find lists the App instances that are running right now. An error means
	// the state is unknown: it is not "nothing is running".
	Find func() ([]appInstance, error)
	// Quit asks one instance to close, as politely as the platform allows.
	Quit func(appInstance) error
	// Ancestors returns the pids of this process's parents, where readable.
	Ancestors func() []int
	// Strays lists the processes of the closed instances that are still
	// running and hold the old environment.
	Strays func() []int
	// KillStray stops one of those processes.
	KillStray func(int) error
	// Remaining counts the captured processes of the closed instances that are
	// still alive. Electron lets only one copy run: a copy started while the
	// old one is still closing hands over to it and exits at once.
	Remaining func() int
	// Launch starts the App. The returned func reports whether that process
	// has already exited; nil means the platform cannot tell.
	Launch func(appInstance, []string) (func() bool, error)
	// LaunchAll reopens every instance that was closed, not only the first
	// one. Only Linux enables it: macOS and Windows run a single App.
	LaunchAll bool
	// WaitClosed waits until the given instances have stopped and reports
	// which of them are confirmed closed. A platform that can match a process
	// by identity implements it; when it is nil the caller falls back to
	// asking the platform for the running instances again.
	WaitClosed func(insts []appInstance, timeout time.Duration) (closed, still []appInstance, err error)
	// WaitCatalog waits until the App or IDE (not the CLI) asks the gateway for
	// models at or after since. ok=false means it could not be confirmed.
	WaitCatalog func(since time.Time, timeout time.Duration) (appFetch, bool)
	Sleep       func(time.Duration)
	Now         func() time.Time
}

type restartResult int

const (
	restartNotRunning restartResult = iota
	restartSkipped
	restartDeclined
	restartQuitFailed
	restartLaunchFailed
	restartDone      // reopened and the catalog request was seen
	restartUnchecked // reopened, catalog request not seen in time
	restartFindFailed
)

func (r restartResult) failed() bool {
	return r == restartQuitFailed || r == restartLaunchFailed || r == restartFindFailed
}

func runRestart(h restartHost, o restartOptions, in io.Reader, out io.Writer) restartResult {
	if o.QuitTimeout == 0 {
		o.QuitTimeout = 25 * time.Second
	}
	if o.WaitTimeout == 0 {
		o.WaitTimeout = 90 * time.Second
	}
	insts, err := h.Find()
	if err != nil {
		// A failed listing says nothing about whether Antigravity runs: it
		// must not be reported as "not running".
		fmt.Fprintf(out, "✗ could not list the running Antigravity processes: %v\n", err)
		return restartFindFailed
	}
	if len(insts) == 0 {
		fmt.Fprintln(out, "Antigravity is not running, so there is nothing to restart. Open it and your models will load.")
		return restartNotRunning
	}

	// Run from a terminal inside Antigravity, quitting it would kill this very
	// command halfway; the person has to use a terminal outside the App.
	if h.Ancestors != nil {
		inApp := map[int]bool{}
		for _, i := range insts {
			inApp[i.PID] = true
		}
		for _, pid := range h.Ancestors() {
			if inApp[pid] {
				fmt.Fprintln(out, "This command is running inside Antigravity's own terminal, so restarting would close it too. Open a terminal outside Antigravity and run `agy-byom restart-antigravity`.")
				return restartSkipped
			}
		}
	}

	if !o.Assume {
		if !o.Interactive {
			fmt.Fprintln(out, "Antigravity is running and must be restarted to load the BYOM models. Run `agy-byom restart-antigravity` in a terminal (or add --yes).")
			return restartSkipped
		}
		fmt.Fprint(out, "Antigravity is running and has to restart to load your models. Quit it and reopen it now? Unsaved editor changes are normally restored, but save first to be safe. [Y/n] ")
		line, rerr := bufio.NewReader(in).ReadString('\n')
		answer := strings.ToLower(strings.TrimSpace(line))
		// An answer that never arrived (EOF, closed stdin) is not a yes: only
		// an explicit Enter or "y" restarts the App.
		if rerr != nil && answer == "" {
			fmt.Fprintln(out, "\nNo answer, so Antigravity was left running. Run `agy-byom restart-antigravity` in a terminal (or add --yes).")
			return restartDeclined
		}
		switch answer {
		case "", "y", "yes":
		default:
			fmt.Fprintln(out, "Not restarted. Quit Antigravity completely and reopen it when you are ready.")
			return restartDeclined
		}
	}

	fmt.Fprintln(out, "==> Quitting Antigravity (a normal close, nothing is force-killed)...")
	// Every instance is asked to close: one that refuses must not keep the
	// others from being closed.
	var asked []appInstance
	quitFailed := 0
	for _, inst := range insts {
		if err := h.Quit(inst); err != nil {
			fmt.Fprintf(out, "! could not ask pid %d to quit: %v\n", inst.PID, err)
			quitFailed++
			continue
		}
		asked = append(asked, inst)
	}

	// Wait until the closed instances are really gone. Only the confirmed
	// closed ones are reopened: a process that is still alive must not get a
	// second copy, and one whose state is unknown must not be started at all.
	closed, still, err := h.waitClosed(asked, o.QuitTimeout)
	if err != nil {
		fmt.Fprintf(out, "✗ could not confirm that Antigravity closed: %v\n", err)
		return restartQuitFailed
	}
	if len(closed) == 0 {
		fmt.Fprintln(out, "✗ Antigravity did not close in time (it may be showing a save prompt). Close it yourself, then run `agy-byom restart-antigravity` again.")
		return restartQuitFailed
	}
	for _, inst := range still {
		fmt.Fprintf(out, "! pid %d is still running, so it is not reopened and keeps its old environment.\n", inst.PID)
	}

	// Language servers left behind keep the old environment; clear them out
	// so the reopened App starts a fresh one.
	if h.Strays != nil {
		for _, pid := range h.Strays() {
			if err := h.KillStray(pid); err != nil {
				fmt.Fprintf(out, "! could not stop leftover language_server pid %d: %v\n", pid, err)
			}
		}
		for i := 0; i < 20 && len(h.Strays()) > 0; i++ {
			h.Sleep(250 * time.Millisecond)
		}
		if n := len(h.Strays()); n > 0 {
			fmt.Fprintf(out, "✗ %d leftover language_server process(es) still run with the old environment. Quit them, then run this command again.\n", n)
			return restartQuitFailed
		}
	}

	if h.Remaining != nil {
		deadline := h.Now().Add(o.QuitTimeout)
		for h.Remaining() > 0 && h.Now().Before(deadline) {
			h.Sleep(250 * time.Millisecond)
		}
		if n := h.Remaining(); n > 0 {
			fmt.Fprintf(out, "! %d Antigravity helper process(es) are still closing; reopening anyway.\n", n)
		}
	}
	h.Sleep(time.Second) // let the old copy release its single-instance lock

	env := agyChildEnv(o.Base, o.Bundle)
	since := h.Now()
	fmt.Fprintln(out, "==> Reopening Antigravity...")
	// Every closed instance is reopened with its own executable and
	// arguments; one that fails must not keep the others closed.
	targets := closed
	if !h.LaunchAll && len(targets) > 1 {
		targets = targets[:1]
	}
	launchFailed := 0
	for _, inst := range targets {
		if err := h.launchInstance(inst, env, out, o, &since); err != nil {
			launchFailed++
		}
	}
	if launchFailed > 0 {
		fmt.Fprintf(out, "✗ %d Antigravity instance(s) could not be reopened.\n", launchFailed)
		return restartLaunchFailed
	}
	if quitFailed > 0 {
		fmt.Fprintf(out, "! %d Antigravity instance(s) could not be closed and were left alone.\n", quitFailed)
	}

	fmt.Fprintln(out, "==> Waiting for it to ask the gateway for models...")
	f, ok := h.WaitCatalog(since, o.WaitTimeout)
	if !ok {
		fmt.Fprintln(out, "! Antigravity was reopened, but a model request has not reached the gateway yet. Give it a minute, then run `agy-byom verify`.")
		if quitFailed > 0 {
			return restartQuitFailed
		}
		return restartUnchecked
	}
	if len(targets) > 1 {
		// The gateway records every request, so one of them proves that the
		// gateway answered - not that every instance received the models.
		fmt.Fprintf(out, "✓ Antigravity reopened (%d instances) and the gateway logged a model request (%d BYOM entries added). The request proves that the gateway answered, not that every instance received the models.\n", len(targets), f.InjectedModels)
		if quitFailed > 0 {
			return restartQuitFailed
		}
		return restartDone
	}
	fmt.Fprintf(out, "✓ Antigravity reopened and loaded the catalog from the gateway (%d BYOM entries added).\n", f.InjectedModels)
	if quitFailed > 0 {
		return restartQuitFailed
	}
	return restartDone
}

// launchInstance starts one App and waits long enough to notice that it
// exited right away: Electron lets only one copy run, so a copy started while
// the old one is still closing hands over to it and exits at once.
func (h restartHost) launchInstance(inst appInstance, env []string, out io.Writer, o restartOptions, since *time.Time) error {
	for attempt := 1; ; attempt++ {
		exited, err := h.Launch(inst, env)
		if err != nil {
			fmt.Fprintf(out, "✗ could not reopen Antigravity (pid %d): %v\n  Open it yourself from the launcher.\n", inst.PID, err)
			return err
		}
		if exited == nil {
			return nil
		}
		h.Sleep(5 * time.Second)
		if !exited() {
			return nil
		}
		if attempt == 2 {
			fmt.Fprintf(out, "✗ Antigravity (pid %d) closed right after reopening, twice. Open it yourself from the launcher; your models are already synced.\n", inst.PID)
			if o.LaunchLog != "" {
				fmt.Fprintf(out, "  Its output is in %s\n", o.LaunchLog)
			}
			return errors.New("the App closed right after reopening")
		}
		fmt.Fprintf(out, "! Antigravity (pid %d) closed right after reopening; trying once more...\n", inst.PID)
		h.Sleep(3 * time.Second)
		*since = h.Now()
	}
}

// waitClosed waits until the given instances have stopped and reports which of
// them are confirmed closed. It never treats a failed listing as "closed".
func (h restartHost) waitClosed(insts []appInstance, timeout time.Duration) (closed, still []appInstance, err error) {
	if len(insts) == 0 {
		return nil, nil, nil
	}
	if h.WaitClosed != nil {
		return h.WaitClosed(insts, timeout)
	}
	// The platform cannot match a process by identity, so the running
	// instances are asked for again until they are gone.
	deadline := h.Now().Add(timeout)
	pending := append([]appInstance(nil), insts...)
	for {
		running, ferr := h.Find()
		if ferr != nil {
			// The state is unknown for the remaining instances; preserve any
			// instances already confirmed closed.
			return closed, pending, ferr
		}
		alive := map[int]bool{}
		for _, r := range running {
			alive[r.PID] = true
		}
		var left []appInstance
		for _, inst := range pending {
			if alive[inst.PID] {
				left = append(left, inst)
			} else {
				closed = append(closed, inst)
			}
		}
		pending = left
		if len(pending) == 0 {
			return closed, nil, nil
		}
		if !h.Now().Before(deadline) {
			return closed, pending, nil
		}
		h.Sleep(500 * time.Millisecond)
	}
}

// waitForCatalogFetch polls the gateway's catalog log for an App or IDE
// request made after since.
func waitForCatalogFetch(base string) func(time.Time, time.Duration) (appFetch, bool) {
	return func(since time.Time, timeout time.Duration) (appFetch, bool) {
		deadline := time.Now().Add(timeout)
		for {
			if fetches, _, ok := fetchGatewayCatalogLog(base); ok {
				if f := newestFetch(fetches, since); f != nil && f.Status == http.StatusOK {
					return *f, true
				}
			}
			if time.Now().After(deadline) {
				return appFetch{}, false
			}
			time.Sleep(2 * time.Second)
		}
	}
}

func stdinIsTerminal() bool {
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	// /dev/null (NUL) is a character device too, but nobody can answer there.
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(st, null) {
		return false
	}
	return true
}

func cmdRestartAntigravity(args []string) error {
	fs := flag.NewFlagSet("restart-antigravity", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	yes := fs.Bool("yes", false, "Restart without asking")
	fs.BoolVar(yes, "y", false, "Shorthand for --yes")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	base := antigravity.EndpointBase(store.Get())
	client := &http.Client{Timeout: 3 * time.Second}
	resp, gerr := client.Get(base + "/healthz")
	if gerr == nil {
		resp.Body.Close()
	}
	if gerr != nil || resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the gateway is not running at %s; run `agy-byom fix` first", base)
	}

	logPath := ""
	if dir, err := config.DefaultConfigDir(); err == nil {
		logPath = filepath.Join(dir, "antigravity-relaunch.log")
	}
	h := platformRestartHost(base, logPath)
	h.WaitCatalog = waitForCatalogFetch(base)
	h.Sleep, h.Now = time.Sleep, time.Now
	res := runRestart(h, restartOptions{
		Assume:      *yes,
		Interactive: stdinIsTerminal(),
		Base:        base,
		Bundle:      existingCertBundle(store.Path()),
		LaunchLog:   logPath,
	}, os.Stdin, os.Stdout)
	if res.failed() {
		return errSilent
	}
	return nil
}

var errRestartUnsupported = errors.New("restarting Antigravity is not supported on this platform")
