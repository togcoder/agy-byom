//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// The Linux restart has to tell Antigravity's own processes apart from
// everything else that runs on the machine, and it must never signal a
// process it cannot prove it owns. It therefore reads the process table
// through a procReader whose root is injectable: the tests point it at a
// fixture tree instead of the real /proc.

// procIdentity is the tuple that proves that a pid still is the same
// process. The kernel reuses pids, so the uid, the executable and the start
// ticks have to match as well.
type procIdentity struct {
	PID        int
	UID        int
	Exe        string
	StartTicks uint64
}

// procInfo is one process of the snapshot.
type procInfo struct {
	PID, PPID int
	UID       int
	Comm      string
	Exe       string
	// Cmdline is the raw command line, NUL separated.
	Cmdline string
	// Args are the command line arguments without argv[0].
	Args       []string
	HasCmdline bool
	State      string
	StartTicks uint64
	HasStart   bool
}

// identity is the tuple that proves the process is still the same one.
func (p procInfo) identity() procIdentity {
	return procIdentity{PID: p.PID, UID: p.UID, Exe: p.Exe, StartTicks: p.StartTicks}
}

// procMatch is what is known about a captured process.
type procMatch int

const (
	procSame    procMatch = iota // the very same process is still running
	procGone                     // the process is gone
	procReused                   // the pid belongs to a different process now
	procUnknown                  // the process could not be inspected
)

// procReader reads a process table: normally /proc, a fixture tree in the
// tests.
type procReader struct {
	root string
	uid  int // the user whose processes we may act on
}

// newProcReader reads the process table of the current user.
func newProcReader() procReader {
	return procReader{root: "/proc", uid: os.Getuid()}
}

// dir is the directory of one process.
func (r procReader) dir(pid int) string {
	return filepath.Join(r.root, strconv.Itoa(pid))
}

// table reads every process of the table. Processes whose information cannot
// be read are left out: an unreadable process is an unknown one, and an
// unknown process is never signalled.
func (r procReader) table() ([]procInfo, error) {
	entries, err := os.ReadDir(r.root)
	if err != nil {
		return nil, err
	}
	var out []procInfo
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		p, ok := r.read(pid)
		if !ok {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// read reads one process. ok is false when the process is gone or when its
// information cannot be read.
func (r procReader) read(pid int) (procInfo, bool) {
	p := procInfo{PID: pid}

	comm, err := os.ReadFile(filepath.Join(r.dir(pid), "comm"))
	if err != nil {
		return p, false
	}
	p.Comm = strings.TrimSpace(string(comm))

	stat, err := os.ReadFile(filepath.Join(r.dir(pid), "stat"))
	if err != nil {
		return p, false
	}
	p.PPID = statParentPID(string(stat))
	p.State = statState(string(stat))
	if ticks, ok := procStatStartTicks(string(stat)); ok && ticks > 0 {
		p.StartTicks, p.HasStart = ticks, true
	}

	uid, ok := procStatusUID(filepath.Join(r.dir(pid), "status"))
	if !ok {
		return p, false
	}
	p.UID = uid

	if exe, err := os.Readlink(filepath.Join(r.dir(pid), "exe")); err == nil {
		p.Exe = strings.TrimSuffix(exe, " (deleted)")
	}
	if cmd, err := os.ReadFile(filepath.Join(r.dir(pid), "cmdline")); err == nil {
		p.Cmdline = string(cmd)
		p.Args = splitCmdline(cmd)
		p.HasCmdline = true
	}
	return p, true
}

// match reports what is known about a captured identity.
func (r procReader) match(id procIdentity) procMatch {
	p, ok := r.read(id.PID)
	if !ok {
		if _, err := os.Stat(r.dir(id.PID)); err != nil && os.IsNotExist(err) {
			return procGone
		}
		return procUnknown
	}
	if p.State == "Z" || p.State == "X" {
		// The process exited and only waits to be reaped.
		return procGone
	}
	if p.UID != id.UID || !p.HasStart || p.StartTicks != id.StartTicks {
		return procReused
	}
	if p.Exe == "" || p.Exe != id.Exe {
		return procUnknown
	}
	return procSame
}

// ancestors returns the parents of pid. The walk stays inside the user we
// act for and stops at the first process that belongs to somebody else.
func (r procReader) ancestors(pid int) []int {
	me, ok := r.read(pid)
	if !ok {
		return nil
	}
	var out []int
	seen := map[int]bool{me.PID: true}
	cur := me
	for i := 0; i < 64; i++ {
		parent, ok := r.read(cur.PPID)
		if !ok || parent.UID != r.uid || seen[parent.PID] {
			return out
		}
		seen[parent.PID] = true
		out = append(out, parent.PID)
		cur = parent
	}
	return out
}

// procStatusUID reads the effective uid of a process from its status file.
// The fixture tree writes the uid into the file, because every file of a
// temporary directory belongs to the user who runs the test.
func procStatusUID(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		rest, ok := strings.CutPrefix(line, "Uid:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			return 0, false
		}
		// "Uid: real effective saved fs": the effective uid decides who may
		// signal the process.
		uid, err := strconv.Atoi(f[0])
		if err != nil {
			return 0, false
		}
		if len(f) > 1 {
			if e, err := strconv.Atoi(f[1]); err == nil {
				return e, true
			}
		}
		return uid, true
	}
	return 0, false
}

// splitCmdline splits the NUL separated command line of a process. argv[0] is
// dropped: the executable is read from /proc/<pid>/exe. Interior empty
// arguments are preserved.
func splitCmdline(cmd []byte) []string {
	if len(cmd) == 0 {
		return nil
	}
	trimmed := strings.TrimSuffix(string(cmd), "\x00")
	if trimmed == "" {
		return nil
	}
	all := strings.Split(trimmed, "\x00")
	if len(all) <= 1 {
		return nil
	}
	return all[1:]
}

// procStatStartTicks extracts the start time (field 22) of /proc/<pid>/stat.
// The command name sits in parentheses and may itself contain spaces or ")",
// so the fields are counted after the last ")".
func procStatStartTicks(stat string) (uint64, bool) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, false
	}
	fields := strings.Fields(stat[i+1:])
	if len(fields) < 20 { // fields[0] is field 3 (state); starttime is field 22
		return 0, false
	}
	v, err := strconv.ParseUint(fields[19], 10, 64)
	return v, err == nil
}

