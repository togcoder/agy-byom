//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// clockTicksPerSecond is USER_HZ, which is 100 on every Linux architecture Go
// supports.
const clockTicksPerSecond = 100

// listLanguageServers finds the user's running Antigravity language_server
// processes and reports whether each one got the gateway URL.
//
// Only the language servers that provably belong to the Antigravity App or
// IDE are read: the server of the agy CLI and the servers of other
// applications are left alone, and the environment of a process of another
// user is never read.
func listLanguageServers(base string) ([]appProcess, bool) {
	reader := newProcReader()
	procs, err := reader.table()
	if err != nil {
		return nil, false
	}
	boot := bootTime()
	var out []appProcess
	for _, p := range procs {
		if p.UID != reader.uid || !isAntigravityServer(p) {
			continue
		}
		ap := appProcess{PID: p.PID, Flavor: languageServerFlavor(p.Cmdline)}
		if !boot.IsZero() && p.HasStart {
			ap.Started = boot.Add(time.Duration(p.StartTicks) * time.Second / clockTicksPerSecond)
		}
		// The environment is read only now, for a process that is known to
		// be the App's own server.
		if env, err := os.ReadFile(filepath.Join(reader.dir(p.PID), "environ")); err == nil {
			ap.EnvKnown = true
			ap.HasGatewayEnv = envHasGateway(string(env), base)
		}
		out = append(out, ap)
	}
	return out, true
}

// bootTime is the moment the machine booted, from /proc/stat.
func bootTime() time.Time {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			if sec, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(sec, 0)
			}
		}
	}
	return time.Time{}
}
