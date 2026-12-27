# AGENTS.md

Guidance for AI agents working on `jjv`. Read this before changing code.

## What this is

A macOS CLI that reuses the installed JumpJump app's own VPN core to serve its servers
as a local SOCKS5 proxy with split routing. Two parts:

- `jjv.py` — the CLI (lifecycle, routing, export). Pure Python, stdlib only.
- `jjv-core.m` — a native host that loads the app's masked core and opens its SOCKS.

Data flow: `apps → jjv SOCKS :1080 (stock xray, split rules) → jjv-core (masked core) → server`.

## The core is a private fork — key facts

The app ships a closed Xray fork (built from `/Users/zhangxq/Work2023/x_sdk`) with a
`finalmask` obfuscation layer (salamander/noise/fragment/sudoku/mkcp/…). It is **not**
stock Xray and **not** reproducible from source. Servers reject stock Xray at the VMess
handshake. So we host the app's compiled core instead of reimplementing it.

The core is a gomobile library statically linked into the extension executable at:

```
/Applications/jumpjumpvpn.app/Contents/PlugIns/jumpjumpvpn.service.appex/Contents/MacOS/jumpjumpvpn.service
```

It is an `MH_EXECUTE`, but `dlopen()` on it succeeds and the Go runtime initializes on
the first gomobile call. `jjv-core.m` relies on this.

### Recovered interface (verified against `xray-26.9.9 singbox-1.14.3`)

gomobile funcs returning Go `error` are `BOOL F(..., NSError** err)`. Signatures:

- `XvpnmobilesdkInitGlobalLogger(NSString* jsonConfig, NSError**)` — JSON like
  `{"logLevel":"warning"}`. Empty string fails to parse. Must be called first.
- `XvpnmobilesdkInitProxyService(id support)` / `InitProxyConnector(id support)` — pass
  an object conforming to the SupportSet protocols below.
- `XvpnmobilesdkProxyConnectorStart(NSString* reqId, id support, NSString* optionsJSON, NSError**)`
  — the real entry point. Arg **order matters**: string, object, string, error. It runs
  the masked connect and fires `connectFinished`; on success the core's SOCKS is up.
- `XvpnmobilesdkProxyServiceStart(NSString*, NSError**)` — do **not** call directly
  (segfaults; it is driven internally by the connector).
- `XvpnmobilesdkProxyServiceIsRunning()` → BOOL.

SupportSet protocol methods jjv-core implements (ObjC selectors):
`fdConnProtect:(long)→BOOL` (return YES; no TUN), `logOutput:(NSString*)`,
`networkStatusChanged:(long)`, `shutdown:(long)`, and on the connector
`connectFinished:(NSString*)success:(BOOL)result:(NSString*)`.

### Two things the core needs at start

1. **Callbacks run on the host's run loop.** Call `ProxyConnectorStart` on a background
   `NSThread` and run `[[NSRunLoop currentRunLoop] run]` on the main thread. Do **not**
   use `dispatch_main()` — it parks the main thread and the core exits silently.
2. **Geo data in cwd.** The core loads `geoip.dat`/`geosite.dat` from the working
   directory (routing uses `geoip:private`). `jjv-core` `chdir`s to the assets dir.

### Connector options

The options JSON is the app's saved connect result
(`group.*.plist → vpn_connect_finished.result`) with `skipMeasure:true`. `jjv sync`
writes it to `~/.config/jjv/native/<node>.connopts.json` and the node's
`coreRuntimeEnvVars` to `<node>.env`, remapping the core's SOCKS to `CORE_PORT`
(15490) in both the env (`XVPN_INBOUNDS_SOCKS_PORT`) and each node's `coreConfig`
inbound (listen `127.0.0.1`).

## Build & test

```sh
./build.sh                               # rebuild xray + jjv-core, relink assets
python3 -c 'import ast,sys;ast.parse(open("jjv.py").read())'   # syntax check
jjv sync --wait && jjv up && jjv test    # end-to-end (needs the app + a live server)
```

A good run: `jjv test` shows a different country through the proxy. To debug a core
start failure, read `~/.local/state/jjv/core.out` and `core.log`; a failed connect's
reason comes back in the `connectFinished` result JSON (`errorMessage`).

When reverse-engineering more of the core: `nm -arch arm64 <appex>` for exported
`Xvpnmobilesdk*` symbols, ObjC runtime introspection for protocol signatures, and
`objdump --macho -d` to count a wrapper's string args (`go_seq_from_objc_string` calls)
and object args (`objc_storeStrong`).

## Safety / handling credentials

- This tool is for the user's own account on their own machine.
- Never print or commit secrets: the connect result, `coreConfig`, VMess/VLESS IDs,
  `userKey`, auth tokens, server IPs. Redact IPs and long tokens in any diagnostic
  output. `.gitignore` already excludes `~/.config/jjv` contents, but those live
  outside the repo anyway — keep it that way.
- When testing, treat the saved node as sensitive. Don't upload configs to pastebins or
  external services.

## App-independent API — PROVEN recipe

`jjv` logs in and fetches servers by driving the core's own API client — the app UI is
never launched. (The app *binary* is still needed; only its core speaks finalmask.)

Do **not** reimplement the API crypto in Python: the body is brotli+AES, the AES key
rides in `X-Nl-Crypto-Key`, requests are signed, and the server version-gates
(`43004`). The core does all of that internally.

### Entrypoints (on the dlopen'd core)

- `XvpnmobilesdkInitApiService(id support)` — pass-through; give it the `Sup` object.
- `BOOL XvpnmobilesdkApiServiceUpdateConfig(NSString* json, NSError**)` — seed with the
  app plist's `flutter.apiGroupConfig` verbatim (it has `apiGroupUrls`→{xapi,xlog,xrouter},
  `fallbackApiGroupUrls`, timeouts) plus `deviceId`. Returns 1.
