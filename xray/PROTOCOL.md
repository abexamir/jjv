# JumpJump fork VMess handshake — reverse-engineered spec (verified)

The premium nodes use **vmess + ws + mux, security=none** (stock xray config shape). The ONLY
proprietary delta vs stock xray-core 26.9.9 is a modified VMess-AEAD request header, carried as
WebSocket early-data (path `?ed=2560` → base64url in the `Sec-WebSocket-Protocol` header).
Everything else (ws transport, decoy headers, mux framing, vmess body stream) is stock.

## Header wire layout (identical structure to stock VMess-AEAD)
```
[0:16]   authid           = the raw 16-byte vmess UUID, PLAINTEXT   (stock: AES(KDF(cmdKey),time))
[16:34]  encLength (18)   = AES-128-GCM( key=lenKey, iv=lenIV, aad=authid ) of uint16 BE L
[34:42]  connNonce (8)    = random
[42:..]  encHeader (L+16) = AES-128-GCM( key=hdrKey, iv=hdrIV, aad=authid ) of the L-byte command
```

## Key derivation — the two real changes
- **AEAD base key = the raw UUID (16 bytes)**  (stock uses cmdKey = md5(uuid ‖ "c48619fe-8f02-49e0-b9e9-edf763e17e21"))
- **KDF authid-param = the UUID**, **AAD = the UUID**
- KDF itself is stock VMess nested-HMAC-SHA256 with salt "VMess AEAD KDF":
  - lenKey = KDF16(uuid, "VMess Header AEAD Key_Length",  authid, connNonce)
  - lenIV  = KDF  (uuid, "VMess Header AEAD Nonce_Length", authid, connNonce)[:12]
  - hdrKey = KDF16(uuid, "VMess Header AEAD Key",          authid, connNonce)
  - hdrIV  = KDF  (uuid, "VMess Header AEAD Nonce",         authid, connNonce)[:12]

## Command plaintext (L bytes = 38 + padLen + 4)
```
[0]      version          = 0x01
[1:17]   requestBodyIV    (random 16)
[17:33]  requestBodyKey   (random 16)
[33]     responseHeader V (random)
[34]     option           = 0x0d   (ChunkStream 0x01 | ChunkMasking 0x04 | GlobalPadding 0x08)
[35]     (padLen<<4)|sec  ; security low-nibble = 0x03 (AES-128-GCM); padLen 0..15 random
[36]     reserved         = 0x00
[37]     command          = 0x03   (CUSTOM: "mux", NO address — stock mux uses cmd=1 to v1.mux.cool:9527)
[38 : 38+padLen]  random padding
[last 4] fnv1a-32(all preceding command bytes)   <-- verified MATCH on 3 samples
```
The omitted address (stock sends addrType+v1.mux.cool+port) is the ~32-byte size reduction.

## Body stream (after header) + mux
Presumed stock: vmess AES-128-GCM chunk stream (option 0x0d → chunk+masking+global-padding),
keyed by requestBodyKey/IV; mux frames inside target the real destination. These are the fork's
open-source deps (xray mux / sing-mux). To be confirmed during the build/connect test.

## Native-Linux build plan
Fork xray-core v26.9.9 and patch proxy/vmess (encoding/aead):
1. authid emitted = raw uuid (not AES(time))
2. AEAD header base key + KDF authid-param + AAD = raw uuid (not cmdKey)
3. request command = 0x03 with no address when the outbound is mux
Fetch node config/creds via the signed API (existing core, or reimplement xvpn-utils crypto later).
Validate connect on a trusted Linux host using ephemeral node creds only (no account login).

Decryptor that recovered this: vmdec/main.go (baseKey=uuid, authParam=uuid, AAD=uuid).
Captures: mc.{1,2,3}.c2s.bin ; stock comparison: stock2.1.c2s.bin ; core success: core.1.* .
