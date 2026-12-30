package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeApp struct {
	now                 time.Time
	running             int // Find reports an instance for this many calls, then none (-1: forever)
	finds               int
	quitCalls           int
	quitErr             error
	strays              []int
	killed              []int
	launched            int
	launchEnv           []string
	launchErr           error
	catalogOK           bool
	catalogErr          bool
	earlyExits          int // this many launches die right away (single-instance hand-off)
	remaining           int // helper processes still closing; drops by one per poll
	launchedWithHelpers bool
}

func (f *fakeApp) host() restartHost {
	return restartHost{
		Find: func() ([]appInstance, error) {
			f.finds++
			if f.running < 0 || f.finds <= f.running {
				return []appInstance{{PID: 10, Exe: "/opt/Antigravity/antigravity", Args: []string{"--no-sandbox"}}}, nil
			}
			return nil, nil
		},
		Quit: func(appInstance) error { f.quitCalls++; return f.quitErr },
		Strays: func() []int {
			return f.strays
		},
		KillStray: func(pid int) error {
			f.killed = append(f.killed, pid)
			f.strays = nil
			return nil
		},
		Remaining: func() int {
			n := f.remaining
			if f.remaining > 0 {
				f.remaining--
			}
			return n
		},
		Launch: func(_ appInstance, env []string) (func() bool, error) {
			f.launched++
			f.launchEnv = env
			if f.remaining > 0 {
				f.launchedWithHelpers = true
			}
			if f.launchErr != nil {
				return nil, f.launchErr
			}
			died := f.launched <= f.earlyExits
			return func() bool { return died }, nil
		},
		WaitCatalog: func(time.Time, time.Duration) (appFetch, bool) {
			return appFetch{Status: 200, InjectedModels: 49}, f.catalogOK
		},
		Sleep: func(d time.Duration) { f.now = f.now.Add(d) },
		Now:   func() time.Time { return f.now },
	}
}

func opts(assume, interactive bool) restartOptions {
	return restartOptions{Assume: assume, Interactive: interactive, Base: "http://127.0.0.1:24180"}
}

func TestRestartNotRunning(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: 0}
	var out bytes.Buffer
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &out); got != restartNotRunning {
		t.Fatalf("got %v", got)
	}
	if f.quitCalls != 0 || f.launched != 0 {
		t.Fatal("must not quit or launch when Antigravity is not running")
	}
}

func TestRestartNeedsConsent(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: -1}
	var out bytes.Buffer
	if got := runRestart(f.host(), opts(false, false), strings.NewReader(""), &out); got != restartSkipped {
		t.Fatalf("non-interactive without --yes: got %v", got)
	}
	if f.quitCalls != 0 {
		t.Fatal("quit without consent")
	}
	for _, answer := range []string{"n\n", "no\n", "later\n"} {
		f2 := &fakeApp{now: time.Unix(1000, 0), running: -1}
		if got := runRestart(f2.host(), opts(false, true), strings.NewReader(answer), &bytes.Buffer{}); got != restartDeclined || f2.quitCalls != 0 {
			t.Fatalf("answer %q: got %v quit=%d", answer, got, f2.quitCalls)
		}
	}
}

func TestRestartHappyPath(t *testing.T) {
	for _, answer := range []string{"\n", "y\n", "YES\n"} {
		f := &fakeApp{now: time.Unix(1000, 0), running: 3, catalogOK: true}
		var out bytes.Buffer
		if got := runRestart(f.host(), opts(false, true), strings.NewReader(answer), &out); got != restartDone {
			t.Fatalf("answer %q: got %v\n%s", answer, got, out.String())
		}
		if f.quitCalls != 1 || f.launched != 1 {
			t.Fatalf("quit=%d launch=%d", f.quitCalls, f.launched)
		}
		if !strings.Contains(strings.Join(f.launchEnv, "\n"), "CLOUD_CODE_URL=http://127.0.0.1:24180") {
			t.Fatalf("relaunch env lacks the gateway URL: %v", f.launchEnv)
		}
		if !strings.Contains(out.String(), "49 BYOM entries") {
			t.Fatalf("missing confirmation:\n%s", out.String())
		}
	}
}

