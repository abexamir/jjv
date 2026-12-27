# jjv

A command-line client for JumpJump VPN. Log in, pick a server, and serve it as a local
SOCKS5 proxy with your own split-routing rules — no app window, no system-wide VPN.
**The official app is never launched.**

The official app only does a full-device tunnel. `jjv` gives a per-app SOCKS proxy and
split routing, and can export standard nodes for other clients.

## How it works

`jjv` has two layers, a **control plane** (fetch servers) and a **data plane** (carry traffic):

```
control: jjv login / connect ─signed API→ JumpJump servers      (via platform core, for now)
data:    your apps → jjv SOCKS :1080 (split routing, stock xray) → xray-jjv → JumpJump server
```

**Data plane — native, open source.** The premium nodes are ordinary xray (vmess/vless + ws +
mux); they differ from stock xray-core only in the vmess request header. `xray/` builds
**xray-jjv** (upstream xray-core v26.9.9 + that one delta), which carries the tunnel on a plain
native binary — **no proprietary core, no Wine, no Android lib**. This is what makes native
Linux work; it is also the default everywhere. Prebuilt multi-arch binaries ship on the
[`latest` release](../../releases/tag/latest) (linux/amd64·arm64, darwin/amd64·arm64,
windows/amd64); or build with `xray/build.sh`. See `xray/README.md` and `xray/PROTOCOL.md`.

**Control plane — signed API.** login / server-list use an encrypted, signed API. Today `jjv`
drives the app's embedded Go core (out of the installed `.appex`, via `jjv-core`) to speak it.
The envelope is largely reverse-engineered (AES-128, no RSA, stub signatures — see `api/NOTES.md`);
once the last secret is recovered, the API becomes a few dozen lines and the platform core (and
the installed app) is no longer needed at all.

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
- **Linux** — supported natively via the open-source data plane. Build `xray/build.sh`
  (`GOOS=linux GOARCH=amd64 ./build.sh`) to get `bin/xray-jjv`; `jjv` runs the tunnel on it
  with no proprietary core. The signed **API** (login/getNodes) still needs the platform core
  today — fetch node configs on macOS/Windows (the Windows core also runs under Wine), then
  the native `xray-jjv` carries the traffic. A fully self-contained Linux client additionally
  needs the API crypto reimplemented; the data plane is done.

## Limitations

- The account session can expire; re-run `jjv login`.
- Tied to the installed app binary. An app update can change the core's interface and
  require a rebuild, or a new `jjv bootstrap`.
- `jjv export` works only for a node that also carries a standard outbound; a
  purely-masked node cannot be expressed as a link or sing-box config.
- The proxy listens on loopback with no auth. Don't bind it to a public address.

## Scope

For personal use with your own JumpJump account on your own machine.
