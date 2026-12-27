# xray-jjv — open-source data-plane core

JumpJump's premium servers run **plain xray** (vmess/vless + WebSocket + mux). They are *not*
reachable with stock xray-core only because of a small, proprietary tweak to the **vmess
request header**. `xray-jjv` is upstream **xray-core v26.9.9** plus exactly that tweak, so the
tunnel runs on an ordinary native binary — no proprietary core, no Wine, no Android/bionic
library. It builds for **linux/amd64, macOS and Windows** from one patch.

## Build

```sh
./build.sh                      # native host
GOOS=linux GOARCH=amd64 ./build.sh   # cross-compile, e.g. for a Linux box
```

Outputs `../bin/xray-jjv` and fetches `../assets/geoip.dat` + `geosite.dat`. `jjv` picks it up
automatically where no proprietary core is runnable (e.g. Linux); force it anywhere with
`JJV_DATAPLANE=xray`, or point `JJV_XRAY_CORE_BIN` at the binary.

## What the patch changes

Only the vmess request header, in two spots (`vmess-jjv.patch`); see `PROTOCOL.md` for the
byte-level spec and how it was recovered. Summary:

| | stock xray-core | JumpJump fork |
|---|---|---|
| authid (first 16 header bytes) | `AES(KDF(cmdKey), time‖rand‖crc)` | the **raw 16-byte UUID**, plaintext |
| AEAD base key / KDF authid-param / AAD | `cmdKey = md5(uuid‖magic)` | the **raw UUID** |
| mux request command | already `cmd=3` with no address when target is `v1.mux.cool` (just enable `mux`) | same |

Everything else — WebSocket transport (with the decoy `path`/`Cookie`/`X-Client-Id` headers
the server config supplies), the nested-HMAC VMess KDF, the AEAD layout, mux framing, and the
vmess body stream — is stock upstream.

## How jjv uses it

`jjv connect`/`sync` fetch a node's `coreConfig` (standard xray JSON) via the signed API. The
data-plane runs that config: `xray-jjv` opens the masked SOCKS on `127.0.0.1:15490`, and jjv's
front xray chains into it with your split-routing rules — identical wiring to the proprietary
core it replaces. jjv uses the first channel of the node (the fork's core load-balances
several; one carries traffic fine).

The signed **API** (login / getNodesV2) still needs the platform core today. On macOS/Windows
that core runs (directly or under Wine) to fetch configs, which `xray-jjv` then serves
natively. A fully self-contained Linux client additionally needs the API crypto reimplemented
(`xvpn-utils`); the data plane — the hard part — is done.
