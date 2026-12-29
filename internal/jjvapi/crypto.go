// Package jjvapi is the pure-Go signed-API control plane for JumpJump VPN: the request-body
// crypto and the HTTP client that talks to the xapi/xrouter endpoints. It replaces the
// proprietary jjv-core for login / data / getNodesV2, so the CLI runs with no official
// client installed.
//
// The body crypto is reverse-engineered and verified byte-for-byte (see AGENTS.md):
//
//	Encrypt(payload) = IV(16) || AES-256-CBC( PKCS7( BE64(unixSec) || payload ) )
//
// Request and response use DIFFERENT fixed 32-byte keys; large responses are brotli-compressed
// and flagged with X-Nl-Content-Encoding: br. The keys are proprietary app secrets and are
// never compiled in — they are read from ~/.config/jjv/crypto.json or the JJV_* env vars.
package jjvapi

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/andybalholm/brotli"
)

func pkcs7Pad(b []byte, n int) []byte {
	p := n - len(b)%n
	return append(b, bytes.Repeat([]byte{byte(p)}, p)...)
}

func pkcs7Unpad(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	p := int(b[len(b)-1])
	if p < 1 || p > 16 || p > len(b) {
		return b
	}
	for _, c := range b[len(b)-p:] {
		if int(c) != p {
			return b
		}
	}
	return b[:len(b)-p]
}

// Encrypt builds IV(16) || AES-256-CBC(PKCS7(BE64(now) || payload)). A fresh random IV is
// used per call, and the timestamp must be current (the server rejects skewed nonces).
func Encrypt(key, payload []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pt := make([]byte, 8, 8+len(payload)+16)
	binary.BigEndian.PutUint64(pt, uint64(time.Now().Unix()))
	pt = append(pt, payload...)
	pt = pkcs7Pad(pt, 16)
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}
	ct := make([]byte, len(pt))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ct, pt)
	return append(iv, ct...), nil
}

// Decrypt reverses Encrypt: split the IV, CBC-decrypt, strip PKCS7, drop the 8-byte
// timestamp, and brotli-decompress the payload when isBrotli.
func Decrypt(key, body []byte, isBrotli bool) ([]byte, error) {
	if len(body) < 32 || (len(body)-16)%16 != 0 {
		return nil, fmt.Errorf("bad body length %d", len(body))
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	iv, ct := body[:16], body[16:]
	pt := make([]byte, len(ct))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(pt, ct)
	pt = pkcs7Unpad(pt)
	if len(pt) < 8 {
		return nil, errors.New("plaintext too short")
	}
	payload := pt[8:]
	if isBrotli {
		out, err := io.ReadAll(brotli.NewReader(bytes.NewReader(payload)))
		if err != nil {
			return nil, fmt.Errorf("brotli: %w", err)
		}
		return out, nil
	}
	return payload, nil
}