# Termux (Android)

agy-byom runs in Termux as a command-line gateway.

## Install

```bash
pkg install curl
curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash
```

With Node.js (`pkg install nodejs`), `npx -y agy-byom@latest install` works too.

Release binaries exist for arm64 only, from the first release after v1.6.0. On x86-64, or while the latest release has no Android binary, run `pkg install golang git` first and `get.sh` builds from source. 32-bit devices are not supported, and versions up to v1.6.0 have no Termux support. Do not use the `linux` release binaries: the x86-64 one does not start, and the arm64 one has no DNS or CA certificates and may be killed by Android with `bad system call`.

## Use

```bash
agy-byom add-provider --help   # see also: agy-byom presets
agy-byom serve                 # keep this session open (termux-wake-lock stops Android from suspending it)
agy-byom agy                   # in a second session
```

`agy-byom agy` needs an `agy` CLI on `PATH`. Google publishes none for Termux. [Community ports](https://github.com/wallentx/antigravity-cli-termux) exist; they are not part of this project and have not been tested with it.

## Supported

- The gateway, provider setup, `doctor`, `verify`. `update` works on arm64; restart `agy-byom serve` afterwards.
- DNS from `$PREFIX/etc/resolv.conf` (package `resolv-conf`) and CA certificates from `$PREFIX/etc/tls/cert.pem` (package `ca-certificates`). An `SSL_CERT_FILE` you set wins. The release binary does not follow Android's VPN or private DNS settings; change the servers in that file.

## Not supported

- Background service and autostart. Termux has no systemd, so `install` skips the service.
- The Antigravity App and IDE, which do not run on Termux.
- A wrapper script at `~/.local/bin/agy-byom` that starts with `#!/data/data/com.termux/...`. agy-byom does not create one. It fails where Termux lives elsewhere (another user profile or a fork of the app); delete it and reinstall.

## Not tested

agy-byom was checked in the `termux/termux-docker` containers, with the arm64 binary under CPU emulation. It has not run on a phone. The Google Play build of Termux starts programs differently from the F-Droid and GitHub builds and has not been tried.
