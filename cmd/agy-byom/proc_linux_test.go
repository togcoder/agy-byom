//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// procFixture builds a fake /proc tree in a temporary directory. The tests
// never read the real /proc and never signal a real process.
type procFixture struct {
	t    *testing.T
	root string
}

func newProcFixture(t *testing.T) *procFixture {
	t.Helper()
	return &procFixture{t: t, root: t.TempDir()}
}

// fs returns a reader for the fixture tree.
func (f *procFixture) fs(uid int) procReader {
	f.t.Helper()
	return procReader{root: f.root, uid: uid}
}

// add writes one process into the fixture tree.
func (f *procFixture) add(pid, ppid int, comm, exe string, args []string, uid int, state string, start uint64) {
	f.t.Helper()
	dir := filepath.Join(f.root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatalf("mkdir %s: %v", dir, err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			f.t.Fatalf("write %s/%s: %v", dir, name, err)
		}
	}
	write("comm", comm+"\n")
	write("stat", statLine(pid, comm, state, ppid, start))
	write("cmdline", strings.Join(args, "\x00")+"\x00")
	write("status", fmt.Sprintf("Name:\t%s\nUid:\t%d\t%d\t%d\t%d\n", comm, uid, uid, uid, uid))
	if exe != "" {
		link := filepath.Join(dir, "exe")
		// A process that is written twice (the same pid with a new identity)
		// must not keep the old link.
		_ = os.Remove(link)
		if err := os.Symlink(exe, link); err != nil {
			f.t.Fatalf("symlink exe of %d: %v", pid, err)
		}
	}
}

// remove deletes a process from the fixture tree, like a process that exited.
func (f *procFixture) remove(pid int) {
	f.t.Helper()
	if err := os.RemoveAll(filepath.Join(f.root, strconv.Itoa(pid))); err != nil {
		f.t.Fatalf("remove %d: %v", pid, err)
	}
}

// boot writes a /proc/stat file with the boot time.
func (f *procFixture) boot(sec int64) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, "stat"), []byte(fmt.Sprintf("cpu  1 2 3\nbtime %d\n", sec)), 0o644); err != nil {
		f.t.Fatalf("write stat: %v", err)
	}
}

// statLine renders a /proc/<pid>/stat line: the command name sits in
// parentheses and may contain spaces, so the fields are counted after the
// last ")".
func statLine(pid int, comm, state string, ppid int, start uint64) string {
	fields := []string{state, strconv.Itoa(ppid), strconv.Itoa(ppid)}
	for len(fields) < 19 {
		fields = append(fields, "0")
	}
	fields = append(fields, strconv.FormatUint(start, 10))
	return fmt.Sprintf("%d (%s) %s", pid, comm, strings.Join(fields, " "))
}

// fakeHandle records the signals a test would have sent. No real process is
// ever touched.
type fakeHandle struct {
	signals  []os.Signal
	released bool
	fail     error
}

func (h *fakeHandle) Signal(sig os.Signal) error {
	h.signals = append(h.signals, sig)
	return h.fail
}

func (h *fakeHandle) Release() error {
	h.released = true
	return nil
}

const testUID = 1000

// appServerArgs are the arguments the Antigravity App gives its language
// server.
func appServerArgs() []string {
	return []string{
		"/opt/Antigravity/resources/bin/language_server",
		"--standalone",
		"--override_ide_name", "antigravity",
		"--subclient_type", "hub",
		"--override_ide_version", "2.38.0",
	}
}

func TestProcReaderListsProcesses(t *testing.T) {
	f := newProcFixture(t)
	f.add(100, 1, "antigravity", "/opt/Antigravity/antigravity", []string{"/opt/Antigravity/antigravity", "--no-sandbox"}, testUID, "S", 4242)
	f.add(101, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 5151)

	procs, err := f.fs(testUID).table()
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("got %d processes, want 2", len(procs))
	}
	byPID := map[int]procInfo{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	root := byPID[100]
	if root.Comm != "antigravity" || root.PPID != 1 || root.Exe != "/opt/Antigravity/antigravity" {
		t.Fatalf("root = %+v", root)
	}
	if root.UID != testUID || root.State != "S" || !root.HasStart || root.StartTicks != 4242 {
		t.Fatalf("root identity = %+v", root)
	}
	srv := byPID[101]
	if srv.Comm != "language_server" || srv.PPID != 100 {
		t.Fatalf("server = %+v", srv)
	}
	if len(srv.Args) != 7 || srv.Args[0] != "--standalone" {
		t.Fatalf("server args = %q", srv.Args)
	}
}

