//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

// The Linux restart works on the App process that owns a language server.
// The language server is the process that asks the gateway for the model
// catalog, so it is also the proof that a process tree really belongs to
// Antigravity: the agy CLI runs a language server of its own, and other
// applications ship servers with the same name.

// linuxInstance is one independently running Antigravity App.
//
// The instance is identified by its root language server: the language
// server that has no language server above it. The App process that owns it
// is what is closed and reopened, because the language server inherits the
// App's environment.
type linuxInstance struct {
	// App is the process that is closed and reopened, with the executable
	// and the arguments it was started with.
	App   appInstance
	AppID procIdentity
	// RootServer identifies the instance: the proven Antigravity language
	// server at the top of it.
	RootServer procIdentity
	// Servers are the proven Antigravity language servers of this instance,
	// captured before anything was closed. Only these may be stopped later.
	Servers []procIdentity
}

// linuxHost is the restart host for Linux. It keeps the snapshot it took
// before the quit: only the processes captured there may ever be signalled.
type linuxHost struct {
	reader       procReader
	logPath      string
	instances    []linuxInstance
	byPID        map[int]int  // pid -> index in instances
	closed       map[int]bool // pid of an App that is confirmed closed
	logTruncated bool
}

func newLinuxHost(logPath string) *linuxHost {
	return &linuxHost{reader: newProcReader(), logPath: logPath, byPID: map[int]int{}}
}

func platformRestartHost(base, logPath string) restartHost {
	h := newLinuxHost(logPath)
	return restartHost{
		Find:       h.find,
		Quit:       h.quit,
		WaitClosed: h.waitClosed,
		Ancestors:  h.ancestors,
		Strays:     h.strays,
		KillStray:  h.killStray,
		Remaining:  h.remaining,
		Launch:     h.launch,
		LaunchAll:  true,
	}
}

// find takes the snapshot of the running Apps. It is the only place that
// looks at the process table before the quit: everything afterwards works on
// the captured identities, so a process that appears later is never touched.
func (h *linuxHost) find() ([]appInstance, error) {
	procs, err := h.reader.table()
	if err != nil {
		return nil, err
	}
	h.instances = nil
	h.byPID = map[int]int{}
	h.closed = map[int]bool{}
	h.logTruncated = false

	// The proven Antigravity language servers, and the App each of them
	// belongs to.
	type owned struct {
		app    procInfo
		server procInfo
	}
	var servers []owned
	for _, p := range procs {
		if p.UID != h.reader.uid || !isAntigravityServer(p) {
			continue
		}
		app, ok := h.appOf(procs, p)
		if !ok {
			continue
		}
		servers = append(servers, owned{app: app, server: p})
	}
	// Keep the server that has no language server above it: that is the
	// root server of its instance.
	byPID := map[int]procInfo{}
	for _, s := range servers {
		byPID[s.server.PID] = s.server
	}
	for _, s := range servers {
		if parent, ok := h.parentServer(byPID, s.server); ok {
			_ = parent // not a root server: it belongs to another instance
			continue
		}
		if s.app.Exe == "" || !s.app.HasCmdline {
			// Cannot relaunch safely without the original executable and cmdline.
			continue
		}
		if _, exists := h.byPID[s.app.PID]; exists {
			// This App owns more than one root language server; keep one
			// instance per App PID so it is only stopped and reopened once.
			continue
		}
		inst := linuxInstance{
			App:        appInstance{PID: s.app.PID, Exe: s.app.Exe, Args: s.app.Args},
			AppID:      s.app.identity(),
			RootServer: s.server.identity(),
		}
		for _, other := range servers {
			if other.app.PID == s.app.PID {
				inst.Servers = append(inst.Servers, other.server.identity())
			}
		}
		h.byPID[s.app.PID] = len(h.instances)
		h.instances = append(h.instances, inst)
	}
	out := make([]appInstance, 0, len(h.instances))
	for _, inst := range h.instances {
		out = append(out, inst.App)
	}
	return out, nil
}

// parentServer reports whether the language server has another language
// server above it.
func (h *linuxHost) parentServer(servers map[int]procInfo, s procInfo) (procInfo, bool) {
	cur := s
	for i := 0; i < 64; i++ {
		parent, ok := h.reader.read(cur.PPID)
		if !ok || parent.UID != h.reader.uid {
			return procInfo{}, false
		}
		if p, ok := servers[parent.PID]; ok {
			return p, true
		}
		cur = parent
	}
	return procInfo{}, false
}

