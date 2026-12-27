# jjv

A command-line client for JumpJump VPN on macOS. Log in, pick a server, and serve it as
a local SOCKS5 proxy with your own split-routing rules — no app window, no system-wide
VPN. **The official app is never launched.**

The official app only does a full-device tunnel. `jjv` gives a per-app SOCKS proxy and
split routing, and can export standard nodes for other clients.

## How it works

JumpJump's servers use a proprietary stream obfuscation (`finalmask`), and the API is
encrypted and signed — only the app's own core speaks either. Rather than reimplement
that, `jjv` hosts the app's embedded Go core (an Xray fork, out of the installed
`.appex`) and drives it:

```
jjv login / connect ─drives→ embedded core ─signed API→ JumpJump servers
your apps → jjv SOCKS :1080 (split routing, stock xray) → masked core → JumpJump server
```

- `jjv-core` drives the core's signed API client (login, server list) and its masked
  tunnel (the SOCKS connector) — all without the app running.
- stock Xray runs in front to apply your routing rules.

The app *binary* must be installed (it's where the core lives); it just never runs.

## Install

Requires the JumpJump app installed, Go, and Xcode command-line tools.

```sh
./build.sh          # builds xray + jjv-core, links assets, puts `jjv` on PATH
jjv bootstrap       # capture the API endpoints + device id from the installed app (once)
```

## Usage

```sh
jjv login                 # log in to your account (prompts for the password)
jjv whoami                # show plan / expiry
jjv servers               # list servers (first column is the code)
jjv connect frankfurt...  # fetch a server by code and bring it up on :1080
jjv test                  # compare your IP with and without the proxy
jjv status
jjv down                  # stop both

# switch servers any time (each fetch is a fresh API call, no app)
jjv connect qqussdzx01

# split routing — first matching rule wins
jjv rule proxy geosite:netflix
jjv rule direct geoip:ir example.com
jjv rule default direct   # only proxy what's listed
jjv restart

# export a standard node for other clients (only non-masked nodes)
jjv export -f link
jjv export -f sing-box -o node.json
```

`jjv sync [--wait]` is a fallback that captures a connection made in the app, for when
the API path is unavailable.

Rule targets: a domain (`example.com`), an IP range (`10.0.0.0/8`), or an
Xray matcher (`geosite:netflix`, `geoip:ir`, `full:`, `keyword:`, `regexp:`).

## Device identity (forking for your own account)

Nothing in this repo is tied to a particular machine or account. `jjv bootstrap`
builds your own device identity locally, from your own installed app:

- `deviceId` and the API endpoints come from your app's own stored state (open the app
  once so it has them; you don't need to log in there).
- `appVer`, `deviceModel`, `deviceOs`, locale/timezone are read from your system.
- the device fingerprint is generated locally and kept stable in `~/.config/jjv`.

The server identifies your device by its `deviceId` (your app's, already registered), so
the generated fingerprint is accepted. Then `jjv login` with your own credentials. Your
session, device identity, and endpoints stay in `~/.config/jjv` (mode `0600`) and are
never committed.

## Files

- `jjv.py` — the CLI.
- `jjv-core.m` — the native host for the app's core (signed API + masked tunnel).
- `build.sh` — builds the two binaries and links geo assets.
- `~/.config/jjv/` — settings, saved nodes, session, device identity, API endpoints.
- `~/.local/state/jjv/` — runtime pids, logs, generated configs.

## Platform support

The CLI is OS/arch-neutral Python; what varies is the native core it drives.

- **macOS** — supported. Drives the core from the installed `.appex`.
- **Windows** — supported. The Windows client's core is a standalone HTTP daemon
  (`xvpnsdk.exe`); jjv launches and drives it over localhost HTTP. Install the client, then
  set `JJV_CORE_BIN` to its `xvpnsdk.exe` and `JJV_PREFS` to its Flutter
  `shared_preferences.json` (or point `JJV_CORE_URL` at an already-running core). See
  AGENTS.md for the daemon interface and the one tunnel detail still to confirm on real
  hardware.
- **Linux** — no native core exists (JumpJump ships no Linux client). The Android APK's
  `libgojni.so` loads and links on desktop Linux via shims, but its Android/bionic Go
  runtime cannot initialize on glibc (TLS/cgo ABI mismatch), so it is not usable natively.
  The Windows core *does* run under Wine (verified), so Linux works best by running the
  Windows build under Wine/WSL2 — point `JJV_CORE_BIN` at `xvpnsdk.exe` under Wine.

## Limitations

- The account session can expire; re-run `jjv login`.
- Tied to the installed app binary. An app update can change the core's interface and
  require a rebuild, or a new `jjv bootstrap`.
- `jjv export` works only for a node that also carries a standard outbound; a
  purely-masked node cannot be expressed as a link or sing-box config.
- The proxy listens on loopback with no auth. Don't bind it to a public address.

## Scope

For personal use with your own JumpJump account on your own machine.