func TestProcReaderVerifiesTheIdentity(t *testing.T) {
	f := newProcFixture(t)
	f.add(200, 1, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 777)

	fs := f.fs(testUID)
	procs, err := fs.table()
	if err != nil || len(procs) != 1 {
		t.Fatalf("table: %v %d", err, len(procs))
	}
	id := procs[0].identity()

	if got := fs.match(id); got != procSame {
		t.Fatalf("same process: got %v, want alive", got)
	}
	// A pid that now carries a different start time belongs to another
	// process: it must never be signalled.
	f.add(200, 1, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 888)
	if got := fs.match(id); got != procReused {
		t.Fatalf("reused pid: got %v, want reused", got)
	}
	// A process of another user is not ours either.
	f.add(200, 1, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), 4242, "S", 777)
	if got := fs.match(id); got != procReused {
		t.Fatalf("foreign pid: got %v, want reused", got)
	}
	// A process that is gone is gone.
	f.remove(200)
	if got := fs.match(id); got != procGone {
		t.Fatalf("removed pid: got %v, want gone", got)
	}
	// A process whose information cannot be read stays unknown.
	f.add(201, 1, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 777)
	if err := os.Remove(filepath.Join(f.root, "201", "status")); err != nil {
		t.Fatalf("remove status: %v", err)
	}
	procs, _ = fs.table()
	for _, p := range procs {
		if p.PID == 201 {
			t.Fatal("unreadable process must not be listed")
		}
	}
}