func TestRestartRefusesInsideAntigravityTerminal(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: -1}
	h := f.host()
	h.Ancestors = func() []int { return []int{500, 10, 1} } // 10 is the App
	var out bytes.Buffer
	if got := runRestart(h, opts(true, true), strings.NewReader(""), &out); got != restartSkipped || f.quitCalls != 0 {
		t.Fatalf("got %v quit=%d", got, f.quitCalls)
	}
	if !strings.Contains(out.String(), "outside Antigravity") {
		t.Fatalf("unhelpful message:\n%s", out.String())
	}
	h.Ancestors = func() []int { return []int{500, 400} }
	f2 := &fakeApp{now: time.Unix(1000, 0), running: 1, catalogOK: true}
	h2 := f2.host()
	h2.Ancestors = h.Ancestors
	if got := runRestart(h2, opts(true, true), strings.NewReader(""), &bytes.Buffer{}); got != restartDone {
		t.Fatalf("unrelated parents must not block: %v", got)
	}
}

func TestRestartEOFAtPromptIsNotConsent(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: -1}
	if got := runRestart(f.host(), opts(false, true), strings.NewReader(""), &bytes.Buffer{}); got != restartDeclined || f.quitCalls != 0 {
		t.Fatalf("EOF restarted the App: got %v quit=%d", got, f.quitCalls)
	}
}

func TestRestartAssumeSkipsPrompt(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: 1, catalogOK: true}
	if got := runRestart(f.host(), opts(true, false), strings.NewReader(""), &bytes.Buffer{}); got != restartDone {
		t.Fatalf("got %v", got)
	}
}

// multiApp is a fake Antigravity host with several independent instances.
type multiApp struct {
	now       time.Time
	insts     []appInstance
	findErr   error
	closed    []appInstance // the instances that are confirmed closed
	still     []appInstance // the instances that are still running
	waitErr   error
	launched  []appInstance
	launchErr map[int]error // a launch error per pid
	catalogOK bool
}

func (m *multiApp) host() restartHost {
	return restartHost{
		Find: func() ([]appInstance, error) {
			if m.findErr != nil {
				return nil, m.findErr
			}
			return m.insts, nil
		},
		Quit: func(appInstance) error { return nil },
		WaitClosed: func([]appInstance, time.Duration) ([]appInstance, []appInstance, error) {
			return m.closed, m.still, m.waitErr
		},
		Launch: func(inst appInstance, _ []string) (func() bool, error) {
			if err := m.launchErr[inst.PID]; err != nil {
				return nil, err
			}
			m.launched = append(m.launched, inst)
			return func() bool { return false }, nil
		},
		LaunchAll: true,
		WaitCatalog: func(time.Time, time.Duration) (appFetch, bool) {
			return appFetch{Status: 200, InjectedModels: 7}, m.catalogOK
		},
		Sleep: func(d time.Duration) { m.now = m.now.Add(d) },
		Now:   func() time.Time { return m.now },
	}
}

func TestRestartReopensEveryClosedInstance(t *testing.T) {
	first := appInstance{PID: 10, Exe: "/opt/Antigravity/antigravity", Args: []string{"--profile", "one"}}
	second := appInstance{PID: 20, Exe: "/opt/Antigravity/antigravity", Args: []string{"--profile", "two"}}
	m := &multiApp{now: time.Unix(1000, 0), insts: []appInstance{first, second},
		closed: []appInstance{first, second}, catalogOK: true}

	var out bytes.Buffer
	if got := runRestart(m.host(), opts(true, true), strings.NewReader(""), &out); got != restartDone {
		t.Fatalf("got %v\n%s", got, out.String())
	}
	if len(m.launched) != 2 {
		t.Fatalf("launched %d instances, want 2: %+v", len(m.launched), m.launched)
	}
	for i, want := range []appInstance{first, second} {
		if m.launched[i].PID != want.PID || m.launched[i].Exe != want.Exe {
			t.Fatalf("instance %d = %+v, want %+v", i, m.launched[i], want)
		}
		if strings.Join(m.launched[i].Args, " ") != strings.Join(want.Args, " ") {
			t.Fatalf("instance %d launched with %q, want %q", i, m.launched[i].Args, want.Args)
		}
	}
	if !strings.Contains(out.String(), "2 instances") {
		t.Fatalf("the number of reopened instances is not reported:\n%s", out.String())
	}
	// The catalog request is collective: it proves that the gateway answered,
	// not that every instance received the models.
	if !strings.Contains(out.String(), "not that every instance received the models") {
		t.Fatalf("the collective request is not qualified:\n%s", out.String())
	}
}

