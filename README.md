# jjv

A command-line client for JumpJump VPN on macOS. Serves a JumpJump server as a local
SOCKS5 proxy with your own split-routing rules — no app window, no system-wide VPN.

The official app only does a full-device tunnel. `jjv` gives a per-app SOCKS proxy and
split routing, and can export standard nodes for other clients.

## How it works

JumpJump's servers use a proprietary stream obfuscation (`finalmask`) that only the
app's own core speaks. Stock Xray/sing-box cannot connect to them. So `jjv` runs nodes
in **native mode**:

```
your apps → jjv SOCKS :1080 (split routing, stock xray) → masked core → JumpJump server
```

- `jjv-core` loads the app's embedded Go core (an Xray fork) out of the installed
  `.appex` and drives it to open the masked tunnel as a local SOCKS proxy.
- `jjv` runs stock Xray in front of it to apply your routing rules.

A server still has to be picked once in the official app; `jjv sync` captures it.

## Install

Requires the JumpJump app installed, Go, and Xcode command-line tools.

```sh
./build.sh          # builds xray + jjv-core, links assets, puts `jjv` on PATH
```

## Usage

```sh
jjv login                 # if the app is logged out
jjv sync --wait           # connect to a server in the app; jjv captures it
jjv up                    # start the masked core + split-routing proxy on :1080
jjv test                  # compare your IP with and without the proxy
jjv status
jjv down                  # stop both

# split routing — first matching rule wins
jjv rule proxy geosite:netflix
jjv rule direct geoip:ir example.com
jjv rule default direct   # only proxy what's listed
jjv restart

# export a standard node for other clients (only non-masked nodes)
jjv export -f link
jjv export -f sing-box -o node.json
```

Rule targets: a domain (`example.com`), an IP range (`10.0.0.0/8`), or an
Xray matcher (`geosite:netflix`, `geoip:ir`, `full:`, `keyword:`, `regexp:`).

## Files

- `jjv.py` — the CLI.
- `jjv-core.m` — the native launcher that hosts the app's masked core.
- `build.sh` — builds the two binaries and links geo assets.
- `~/.config/jjv/` — settings, saved nodes, and native job files (hold credentials).
- `~/.local/state/jjv/` — runtime pids, logs, generated configs.

## Limitations

- Needs the official app to obtain a server; `jjv` does not log in to the API or
  select servers itself.
- A saved server can expire; re-run `jjv sync --wait` when the core won't start.
- Tied to the installed app binary. An app update can change the core's interface and
  require a rebuild.
- `jjv export` works only for a node that also carries a standard outbound; a
  purely-masked node cannot be expressed as a link or sing-box config.
- The proxy listens on loopback with no auth. Don't bind it to a public address.

## Scope

For personal use with your own JumpJump account on your own machine.
