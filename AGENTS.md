# AGENTS.md

`jjv` is a standalone Go client for JumpJump VPN: signed-API control plane plus an embedded,
patched xray-core serving a local proxy with split routing.

## Layout

- `cmd/jjv` — the CLI. `up` launches the same binary detached as `__serve`.
- `internal/jjvapi` — API crypto, HTTP client, login / data / getNodesV2.
- `internal/dataplane` — builds the xray config and runs xray in-process.
- `internal/jjvconf` — paths and persisted state.
- `third_party/xray-core` — Xray-core v26.9.9 with `third_party/vmess-jjv.patch` applied.
  `docs/PROTOCOL.md` has the byte-level spec. To update xray, vendor the new version and
  reapply the patch.

## Build & test

```sh
go vet ./cmd/... ./internal/... && go test ./cmd/... ./internal/...
GOOS=windows go vet ./cmd/jjv && GOOS=linux go vet ./cmd/jjv
./build.sh
```

- Test without touching a live tunnel: set `JJV_CONFIG`, `JJV_STATE` and `JJV_SHARE` to a
  scratch directory, and use another `--port`. A node with a `freedom` outbound needs no server.
- `jjv test` should show another country through the proxy. The tunnel log is
  `~/.local/state/jjv/xray.log`.

- `scripts/test-tun.sh` tests TUN mode end to end. It takes over the network and needs passwordless
  sudo: run it in CI or a throwaway machine.

## Safety

- Never print or commit secrets: API keys, session tokens, node configs, UUIDs, IPs of
  VPN servers or your own machines. The repo is public.
- The vendor's API endpoints, IPs included, are public and live in
  `internal/jjvconf/endpoints.json`.
- The API keys live only in `~/.config/jjv/crypto.json` or `JJV_REQ_KEY` / `JJV_RESP_KEY` /
  `JJV_CRYPTO_KEY_HDR`.

## API

- Body: `IV(16) ‖ AES-256-CBC(PKCS7(BE64(unix_seconds) ‖ payload))`. Requests and responses use
  different fixed keys. The server rejects stale timestamps.
- `X-Nl-Content-Encoding: br` marks a brotli response. `X-Nl-Crypto-Key` is a constant tag.
  `X-Nl-Device` is `Encrypt("{}")`.
- Every payload carries the device block from `device.json`, which `jjv login` generates. Keep
  personal details such as the hostname out of it. The server keys on `deviceId`.
- `/api/v1.0/login` (xapi): `username`, `password` = lowercase md5 hex → `data.userConfig`.
- `/api/v1.0/data` (xapi): `authorization` → fresh `userConfig`, `userGeo`, `appConfig` and live
  groups in `groups.normal.list`.
- `/api/v1.0/getNodesV2` (xrouter): `authorization`, `routerUserGeo` = the fresh `userGeo`,
  `groupParam` = the group's `param`, `callID`, `fetchCount`, `clientConfig` → `data.nodes[]`
  with `coreType` and `coreConfig` (a JSON string).
- Errors: `50001` malformed payload, `52004` bad `groupParam`, `500` stale `routerUserGeo`,
  `51005` bad password, `43004` stale `appVer` (raise `DefaultAppVer`).

## Data plane

- Strip `mux` from node outbounds: the vendor's h2mux stalls upstream xray.
- `probe.go`: `Race` tests servers before connecting; `watch` does failover in the daemon by
  replacing the `proxy` outbound. Xray's own balancer needs a catch-all rule, which would stop
  `geoip:` rules from matching hostnames.
- TUN mode (`tun*.go`): only the daemon runs as root, started through `sudo jjv __launch`. The user
  stops it by removing its run config. Files it writes go back to the user (`GiveBack`).
- Every TUN system change must vanish with the process: routes belong to the interface, macOS DNS is
  a temporary `scutil` key, Linux DNS is a per-link `resolvectl` setting or a route to the
  nameserver.
- On macOS, never route `0.0.0.0/1`: it covers the default route's own address and cuts off the
  tunnel. `0.0.0.0/0` is split safely by the core.
- Only `coreType: xray` nodes with a vless/vmess/trojan/shadowsocks outbound are usable.
