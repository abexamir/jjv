<p align="center">
  <img src="docs/logo.svg" alt="" width="128">
</p>
<h1 align="center">jjv</h1>
<p align="center">An unofficial command-line client for JumpJump VPN, in one binary.</p>
<p align="center">
  <a href="https://github.com/abexamir/jjv/actions/workflows/build.yml"><img src="https://github.com/abexamir/jjv/actions/workflows/build.yml/badge.svg?branch=main" alt="Build status"></a>
  <a href="https://github.com/abexamir/jjv/releases/latest"><img src="https://img.shields.io/github/v/release/abexamir/jjv" alt="Latest release"></a>
</p>

Log in, pick a server, and get a local proxy with your own split-routing rules.

- Runs on macOS, Linux and Windows. The official app is not needed.
- Serves SOCKS5 and HTTP on one local port.
- Tests servers with real traffic before connecting, and picks the fastest.
- Moves to a backup server by itself when the current one dies.
- Proxy mode: only programs you point at it use the tunnel, and system settings stay untouched.
- TUN mode, on macOS and Linux: the whole system uses the tunnel, DNS included.

## Install

On macOS and Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/abexamir/jjv/main/install.sh | sh
```

It checks the download and installs to `~/.local/bin`. `PREFIX` changes the location.

Or take a file from the [latest release](https://github.com/abexamir/jjv/releases/latest):

| System | File |
|---|---|
| macOS, Apple silicon | `jjv-darwin-arm64` |
| macOS, Intel | `jjv-darwin-amd64` |
| Linux, x86-64 | `jjv-linux-amd64` |
| Linux, ARM64 | `jjv-linux-arm64` |
| Windows, x86-64 | `jjv-windows-amd64.exe` |

- Make it executable with `chmod +x`. On macOS, also clear the quarantine flag of a browser
  download: `xattr -d com.apple.quarantine FILE`.
- To check that a file was built by this repo: `gh attestation verify FILE -R abexamir/jjv`.
- To build from a checkout with Go: `./build.sh`.

`jjv update` installs the newest release over the current binary.

The [`latest`](https://github.com/abexamir/jjv/releases/tag/latest) pre-release is built from
every push to `main`.

## Set up

```sh
jjv login                 # asks for the API keys once, then your account
jjv connect strasbourg
```

- The first login creates this machine's device identity. The API endpoints are built in.
- The API keys are `req_key`, `resp_key` and `crypto_key_hdr`. They are not in this repo. They
  are stored in `~/.config/jjv/crypto.json`, or set `JJV_REQ_KEY`, `JJV_RESP_KEY` and
  `JJV_CRYPTO_KEY_HDR`.
- If login reports error `43004`, update jjv or set `JJV_APP_VER` to a newer app version.
- An `apiconfig.json` in `~/.config/jjv` adds endpoints that are tried before the built-in ones.

To copy a working setup to another machine, on any system:

```sh
jjv bundle export setup.json      # there
jjv bundle import setup.json      # here
jjv up
```

The bundle holds your session, device identity, server credentials and API keys. Keep it private
and delete it afterwards. `--tunnel-only` leaves out the account session and API keys.

## Everyday use

```sh
jjv servers germany       # list servers, optionally filtered
jjv ping germany          # test servers with real traffic, fastest first
jjv connect strasbourg    # connect by name or code
jjv connect --fastest     # test everything and take the fastest; add a filter to narrow it
jjv connect               # refetch the current server, e.g. when it has expired
jjv up / down / restart / status
jjv test                  # compare your IP with and without the proxy
jjv autostart on          # start at login
eval "$(jjv env)"         # point this shell's tools at the proxy
```

- `connect` keeps the current tunnel if the new server doesn't answer. `--force` skips the test.
- While up, the tunnel sends a small request to Cloudflare through the server every 20 seconds.
  After two failures it moves to the fastest backup in the same location. `jjv status` shows it.
- `NO_COLOR=1` turns colors off.

The proxy listens on `127.0.0.1:1080`. `--port` and `--listen` change that and are remembered.
It has no password, so don't bind it to a public address.

Let the proxy look up hostnames, or local DNS can still block or leak them:

```sh
curl -x socks5h://127.0.0.1:1080 https://example.com
```

In Firefox, turn on "Proxy DNS when using SOCKS v5".

Tab completion, for `~/.zshrc` (after `compinit`) or `~/.bashrc`:

```sh
eval "$(jjv completion zsh)"      # or bash
```

For fish: `jjv completion fish > ~/.config/fish/completions/jjv.fish`.

`jjv help` lists every command.

## Whole-system tunnel

```sh
jjv mode tun      # everything goes through the tunnel; asks for your password
jjv up            # if it was down
jjv mode proxy    # back to the local proxy
```

- Run `jjv` as yourself, not with `sudo`. Only the tunnel process gets root. `jjv down` needs no
  password.
- DNS goes through the tunnel. Names that only your local network knows don't resolve.
- Local networks stay direct. Split-routing rules work as in proxy mode.
- IPv6 is refused, so that nothing bypasses the tunnel; programs fall back to IPv4.
- `jjv down`, or a crash, returns the network to normal. It is not a kill switch: after a crash,
  traffic goes out directly.
- Turn other VPNs off first. `jjv autostart` works only in proxy mode. Windows has no TUN mode.

## Split routing

The first matching rule wins. Run `jjv restart` to apply changes.

```sh
jjv geo                               # download geoip/geosite data (once, or to update)
jjv rule proxy geosite:netflix
jjv rule direct geoip:ir example.com
jjv rule default direct               # only proxy what's listed
jjv rule list
```

Targets: a domain, an IP or range, `geosite:`, `geoip:`, `full:`, `keyword:`, `regexp:`.

## Files

- `~/.config/jjv/` — settings, servers, session, device identity, keys (mode `0600`).
- `~/.local/state/jjv/` — pidfile, generated config, `xray.log`.
- `~/.local/share/jjv/assets/` — geo data.

Windows uses `%APPDATA%\jjv` and `%LOCALAPPDATA%\jjv`. `JJV_CONFIG`, `JJV_STATE` and
`JJV_SHARE` override each.

## About

- For personal use with your own JumpJump account. Not affiliated with JumpJump VPN.
- jjv is under the [MIT license](LICENSE).
- The tunnel is a patched [Xray-core](https://github.com/XTLS/Xray-core), under
  [MPL 2.0](third_party/xray-core/LICENSE). [docs/PROTOCOL.md](docs/PROTOCOL.md) explains the
  patch.