// appOf finds the App process that owns the language server: the closest
// Antigravity App above it. The walk stays inside the user we act for.
func (h *linuxHost) appOf(procs []procInfo, server procInfo) (procInfo, bool) {
	cur := server
	for i := 0; i < 64; i++ {
		parent, ok := h.reader.read(cur.PPID)
		if !ok || parent.UID != h.reader.uid {
			return procInfo{}, false
		}
		if isAntigravityApp(parent) && !isHelperProcess(parent) {
			return parent, true
		}
		cur = parent
	}
	return procInfo{}, false
}

// quit closes one App: the App process first, so it can shut its language
// server down cleanly.
func (h *linuxHost) quit(inst appInstance) error {
	i, ok := h.byPID[inst.PID]
	if !ok {
		return fmt.Errorf("pid %d is not a captured Antigravity process", inst.PID)
	}
	return h.reader.signal(h.instances[i].AppID)
}

// waitClosed waits until the given instances have stopped and reports which
// of them are confirmed closed. An instance whose state cannot be determined
// is not closed: reopening it could start a second copy of a live App.
func (h *linuxHost) waitClosed(insts []appInstance, timeout time.Duration) (closed, still []appInstance, err error) {
	deadline := time.Now().Add(timeout)
	pending := map[int]appInstance{}
	for _, inst := range insts {
		pending[inst.PID] = inst
	}
	for len(pending) > 0 {
		for pid, inst := range pending {
			id, ok := h.appIdentity(pid)
			if !ok {
				delete(pending, pid)
				still = append(still, inst)
				continue
			}
			switch h.reader.match(id) {
			case procGone, procReused:
				// The App is gone: the pid may already belong to another
				// process, that does not bring the App back.
				delete(pending, pid)
				h.closed[pid] = true
				closed = append(closed, inst)
			case procUnknown:
				// The state is unknown: the App may still be running, so it
				// must not be reopened.
				delete(pending, pid)
				still = append(still, inst)
			}
		}
		if len(pending) == 0 {
			return closed, still, nil
		}
		if !time.Now().Before(deadline) {
			for _, inst := range pending {
				still = append(still, inst)
			}
			return closed, still, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return closed, still, nil
}

// appIdentity returns the captured identity of an App.
func (h *linuxHost) appIdentity(pid int) (procIdentity, bool) {
	i, ok := h.byPID[pid]
	if !ok {
		return procIdentity{}, false
	}
	return h.instances[i].AppID, true
}

// strays lists the language servers of the closed Apps that are still
// running. Only the captured ones count: a language server that appears
// later belongs to somebody else.
func (h *linuxHost) strays() []int {
	var out []int
	for _, inst := range h.instances {
		if !h.closed[inst.App.PID] {
			// The App of this instance is still running: its language server
			// belongs to it.
			continue
		}
		for _, s := range inst.Servers {
			if h.reader.match(s) == procSame {
				out = append(out, s.PID)
			}
		}
	}
	return out
}

// killStray stops one leftover language server of a closed App.
//
// Only the servers of an App that is CONFIRMED CLOSED may be stopped: the
// language server of a running App belongs to it, and killing it would break
// that App.
func (h *linuxHost) killStray(pid int) error {
	for _, inst := range h.instances {
		if !h.closed[inst.App.PID] {
			// The App of this instance is still running: its language server
			// belongs to it.
			continue
		}
		for _, s := range inst.Servers {
			if s.PID == pid {
				return h.reader.signal(s)
			}
		}
	}
	return fmt.Errorf("pid %d is not a captured Antigravity language server of a closed App", pid)
}

// remaining counts the captured processes of the closed Apps that are still
// alive. Electron lets only one copy run: a copy started while the old one
// is still closing hands over to it and exits at once.
func (h *linuxHost) remaining() int {
	n := 0
	for _, inst := range h.instances {
		if !h.closed[inst.App.PID] {
			// This App is still running; its processes stay.
			continue
		}
		if h.reader.match(inst.AppID) == procSame {
			n++
		}
		for _, s := range inst.Servers {
			if h.reader.match(s) == procSame {
				n++
			}
		}
	}
	return n
}

// ancestors returns the pids of this process's parents, bounded to the user
// we act for.
func (h *linuxHost) ancestors() []int {
	return h.reader.ancestors(os.Getpid())
}

// launch starts the App again with its original executable and arguments and
// the gateway environment.
func (h *linuxHost) launch(inst appInstance, env []string) (func() bool, error) {
	cmd := exec.Command(inst.Exe, inst.Args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	if h.logPath != "" {
		flags := os.O_CREATE | os.O_WRONLY
		if h.logTruncated {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
			h.logTruncated = true
		}
		if f, err := os.OpenFile(h.logPath, flags, 0o600); err == nil {
			cmd.Stdout, cmd.Stderr = f, f
			defer f.Close() // the child keeps its own descriptor
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var exited atomic.Bool
	go func() { _ = cmd.Wait(); exited.Store(true) }() // also reaps it: no zombie
	return exited.Load, nil
}