func TestRestartOneFailedLaunchDoesNotStopTheOthers(t *testing.T) {
	first := appInstance{PID: 10, Exe: "/opt/Antigravity/antigravity"}
	second := appInstance{PID: 20, Exe: "/opt/Antigravity/antigravity"}
	m := &multiApp{now: time.Unix(1000, 0), insts: []appInstance{first, second},
		closed: []appInstance{first, second}, catalogOK: true,
		launchErr: map[int]error{10: errors.New("no such file")}}

	var out bytes.Buffer
	if got := runRestart(m.host(), opts(true, true), strings.NewReader(""), &out); got != restartLaunchFailed {
		t.Fatalf("got %v\n%s", got, out.String())
	}
	if len(m.launched) != 1 || m.launched[0].PID != 20 {
		t.Fatalf("the second instance must still be reopened: %+v", m.launched)
	}
}

func TestRestartOnlyConfirmedClosedInstancesAreReopened(t *testing.T) {
	closed := appInstance{PID: 10, Exe: "/opt/Antigravity/antigravity"}
	alive := appInstance{PID: 20, Exe: "/opt/Antigravity/antigravity"}
	m := &multiApp{now: time.Unix(1000, 0), insts: []appInstance{closed, alive},
		closed: []appInstance{closed}, still: []appInstance{alive}, catalogOK: true}

	var out bytes.Buffer
	if got := runRestart(m.host(), opts(true, true), strings.NewReader(""), &out); got != restartDone {
		t.Fatalf("got %v\n%s", got, out.String())
	}
	if len(m.launched) != 1 || m.launched[0].PID != 10 {
		t.Fatalf("only the confirmed closed instance may be reopened: %+v", m.launched)
	}
	if !strings.Contains(out.String(), "pid 20 is still running") {
		t.Fatalf("the instance that is still running is not reported:\n%s", out.String())
	}
}

func TestRestartFindErrorIsNotNotRunning(t *testing.T) {
	m := &multiApp{now: time.Unix(1000, 0), findErr: errors.New("cannot read /proc")}

	var out bytes.Buffer
	res := runRestart(m.host(), opts(true, true), strings.NewReader(""), &out)
	if res != restartFindFailed {
		t.Fatalf("got %v\n%s", res, out.String())
	}
	if !res.failed() {
		t.Fatal("a failed listing must fail the command")
	}
	if strings.Contains(out.String(), "not running") {
		t.Fatalf("a failed listing must not be reported as 'not running':\n%s", out.String())
	}
	if len(m.launched) != 0 {
		t.Fatal("nothing may be launched when the state is unknown")
	}
}

func TestRestartSingleInstancePlatformsOpenOnlyOne(t *testing.T) {
	first := appInstance{PID: 10, Exe: "/opt/Antigravity/antigravity"}
	second := appInstance{PID: 20, Exe: "/opt/Antigravity/antigravity"}
	m := &multiApp{now: time.Unix(1000, 0), insts: []appInstance{first, second},
		closed: []appInstance{first, second}, catalogOK: true}
	h := m.host()
	h.LaunchAll = false // macOS and Windows run a single App

	if got := runRestart(h, opts(true, true), strings.NewReader(""), &bytes.Buffer{}); got != restartDone {
		t.Fatalf("got %v", got)
	}
	if len(m.launched) != 1 || m.launched[0].PID != 10 {
		t.Fatalf("only one instance may be reopened: %+v", m.launched)
	}
}

func TestRestartQuitNeverFinishesAndNeverLaunches(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: -1}
	var out bytes.Buffer
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &out); got != restartQuitFailed {
		t.Fatalf("got %v", got)
	}
	if f.launched != 0 {
		t.Fatal("launched a second copy while the first is still open")
	}
	if !strings.Contains(out.String(), "did not close in time") {
		t.Fatalf("unhelpful message:\n%s", out.String())
	}
}

func TestRestartQuitError(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: -1, quitErr: errors.New("operation not permitted")}
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &bytes.Buffer{}); got != restartQuitFailed || f.launched != 0 {
		t.Fatalf("got %v launched=%d", got, f.launched)
	}
}

func TestRestartClearsLeftoverLanguageServers(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: 1, strays: []int{77}, catalogOK: true}
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &bytes.Buffer{}); got != restartDone {
		t.Fatalf("got %v", got)
	}
	if len(f.killed) != 1 || f.killed[0] != 77 {
		t.Fatalf("stray not stopped: %v", f.killed)
	}
}

