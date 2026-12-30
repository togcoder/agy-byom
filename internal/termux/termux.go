// Package termux adapts agy-byom to Termux on Android, which has no service
// manager, no /etc/resolv.conf and keeps its CA bundle under $PREFIX.
package termux

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// Active reports whether this process runs in Termux. A linux build counts too,
// as it also runs there, but only on a real Android system: desktops with the
// Android SDK export variables such as ANDROID_ROOT.
func Active() bool { return detect(runtime.GOOS, os.Getenv) }

func detect(goos string, getenv func(string) string) bool {
	if getenv("PREFIX") == "" {
		return false
	}
	return goos == "android" || goos == "linux" && hasAndroidLinker(getenv("ANDROID_ROOT"))
}

// hasAndroidLinker reports whether root is an Android system directory.
func hasAndroidLinker(root string) bool {
	if root == "" {
		return false
	}
	for _, name := range []string{"linker64", "linker"} {
		if _, err := os.Stat(filepath.Join(root, "bin", name)); err == nil {
			return true
		}
	}
	return false
}

// CABundle is Termux's CA bundle path, or "" outside Termux.
func CABundle() string {
	if !Active() {
		return ""
	}
	return filepath.Join(os.Getenv("PREFIX"), "etc", "tls", "cert.pem")
}

// Setup points TLS and DNS at Termux's files. Call it once, before any network
// use. Outside Termux it does nothing.
func Setup() {
	if !Active() {
		return
	}
	setCertFile(CABundle())
	if !systemDNS && len(nameservers("/etc/resolv.conf")) == 0 {
		if servers := nameservers(filepath.Join(os.Getenv("PREFIX"), "etc", "resolv.conf")); len(servers) > 0 {
			net.DefaultResolver = resolver(servers)
		}
	}
}

// setCertFile keeps an SSL_CERT_FILE the user already set.
func setCertFile(bundle string) {
	if os.Getenv("SSL_CERT_FILE") != "" {
		return
	}
	if _, err := os.Stat(bundle); err == nil {
		_ = os.Setenv("SSL_CERT_FILE", bundle)
	}
}

// nameservers returns the "host:53" addresses listed in a resolv.conf file.
func nameservers(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "nameserver" && net.ParseIP(f[1]) != nil {
			out = append(out, net.JoinHostPort(f[1], "53"))
		}
	}
	return out
}

// resolver ignores the server Go picked (localhost, without a resolv.conf) and
// takes the given ones in turn, so Go's own retries reach each of them.
func resolver(servers []string) *net.Resolver {
	var next atomic.Uint32
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, servers[int(next.Add(1)-1)%len(servers)])
		},
	}
}
