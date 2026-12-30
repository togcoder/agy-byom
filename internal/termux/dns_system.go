//go:build android && cgo

package termux

// A source build in Termux uses Android's resolver, which follows VPN and
// private DNS settings. Leave it in place.
const systemDNS = true