func TestIsAntigravityServer(t *testing.T) {
	cases := []struct {
		name string
		p    procInfo
		want bool
	}{
		{"app hub", procInfo{Comm: "language_server", Exe: "/opt/Antigravity/resources/bin/language_server", State: "S", HasStart: true, StartTicks: 5,
			Args: appServerArgs()[1:]}, true},
		{"agy cli server", procInfo{Comm: "language_server", Exe: "/home/u/.gemini/antigravity-cli/resources/bin/language_server", State: "S", HasStart: true, StartTicks: 5,
			Args: []string{"--standalone", "--override_ide_name", "cli", "--subclient_type", "cli"}}, false},
		{"agy cli server without the cli token", procInfo{Comm: "language_server", Exe: "/home/u/.gemini/antigravity-cli/resources/bin/language_server", State: "S", HasStart: true, StartTicks: 5,
			Args: []string{"--standalone"}}, false},
		{"other application", procInfo{Comm: "language_server", Exe: "/usr/lib/other/language_server", State: "S", HasStart: true, StartTicks: 5,
			Args: []string{"--standalone"}}, false},
		{"zombie", procInfo{Comm: "language_server", Exe: "/opt/Antigravity/resources/bin/language_server", State: "Z", HasStart: true, StartTicks: 5,
			Args: appServerArgs()[1:]}, false},
		{"no start ticks", procInfo{Comm: "language_server", Exe: "/opt/Antigravity/resources/bin/language_server", State: "S",
			Args: appServerArgs()[1:]}, false},
		{"unreadable exe", procInfo{Comm: "language_server", State: "S", HasStart: true, StartTicks: 5, Args: appServerArgs()[1:]}, false},
	}
	for _, c := range cases {
		if got := isAntigravityServer(c.p); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIsAntigravityAppExcludesTheCLI makes sure the agy CLI is never taken
// for the App: the restart would close and relaunch it.
func TestIsAntigravityAppExcludesTheCLI(t *testing.T) {
	cli := procInfo{Comm: "antigravity-cli", Exe: "/home/u/.gemini/antigravity-cli/bin/antigravity-cli"}
	if isAntigravityApp(cli) {
		t.Fatal("the agy CLI is not the Antigravity App")
	}
	app := procInfo{Comm: "antigravity", Exe: "/opt/Antigravity/antigravity"}
	if !isAntigravityApp(app) {
		t.Fatal("the Antigravity App must be recognised")
	}
}

// TestIsAntigravityAppAcceptsAnAppUnderAClientDirectory makes sure the CLI
// exclusion is narrow: a real App whose parent path merely contains "cli" or
// "-client" is still the App.
func TestIsAntigravityAppAcceptsAnAppUnderAClientDirectory(t *testing.T) {
	for _, exe := range []string{
		"/home/dev-client/Antigravity/antigravity",
		"/home/cli/Antigravity/antigravity",
		"/opt/Antigravity-cli-tools/antigravity",
	} {
		app := procInfo{Comm: "antigravity", Exe: exe}
		if !isAntigravityApp(app) {
			t.Fatalf("%s is a real App and must be recognised", exe)
		}
		server := procInfo{Comm: "language_server", Exe: filepath.Join(filepath.Dir(exe), "resources", "bin", "language_server"),
			State: "S", HasStart: true, StartTicks: 5, Args: appServerArgs()[1:]}
		if !isAntigravityServer(server) {
			t.Fatalf("%s is a real App server and must be recognised", server.Exe)
		}
	}
}

// TestLinuxSnapshotKeepsRootsAndDescendants makes sure the snapshot keeps the
// App with the language servers that belong to it, and leaves the server of
// the agy CLI and the servers of other applications alone.
func TestLinuxSnapshotKeepsRootsAndDescendants(t *testing.T) {
	f := newProcFixture(t)
	// The App (the Electron shell) with two language servers below it.
	f.add(100, 1, "antigravity", "/opt/Antigravity/antigravity",
		[]string{"/opt/Antigravity/antigravity", "--no-sandbox"}, testUID, "S", 1000)
	f.add(300, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 10)
	f.add(301, 300, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 11)
	// The agy CLI runs a server of its own: not ours.
	f.add(302, 1, "language_server", "/home/u/.gemini/antigravity-cli/resources/bin/language_server",
		[]string{"/home/u/.gemini/antigravity-cli/resources/bin/language_server", "--standalone", "--override_ide_name", "cli"}, testUID, "S", 12)
	// Another application with a server of the same name.
	f.add(303, 1, "language_server", "/usr/lib/other/language_server", []string{"/usr/lib/other/language_server"}, testUID, "S", 13)

	h := &linuxHost{reader: f.fs(testUID), byPID: map[int]int{}}
	insts, err := h.find()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(insts) != 1 {
		t.Fatalf("got %d instances, want 1: %+v", len(insts), h.instances)
	}
	inst := h.instances[0]
	if inst.App.PID != 100 {
		t.Fatalf("app = %+v", inst.App)
	}
	if inst.RootServer.PID != 300 {
		t.Fatalf("root server = %+v", inst.RootServer)
	}
	if len(inst.Servers) != 2 {
		t.Fatalf("servers = %+v, want the root server and its child", inst.Servers)
	}
	if inst.App.Exe != "/opt/Antigravity/antigravity" {
		t.Fatalf("exe = %q", inst.App.Exe)
	}
	if len(inst.App.Args) == 0 {
		t.Fatalf("args = %q", inst.App.Args)
	}
}

// TestLinuxSnapshotSkipsForeignProcesses makes sure a process of another user
// never becomes an instance.
func TestLinuxSnapshotSkipsForeignProcesses(t *testing.T) {
	f := newProcFixture(t)
	f.add(400, 1, "antigravity", "/opt/Antigravity/antigravity",
		[]string{"/opt/Antigravity/antigravity"}, testUID, "S", 10)
	f.add(401, 400, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 10)

	h := &linuxHost{reader: f.fs(4242), byPID: map[int]int{}}
	insts, err := h.find()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(insts) != 0 {
		t.Fatalf("a foreign server must not become an instance: %+v", h.instances)
	}
}

// TestLinuxSnapshotSkipsHelperApps makes sure a helper of the App (a
// renderer, a GPU process, the node sidecar) is never taken for the App
// itself: the restart would close and relaunch the helper.
func TestLinuxSnapshotSkipsHelperApps(t *testing.T) {
	f := newProcFixture(t)
	f.add(100, 1, "antigravity", "/opt/Antigravity/antigravity",
		[]string{"/opt/Antigravity/antigravity", "--type=renderer"}, testUID, "S", 1000)
	f.add(101, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 10)

	h := &linuxHost{reader: f.fs(testUID), byPID: map[int]int{}}
	insts, err := h.find()
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(insts) != 0 {
		t.Fatalf("a helper process must not become an App: %+v", h.instances)
	}
}

// TestStraysOnlyCoverTheClosedInstances makes sure the leftover cleanup never
// touches the language servers of an App that is still running.
func TestStraysOnlyCoverTheClosedInstances(t *testing.T) {
	f := newProcFixture(t)
	f.add(100, 1, "antigravity", "/opt/Antigravity/antigravity",
		[]string{"/opt/Antigravity/antigravity"}, testUID, "S", 1000)
	f.add(101, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 10)
	f.add(200, 1, "antigravity", "/opt/Antigravity/antigravity",
		[]string{"/opt/Antigravity/antigravity"}, testUID, "S", 2000)
	f.add(201, 200, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 20)

	h := &linuxHost{reader: f.fs(testUID), byPID: map[int]int{}}
	if _, err := h.find(); err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(h.instances) != 2 {
		t.Fatalf("got %d instances, want 2: %+v", len(h.instances), h.instances)
	}
	// The first App closed, the second one is still running.
	h.closed[h.instances[0].App.PID] = true

	strays := h.strays()
	if len(strays) != 1 || strays[0] != 101 {
		t.Fatalf("strays = %v, want only the closed instance's server 101", strays)
	}
	// The language server of the running App must not be stopped.
	if err := h.killStray(201); err == nil {
		t.Fatal("the language server of a running App must not be stopped")
	}
}

// TestSignalRechecksTheIdentityAndUsesTheFakeHandle proves that the signal
// path never touches a real process: the handle is injected, the identity is
// checked again right before the signal, and a pid that now belongs to
// somebody else is not signalled at all.
func TestSignalRechecksTheIdentityAndUsesTheFakeHandle(t *testing.T) {
	f := newProcFixture(t)
	f.add(500, 1, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 4242)

	fs := f.fs(testUID)
	procs, err := fs.table()
	if err != nil || len(procs) != 1 {
		t.Fatalf("table: %v %d", err, len(procs))
	}
	id := procs[0].identity()

	handle := &fakeHandle{}
	restore := findProc
	findProc = func(int) (procProcess, error) { return handle, nil }
	t.Cleanup(func() { findProc = restore })

	if err := fs.signal(id); err != nil {
		t.Fatalf("signal: %v", err)
	}
	if len(handle.signals) != 1 {
		t.Fatalf("signals = %v, want exactly one", handle.signals)
	}
	if handle.signals[0] != syscall.SIGTERM {
		t.Fatalf("signal = %v, want SIGTERM (never SIGKILL)", handle.signals[0])
	}
	if !handle.released {
		t.Fatal("the handle must be released after the signal")
	}

	// The pid now belongs to another process: it must not be signalled.
	f.add(500, 1, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 9999)
	other := &fakeHandle{}
	findProc = func(int) (procProcess, error) { return other, nil }
	if err := fs.signal(id); err == nil {
		t.Fatal("a reused pid must not be signalled")
	}
	if len(other.signals) != 0 {
		t.Fatalf("a reused pid was signalled: %v", other.signals)
	}
}

func TestSplitCmdlinePreservesInteriorEmptyArgs(t *testing.T) {
	raw := []byte("/opt/Antigravity/antigravity\x00--flag\x00\x00--profile\x00work\x00")
	got := splitCmdline(raw)
	want := []string{"--flag", "", "--profile", "work"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q (all: %q)", i, got[i], want[i], got)
		}
	}
}

func TestLinuxHostDeduplicatesAppWithTwoRootServers(t *testing.T) {
	f := newProcFixture(t)
	f.add(100, 1, "antigravity", "/opt/Antigravity/antigravity", []string{"/opt/Antigravity/antigravity", "--profile", "a"}, testUID, "S", 10)
	f.add(101, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 20)
	f.add(102, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 21)

	h := newLinuxHost("")
	h.reader = f.fs(testUID)
	insts, err := h.find()
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 1 {
		t.Fatalf("got %d instances, want 1 deduplicated App instance: %+v", len(insts), insts)
	}
	if len(h.instances[0].Servers) != 2 {
		t.Fatalf("got %d servers on instance, want 2: %+v", len(h.instances[0].Servers), h.instances[0].Servers)
	}
}

func TestLinuxHostSkipsAppWithoutCmdline(t *testing.T) {
	f := newProcFixture(t)
	f.add(100, 1, "antigravity", "/opt/Antigravity/antigravity", []string{"/opt/Antigravity/antigravity"}, testUID, "S", 10)
	_ = os.Remove(filepath.Join(f.root, "100", "cmdline"))
	f.add(101, 100, "language_server", "/opt/Antigravity/resources/bin/language_server", appServerArgs(), testUID, "S", 20)

	h := newLinuxHost("")
	h.reader = f.fs(testUID)
	insts, err := h.find()
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 0 {
		t.Fatalf("App with unreadable cmdline must not be captured: %+v", insts)
	}
}
