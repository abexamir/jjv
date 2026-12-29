# Vendored: Xray-core v26.9.9 (patched for jjv)

This directory is [Xray-core](https://github.com/XTLS/Xray-core) **v26.9.9** with the
small `third_party/vmess-jjv.patch` applied (patch source: `../vmess-jjv.patch`,
rationale: `../../docs/PROTOCOL.md`). It is vendored here so `go build ./cmd/jjv` is
fully self-contained — the single binary embeds this data plane and needs no official
app or proprietary core.

The modifications are limited to three files and let the open-source data plane speak to
JumpJump's servers, which use a non-standard vmess request header:

| File | Change |
|---|---|
| `infra/conf/xray.go` | allow vless/trojan over ws **without TLS** (upstream rejects it) |
| `proxy/vmess/aead/encrypt.go` | vmess **authid is the raw UUID** in plaintext |
| `proxy/vmess/encoding/client.go` | vmess **AEAD base key is the raw UUID** |

Xray-core is **Mozilla Public License 2.0** (see `LICENSE`). The changes above are the
"modifications" under that license and are fully described by `third_party/vmess-jjv.patch`.