// flavorValues returns the values of the flags that name the client of a
// language server: its IDE name, its subclient type and its version.
func flavorValues(p procInfo) []string {
	var out []string
	for i, a := range p.Args {
		switch a {
		case "--override_ide_name", "--subclient_type", "--override_ide_version":
			if i+1 < len(p.Args) {
				out = append(out, p.Args[i+1])
			}
		}
	}
	return out
}

// isHelperProcess reports whether p is one of the App's own helper
// processes: the renderers, the GPU and the utility processes of Electron
// (all launched with --type=) and the node sidecar of the language server
// (launched with --import=). A helper is never the App itself.
func isHelperProcess(p procInfo) bool {
	for _, a := range p.Args {
		if strings.HasPrefix(a, "--type=") || strings.HasPrefix(a, "--import=") {
			return true
		}
	}
	return false
}

// agyCLIName is the name of the agy CLI's own directory and binary. The CLI
// installs itself into ~/.gemini/antigravity-cli.
const agyCLIName = "antigravity-cli"

// isAgyCLI reports whether the process belongs to the agy CLI. The CLI ships
// its own binary and its own language server; neither belongs to the
// Antigravity App, and the restart must never close or relaunch it.
//
// The match is deliberately narrow: only a comm that IS the CLI's name or a
// path element that IS the CLI's directory. A parent that merely contains
// "cli" (a user called "cli", an install under /home/dev-client/...) is not
// the CLI and must not be refused.
func isAgyCLI(comm, exe string) bool {
	if strings.EqualFold(strings.TrimSpace(comm), agyCLIName) {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(exe), "/") {
		if strings.EqualFold(part, agyCLIName) {
			return true
		}
	}
	return false
}

// isAntigravityApp reports whether p is the main process of the Antigravity
// App or IDE: the Electron shell, whose name is "antigravity" or "Antigravity
// IDE". The agy CLI is not one of them.
func isAntigravityApp(p procInfo) bool {
	if isAgyCLI(p.Comm, p.Exe) {
		return false
	}
	return strings.HasPrefix(strings.ToLower(p.Comm), "antigravity")
}

// isAntigravityServer reports whether p is a language server that provably
// belongs to the Antigravity App or IDE. The agy CLI runs a language server
// of its own and other applications ship servers with the same name; neither
// may be touched.
func isAntigravityServer(p procInfo) bool {
	if p.Comm != "language_server" {
		return false
	}
	if p.State == "Z" || p.State == "X" || !p.HasStart || p.StartTicks == 0 {
		return false
	}
	if p.Exe == "" || filepath.Base(p.Exe) != "language_server" {
		return false
	}
	if isAgyCLI(p.Comm, p.Exe) {
		// The language server of the agy CLI is not the App's, whatever its
		// command line says.
		return false
	}
	values := flavorValues(p)
	for _, v := range values {
		if strings.EqualFold(v, "cli") {
			// The language server of the agy CLI is not the App.
			return false
		}
	}
	for _, v := range values {
		if strings.HasPrefix(strings.ToLower(v), "antigravity") {
			return true
		}
	}
	// The IDE ships its hub under ~/.antigravity-hub-server, so the path is
	// the second proof that the server belongs to Antigravity.
	return pathHasAntigravity(p.Exe)
}

// pathHasAntigravity reports whether a path belongs to an Antigravity
// installation.
func pathHasAntigravity(path string) bool {
	for _, part := range strings.Split(strings.ToLower(path), string(filepath.Separator)) {
		if strings.Contains(part, "antigravity") {
			return true
		}
	}
	return false
}

// procProcess is the part of *os.Process that the restart uses. The tests
// replace the finder with a fake, so that no test ever signals a real
// process.
type procProcess interface {
	Signal(os.Signal) error
	Release() error
}

// findProc opens a handle for a pid. On Linux os.FindProcess uses a pidfd
// where the kernel has one, so a signal cannot land on a recycled pid.
var findProc = func(pid int) (procProcess, error) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// signal asks a captured process to close. The identity is checked again
// right before the signal: a pid that was reused in the meantime belongs to
// somebody else and must not be signalled.
func (r procReader) signal(id procIdentity) error {
	switch r.match(id) {
	case procGone:
		return nil // already closed
	case procReused:
		return fmt.Errorf("pid %d now belongs to a different process; not signalling it", id.PID)
	case procUnknown:
		return fmt.Errorf("could not verify pid %d; not signalling it", id.PID)
	}
	proc, err := findProc(id.PID)
	if err != nil {
		return err
	}
	defer proc.Release()
	switch r.match(id) {
	case procSame:
	case procGone:
		return nil
	default:
		return fmt.Errorf("pid %d changed while closing it; not signalling it", id.PID)
	}
	return proc.Signal(os.Signal(syscall.SIGTERM))
}
