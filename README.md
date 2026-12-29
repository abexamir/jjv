# jjv

A command-line client for JumpJump VPN in one binary. Log in, pick a server, and get a local
proxy (SOCKS5 and HTTP on one port) with your own split-routing rules. No app, no
system-wide VPN.

## Install

Take the binary for your system from the [releases](../../releases), or build it (needs Go):

```sh
./build.sh          # installs to ~/.local/bin/jjv
```

On macOS, clear the quarantine flag of a browser download:
`xattr -d com.apple.quarantine jjv`.

## Set up

jjv needs three things in `~/.config/jjv`: a device identity, the API endpoints, and the API
keys (`crypto.json` with `req_key`, `resp_key`, `crypto_key_hdr`).

- **From a machine that already works** (any system):

  ```sh
  jjv bundle export setup.json      # there
  jjv bundle import setup.json      # here
  jjv up
  ```

  The bundle holds your session, server credentials and API keys. Keep it private and delete
  it afterwards. `--tunnel-only` leaves out the account session and API keys.
- **From the macOS app:** open the app once, add `crypto.json`, then run `jjv bootstrap` and
  `jjv login`.

## Everyday use

```sh
jjv servers germany       # list servers, optionally filtered
jjv connect frankfurt     # connect by name or code
jjv connect               # refetch the current server, e.g. when it has expired
jjv up / down / restart / status
jjv test                  # compare your IP with and without the proxy
jjv autostart on          # start at login
eval "$(jjv env)"         # point this shell's tools at the proxy
```

The proxy listens on `127.0.0.1:1080`. `--port` and `--listen` change that and are remembered.
It has no password, so don't bind it to a public address.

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

For personal use with your own JumpJump account.