func TestRestartLaunchFailureAndUnconfirmed(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: 1, launchErr: errors.New("no such file")}
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &bytes.Buffer{}); got != restartLaunchFailed {
		t.Fatalf("got %v", got)
	}
	g := &fakeApp{now: time.Unix(1000, 0), running: 1, catalogOK: false}
	got := runRestart(g.host(), opts(true, true), strings.NewReader(""), &bytes.Buffer{})
	if got != restartUnchecked || got.failed() {
		t.Fatalf("unconfirmed catalog must warn, not fail: %v", got)
	}
}

func TestRestartWaitsForHelpersBeforeReopening(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: 1, remaining: 3, catalogOK: true}
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &bytes.Buffer{}); got != restartDone {
		t.Fatalf("got %v", got)
	}
	if f.launchedWithHelpers {
		t.Fatal("reopened while old helper processes were still closing")
	}
}

func TestRestartRetriesWhenTheReopenedAppExitsAtOnce(t *testing.T) {
	f := &fakeApp{now: time.Unix(1000, 0), running: 1, earlyExits: 1, catalogOK: true}
	var out bytes.Buffer
	if got := runRestart(f.host(), opts(true, true), strings.NewReader(""), &out); got != restartDone || f.launched != 2 {
		t.Fatalf("got %v launched=%d\n%s", got, f.launched, out.String())
	}
	if !strings.Contains(out.String(), "trying once more") {
		t.Fatalf("retry not reported:\n%s", out.String())
	}

	g := &fakeApp{now: time.Unix(1000, 0), running: 1, earlyExits: 2, catalogOK: true}
	o := opts(true, true)
	o.LaunchLog = "/tmp/x/antigravity-relaunch.log"
	out.Reset()
	got := runRestart(g.host(), o, strings.NewReader(""), &out)
	if got != restartLaunchFailed || g.launched != 2 {
		t.Fatalf("two early exits must fail fast: got %v launched=%d", got, g.launched)
	}
	for _, want := range []string{"closed right after reopening, twice", "Open it yourself", "/tmp/x/antigravity-relaunch.log"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestStatState(t *testing.T) {
	if got := statState("44651 (antigravity) Z 44576 1 2"); got != "Z" {
		t.Fatalf("got %q", got)
	}
	if got := statState("garbage"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestRootInstancesKeepsOnlyTheApp(t *testing.T) {
	procs := []rawProc{
		{PID: 100, PPID: 1, Exe: "/opt/A/antigravity", Args: []string{"--no-sandbox"}},
		{PID: 101, PPID: 100, Exe: "/opt/A/antigravity", Args: []string{"--type=zygote"}},
		{PID: 102, PPID: 100, Exe: "/opt/A/antigravity", Args: []string{"--type=renderer"}},
		{PID: 103, PPID: 100, Exe: "/opt/A/antigravity", Args: []string{"--import=file:///sidecar/register.js"}},
	}
	got := rootInstances(procs)
	if len(got) != 1 || got[0].PID != 100 || got[0].Args[0] != "--no-sandbox" {
		t.Fatalf("got %+v", got)
	}
	// A stand-alone helper whose parent is gone is still not an App.
	if got := rootInstances([]rawProc{{PID: 5, PPID: 1, Exe: "/x/antigravity", Args: []string{"--type=gpu-process"}}}); len(got) != 0 {
		t.Fatalf("helper treated as App: %+v", got)
	}
}

func TestStatPPIDWithParenthesesInName(t *testing.T) {
	if got := statParentPID("123 (anti) grav (ity) S 456 7 8"); got != 456 {
		t.Fatalf("got %d", got)
	}
}

func TestParseDarwinPS(t *testing.T) {
	out := ` 501     1 /Applications/Antigravity.app/Contents/MacOS/Antigravity
 502   501 /Applications/Antigravity.app/Contents/Frameworks/Antigravity Helper.app/Contents/MacOS/Antigravity Helper --type=gpu-process
 600     1 /Applications/Safari.app/Contents/MacOS/Safari
 700     1 /usr/bin/something
`
	procs := parseDarwinPS(out, 501)
	roots := rootInstances(procs)
	if len(procs) != 2 || len(roots) != 1 || roots[0].PID != 501 {
		t.Fatalf("procs=%+v roots=%+v", procs, roots)
	}
	if darwinBundle(roots[0].Exe) != "/Applications/Antigravity.app" {
		t.Fatalf("bundle %q", darwinBundle(roots[0].Exe))
	}
}

func TestParseWindowsProcs(t *testing.T) {
	one := `{"ProcessId":10,"ParentProcessId":4,"ExecutablePath":"C:\\Users\\a\\AppData\\Local\\Programs\\Antigravity\\Antigravity.exe","CommandLine":"\"C:\\x\\Antigravity.exe\""}`
	got, err := parseWindowsProcs([]byte(one))
	if err != nil || len(got) != 1 || got[0].PID != 10 {
		t.Fatalf("object: %v %+v", err, got)
	}
	many := `[` + one + `,{"ProcessId":11,"ParentProcessId":10,"ExecutablePath":"C:\\x\\Antigravity.exe","CommandLine":"Antigravity.exe --type=renderer"}]`
	got, err = parseWindowsProcs([]byte(many))
	if err != nil || len(got) != 2 {
		t.Fatalf("array: %v %+v", err, got)
	}
	if roots := rootInstances(got); len(roots) != 1 || roots[0].PID != 10 {
		t.Fatalf("roots %+v", roots)
	}
	if got, err := parseWindowsProcs([]byte("  \n")); err != nil || got != nil {
		t.Fatalf("empty: %v %+v", err, got)
	}
}

func TestRestartReturnsQuitFailedWhenOneInstanceCannotBeClosed(t *testing.T) {
	a := appInstance{PID: 10, Exe: "/opt/Antigravity/antigravity", Args: []string{"--a"}}
	b := appInstance{PID: 20, Exe: "/opt/Antigravity/antigravity", Args: []string{"--b"}}
	var launched []int
	h := restartHost{
		LaunchAll: true,
		Find:      func() ([]appInstance, error) { return []appInstance{a, b}, nil },
		Quit: func(i appInstance) error {
			if i.PID == b.PID {
				return errors.New("permission denied")
			}
			return nil
		},
		WaitClosed: func(insts []appInstance, _ time.Duration) ([]appInstance, []appInstance, error) {
			return insts, nil, nil
		},
		Launch: func(i appInstance, _ []string) (func() bool, error) {
			launched = append(launched, i.PID)
			return nil, nil
		},
		WaitCatalog: func(time.Time, time.Duration) (appFetch, bool) {
			return appFetch{InjectedModels: 1}, true
		},
		Sleep: func(time.Duration) {},
		Now:   time.Now,
	}
	var out strings.Builder
	res := runRestart(h, restartOptions{Assume: true}, strings.NewReader(""), &out)
	if res != restartQuitFailed {
		t.Fatalf("res = %v, want restartQuitFailed; out:\n%s", res, out.String())
	}
	if len(launched) != 1 || launched[0] != a.PID {
		t.Fatalf("launched = %v, want [%d]", launched, a.PID)
	}
}

func TestWaitClosedFallbackPreservesConfirmedClosedOnFindError(t *testing.T) {
	a := appInstance{PID: 10}
	b := appInstance{PID: 20}
	calls := 0
	h := restartHost{
		Find: func() ([]appInstance, error) {
			calls++
			if calls == 1 {
				return []appInstance{b}, nil // a closed, b still alive
			}
			return nil, errors.New("proc unavailable")
		},
		Sleep: func(time.Duration) {},
		Now:   time.Now,
	}
	closed, still, err := h.waitClosed([]appInstance{a, b}, time.Second)
	if err == nil {
		t.Fatal("expected find error")
	}
	if len(closed) != 1 || closed[0].PID != a.PID {
		t.Fatalf("closed = %+v, want [pid 10]", closed)
	}
	if len(still) != 1 || still[0].PID != b.PID {
		t.Fatalf("still = %+v, want [pid 20]", still)
	}
}

func TestWindowsCommandLineArgs(t *testing.T) {
	if got := windowsCommandLineArgs(`"C:\Program Files\Antigravity\Antigravity.exe"`); got != nil {
		t.Fatalf("expected nil args, got %#v", got)
	}
	got := windowsCommandLineArgs(`"C:\Program Files\Antigravity\Antigravity.exe" --user-data-dir="C:\a b\data" --type=renderer`)
	want := []string{"--user-data-dir=C:\\a b\\data", "--type=renderer"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