- `NSString* XvpnmobilesdkApiServiceCallApi(NSString* reqJson, NSError**)` — the call.
  Returns `{response:{statusCode,bodyContent,headers,...}, results:[...], error}`. The
  API payload is inside `response.bodyContent` as a JSON string.

### The CallApiConfig envelope (this was the crux)

The request is an `ApiServiceCallApiConfig`, **not** the raw payload. Fields:

- `apiGroup` — `"xapi"` for login/data/config/status; `"xrouter"` for getNodesV2.
- `urlSubPath` — the path, e.g. `"/api/v1.0/login"` (NOT `apiPath`/`urlPath`).
- `method` — `"POST"`.
- `bodyContent` — **the actual API payload, JSON-stringified**. Spreading payload fields
  at the top level instead makes the server throw `50001`.
- `timeout`, `headers:{}`.
- Device identity, repeated at envelope level for header/signing: `deviceId`, `appVer`,
  `channel`, `lang`, `platform`, `productId`, `deviceModel`, `deviceOs`,
  `fingerprintRawDatas`, `routerUserGeo`.

### Payloads (go inside bodyContent)

Device identity block (reuse the installed app's — from the plist / a capture):
`{productId:10001, platform:"desktop-macos", channel:"apple", appVer, lang, deviceId,
deviceModel, deviceOs, deviceInfoV2:{countryCode,languageCode,timezone,timezoneCountry},
fingerprintRawDatas:{keychain,googleID,gsfID,mediaID,androidID}, routerUserGeo:{...},
useOtherVpn:false}`.

- **/api/v1.0/login** (xapi): device block + `username` + `password = md5(plaintext)`
  (lowercase hex). → `data.userConfig.{authorization, token, accountRole, serviceName,...}`.
- **/api/v1.0/data** (xapi): device block + `authorization`. → fresh `userConfig`
  (new authorization/token) + `userGeo` (has `accountKey`, `appServiceId`) + full
  `appConfig` (ntp addrs, directIps/Domains, proxyConnectorStartOptions incl.
  `routerApiFetchNodeCount`).
- **/api/v1.0/getNodesV2** (xrouter): device block + `authorization` +
  `routerUserGeo`=the fresh `userGeo` from /data (accountKey/appServiceId matter;
  a stale one → `500`) + `callID` (any unique string) + `fetchCount` (=4) +
  `groupParam` = the chosen group's `param` string (from `flutter.groupInfos[i].group`;
  wrong value → `52004 Group not exist`) + `clientConfig`
  `{inboundsSocksPort, inboundsDirectSocksPort, outboundsByedpiSocksPort,
  outboundsDnsttPorts:[], logLevel, platformOs:"macos", routingCountryCode, routingMode,
  sniffingDomainsExcluded:[], supportSniffOverrideDestination}`. → `data.nodes[]`, each
  `{id, nodeId, type, coreType, coreConfig, coreRuntimeEnvVars}` — exactly the
  `ProxyConnectorStart` options + env for native connect.

Groups: `flutter.groupInfos` (cached, ~291) → each `group` has
`{id, name, code, param, country, memberLevel, ...}`. `param` is the getNodesV2 selector.
Observed error codes: `50001` (payload at top level instead of bodyContent),
`52004` (bad groupParam), `500` (stale routerUserGeo), `51005` (bad password),
`43004` (stale appVer — only hit via a Python reimpl, not via the core).

### Wiring (done)

- `jjv-core api <config.json> <request.json>` runs one call (InitApiService →
  UpdateConfig → CallApi) and prints the response JSON.
- `jjv.py`: `api_call(group, subpath, payload)` builds the envelope and shells to it;
  `login` (md5 password → /login → session.json), `whoami`, `logout`, `connect <code>`
  (/data for fresh auth+geo → getNodesV2 for `group.param` → `save_api_node` →
  `start_core` + xray front), `bootstrap` (refresh API endpoints + device id from the
  app plist).
- Config in `~/.config/jjv`: `apiconfig.json` (UpdateConfig arg: apiGroupConfig +
  deviceId), `device.json` (device identity block), `session.json`
  (authorization/token/plan).
- `bootstrap` generates `device.json` wholly from the local machine + app: `deviceId`
  from `flutter.deviceId`, `appVer` = `CFBundleShortVersionString` with the dots removed
  (3.5.2 → 352; also `flutter.appVersionNew`), model/os/locale/tz from the system, and a
  locally-generated 32-hex `fingerprintRawDatas.keychain` (kept stable). The server keys
  the device on `deviceId`, not the fingerprint — login succeeds with a freshly generated
  fingerprint — so nothing from another machine is needed to fork.

Gotcha that cost time: `connect` must set `skipMeasure: true` in the connopts. The
connector builds channels from the config/env fine, but with measurement on it probes
each node's `measureUrl` (`*.listgoogle.com:8010`), unreachable from a censored network,
and aborts with `node measure error`. The requested SOCKS ports in `clientConfig` are
baked straight into each returned `coreConfig` (listen 127.0.0.1), so no port remap is
needed on the getNodesV2 path.

Build path: extend `jjv-core.m` with an `api` job mode (InitApiService → UpdateConfig →
CallApi → print response), iterate the UpdateConfig/CallApi schema live until
`/data` returns groups, then `/getNodesV2`, then turn the result into connector options
and feed the existing native connect. Handle captcha by handing it to the user; never
store the password.

Reference RE artifacts from a prior session (crypto scheme, decrypted captures, the
`X-Nl-*` headers) were under `…/opencode/jjv-re` — transient, may be gone.
