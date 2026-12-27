# Signed API — reverse-engineering notes (envelope mapped; one secret pending)

The signed API is what `jjv login` / `getNodesV2` use. jjv currently drives the platform core
for it (the core speaks the envelope). To make a client fully self-contained (no platform core,
e.g. on Linux), the envelope must be reimplemented. Most of it is mapped; one piece remains.

## Transport & endpoints
- Groups in `apiconfig.json` → `apiGroupUrls`: `xapi` (HTTP), `xrouter`/`xlog` (HTTPS), each a
  list of URLs. login/`data` on `xapi`; `getNodesV2` on `xrouter`.
- HTTP client fingerprint: `User-Agent: req/v3 (https://github.com/imroc/req)` (the `req` fork in
  the core's deps); uTLS ClientHello presets (`HelloFirefox_*`, `HelloChrome_*`) for the HTTPS legs.
- `Content-Type: application/octet-stream` (request), `application/json` (response).

## Envelope (verified from a captured `xapi` exchange)
Request headers:
- `X-Nl-Crypto-Key`: base64 of **16 random bytes** — per-request, generated client-side, sent in
  the clear (NOT RSA-wrapped). Echoed back verbatim in the response.
- `X-Nl-Device`: base64 of 32 bytes — device fingerprint block.
- no signature header on the request.

Request body = AES-128 ciphertext of the (JSON) `CallApiConfig` payload. No compression
(wire size ≈ plaintext size). Block-aligned (multiple of 16).

Response headers:
- `X-Nl-Encrypted: true`, `X-Nl-Content-Encoding: br`.
- `X-Nl-Crypto-Key`: the **same** 16 bytes the request sent (symmetric, client-chosen key).
- `X-Nl-Response-Signature`: base64 of the literal string `NL-Server-Signature` — a **stub**, not
  a real signature. So responses are not cryptographically signed.

Response body = AES-128( brotli( JSON ) ), same key.

So: **no RSA, no real signing** — just AES-128 with a per-request key carried in the clear, and
brotli on responses.

## The one unknown: the AES key
The 16-byte `X-Nl-Crypto-Key` is **not** the AES key directly, and the key is **not** derivable
from it (or from `deviceId`) by the usual means — tested ECB/CBC/CTR/CFB/OFB/GCM with keys =
`key`, `md5(key)`, `sha256(key)[:16|32]`, `md5/sha(deviceId)`, `md5(key+deviceId)`, and all
UUID/hex constants harvested from the binary, with IVs = `key`/zero/`md5(key)`. None decrypt.

Conclusion: the AES key is a **fixed secret compiled into `xvpn-utils`** (with `X-Nl-Crypto-Key`
as the per-request IV/nonce). Recover it by one of:
1. **Runtime extraction** (reliable): hook the core's AES call (lldb/Frida on the macOS appex or
   the Windows `xvpnsdk.exe`) and dump the key/IV/plaintext during one `ApiServiceCallApi`.
2. **Decompilation**: locate the key constant / KDF in `xvpn-mobile-sdk/{api,http,utils}` in the
   core binary (symbol table is stripped; needs Ghidra/structural recovery).

Once the key (and its exact mode/IV rule) is known, the whole API client is a few dozen lines of
Go/Python: AES-128 encrypt the JSON body, set `X-Nl-Crypto-Key` (IV) + `X-Nl-Device`, POST, then
AES-decrypt + brotli-decompress the response. That removes the last dependency on the platform
core and makes Linux fully self-contained.
