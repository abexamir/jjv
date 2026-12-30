# JumpJump VMess handshake

Premium nodes use vmess over WebSocket with `security=none`. They differ from stock Xray-core
v26.9.9 in one place: the VMess-AEAD request header. It travels as WebSocket early data (path
`?ed=2560`, base64url in the `Sec-WebSocket-Protocol` header). `third_party/vmess-jjv.patch`
implements the difference.

## Header wire layout (identical structure to stock VMess-AEAD)
```
[0:16]   authid           = the raw 16-byte vmess UUID, PLAINTEXT   (stock: AES(KDF(cmdKey),time))
[16:34]  encLength (18)   = AES-128-GCM( key=lenKey, iv=lenIV, aad=authid ) of uint16 BE L
[34:42]  connNonce (8)    = random
[42:..]  encHeader (L+16) = AES-128-GCM( key=hdrKey, iv=hdrIV, aad=authid ) of the L-byte command
```

## Key derivation
- **AEAD base key = the raw UUID (16 bytes)**  (stock uses cmdKey = md5(uuid ‖ "c48619fe-8f02-49e0-b9e9-edf763e17e21"))
- **KDF authid-param = the UUID**, **AAD = the UUID**
- KDF itself is stock VMess nested-HMAC-SHA256 with salt "VMess AEAD KDF":
  - lenKey = KDF16(uuid, "VMess Header AEAD Key_Length",  authid, connNonce)
  - lenIV  = KDF  (uuid, "VMess Header AEAD Nonce_Length", authid, connNonce)[:12]
  - hdrKey = KDF16(uuid, "VMess Header AEAD Key",          authid, connNonce)
  - hdrIV  = KDF  (uuid, "VMess Header AEAD Nonce",         authid, connNonce)[:12]

## Command plaintext

This is what the official client sends (L = 38 + padLen + 4 bytes). jjv strips `mux` and sends
the stock command with a target address instead, which the servers also accept.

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
[last 4] fnv1a-32(all preceding command bytes)
```
