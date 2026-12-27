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

## Open task: drop the app entirely (login + server list in-CLI)

Goal: `jjv` picks servers and logs in without ever launching the official app. (The app
*binary* is still needed — only its core speaks finalmask — but the app UI is not.)

Do **not** reimplement the API crypto in Python. The request body is brotli-compressed
then AES-encrypted, the AES key rides in the `X-Nl-Crypto-Key` header, requests are
signed, and the server rejects stale `appVer` (`errorCode 43004`). Reimplementing all of
that is a perpetual cat-and-mouse.

Instead drive the core's own API client, which does the crypto/signing/version/endpoint
rotation internally. Entrypoints (all on the dlopen'd core):

- `XvpnmobilesdkInitApiService(id support)` — pass-through; give it the `Sup` object.
- `BOOL XvpnmobilesdkApiServiceUpdateConfig(NSString* json, NSError**)` — seed with the
  app plist's `flutter.apiGroupConfig` (keys: `apiGroupUrls`→{xapi,xlog,xrouter},
  `fallbackApiGroupUrls`, timeouts) plus `deviceId`.
- `NSString* XvpnmobilesdkApiServiceCallApi(NSString* reqJson, NSError**)` — the generic
  call. Request fields (from the core's struct tags + a decrypted capture):
  `apiGroup` (e.g. "xapi"), `apiPath`, `method`, `params`/`body`, `headers`, `deviceId`,
  `userkey`, `platform`, `version`, `timeout`.
- Helpers if needed: `InitApiConfigLoader`/`ApiConfigLoaderStart` (resolve live
  endpoints), `InitNtpService`/`NtpServiceStart` (signing needs correct time),
  `GetIpInfo`, `DnsCryptoLookupIp`.

Endpoints (from the core's API-call logger): `/api/v1.0/{login,data,status,config,getNodesV2}`.

Reusable session already on disk (no login needed to start): the app plist holds
`flutter.userKey`, `flutter.authorization`, `flutter.deviceId`. So step 1 (server
selection) can work with the stored session; step 2 (fresh CLI login) is another
`CallApi` to `/login`.

Decrypted request plaintext schema (recovered via MITM, values redacted):

- `/login`  → `{username, password, productId:10001, platform:"desktop-macos",
  channel:"apple", appVer, lang, deviceId, deviceModel, deviceOs, deviceInfoV2:{countryCode,
  languageCode,timezone,timezoneCountry}, fingerprintRawDatas:{...}, routerUserGeo:{...},
  useOtherVpn}`
- `/data`   → same, minus username/password, plus `authorization`. Returns user state +
  available groups.
- `/getNodesV2` → selects a group and returns its nodes **with credentials** (the
  coreConfig that becomes `ProxyConnectorStart` options). Exact body not yet captured.

Build path: extend `jjv-core.m` with an `api` job mode (InitApiService → UpdateConfig →
CallApi → print response), iterate the UpdateConfig/CallApi schema live until
`/data` returns groups, then `/getNodesV2`, then turn the result into connector options
and feed the existing native connect. Handle captcha by handing it to the user; never
store the password.

Reference RE artifacts from a prior session (crypto scheme, decrypted captures, the
`X-Nl-*` headers) were under `…/opencode/jjv-re` — transient, may be gone.
