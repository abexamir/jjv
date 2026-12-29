// jjv-api — pure-Go signed-API client for JumpJump VPN. Replaces the proprietary
// jjv-core for the control plane (login / data / getNodesV2). Cross-platform, CGO-free.
//
// Protocol (reverse-engineered, verified): body = IV(16) || AES-256-CBC(PKCS7(BE64(unixSec)||payload)).
// Request and response use different fixed keys. Responses may be brotli-compressed.
// Keys are proprietary app secrets and are NOT compiled in: they are read from the
// environment (JJV_REQ_KEY, JJV_RESP_KEY, JJV_CRYPTO_KEY_HDR) so this source stays secret-free.
//
// Usage: jjv-api <apiconfig.json> <req.json>
//   req.json: {"apiGroup":"xapi","urlSubPath":"/api/v1.0/data","method":"POST",
//              "timeout":30000,"bodyContent":"<json string>"}
// Output (stdout): {"response":{"statusCode":200,"bodyContent":"<decrypted json string>"}}
package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
)

const userAgent = "req/v3 (https://github.com/imroc/req)"

func must(cond bool, msg string) {
	if !cond {
		fmt.Fprintln(os.Stderr, "jjv-api: "+msg)
		os.Exit(1)
	}
}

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

// encrypt builds IV || AES-256-CBC(PKCS7(BE64(now) || payload)).
func encrypt(key, payload []byte) ([]byte, error) {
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

// decrypt reverses encrypt; drops the 8-byte timestamp. If isBrotli, decompresses.
func decrypt(key, body []byte, isBrotli bool) ([]byte, error) {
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
		return nil, fmt.Errorf("plaintext too short")
	}
	payload := pt[8:]
	if isBrotli {
		r := brotli.NewReader(bytes.NewReader(payload))
		out, err := io.ReadAll(r)
		if err != nil {
			return nil, fmt.Errorf("brotli: %w", err)
		}
		return out, nil
	}
	return payload, nil
}

type apiConfig struct {
	ApiGroupUrls map[string][]string `json:"apiGroupUrls"`
}

type apiReq struct {
	ApiGroup    string `json:"apiGroup"`
	UrlSubPath  string `json:"urlSubPath"`
	Method      string `json:"method"`
	Timeout     int    `json:"timeout"`
	BodyContent string `json:"bodyContent"`
}

func main() {
	must(len(os.Args) == 3, "usage: jjv-api <apiconfig.json> <req.json>")
	reqKey := []byte(os.Getenv("JJV_REQ_KEY"))
	respKey := []byte(os.Getenv("JJV_RESP_KEY"))
	cryptoHdr := os.Getenv("JJV_CRYPTO_KEY_HDR")
	must(len(reqKey) == 32 && len(respKey) == 32 && cryptoHdr != "",
		"set JJV_REQ_KEY (32B), JJV_RESP_KEY (32B), JJV_CRYPTO_KEY_HDR")

	cfgRaw, err := os.ReadFile(os.Args[1])
	must(err == nil, fmt.Sprintf("read apiconfig: %v", err))
	var cfg apiConfig
	must(json.Unmarshal(cfgRaw, &cfg) == nil, "parse apiconfig")

	reqRaw, err := os.ReadFile(os.Args[2])
	must(err == nil, fmt.Sprintf("read req: %v", err))
	var rq apiReq
	must(json.Unmarshal(reqRaw, &rq) == nil, "parse req")

	urls := cfg.ApiGroupUrls[rq.ApiGroup]
	must(len(urls) > 0, "no urls for apiGroup "+rq.ApiGroup)
	method := rq.Method
	if method == "" {
		method = "POST"
	}
	timeout := rq.Timeout
	if timeout <= 0 {
		timeout = 30000
	}

	body, err := encrypt(reqKey, []byte(rq.BodyContent))
	must(err == nil, fmt.Sprintf("encrypt: %v", err))
	device, err := encrypt(reqKey, []byte("{}"))
	must(err == nil, fmt.Sprintf("device token: %v", err))
	devHdr := b64(device)

	client := &http.Client{Timeout: time.Duration(timeout)*time.Millisecond + 10*time.Second}
	var lastErr string
	for _, base := range urls {
		u := strings.TrimRight(base, "/") + rq.UrlSubPath
		req, err := http.NewRequest(method, u, bytes.NewReader(body))
		if err != nil {
			lastErr = err.Error()
			continue
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("X-Nl-Crypto-Key", cryptoHdr)
		req.Header.Set("X-Nl-Device", devHdr)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			lastErr = err.Error()
			continue
		}
		isBr := strings.EqualFold(resp.Header.Get("X-Nl-Content-Encoding"), "br")
		plain, err := decrypt(respKey, raw, isBr)
		if err != nil {
			lastErr = fmt.Sprintf("decrypt %s: %v", u, err)
			continue
		}
		out := map[string]any{"response": map[string]any{
			"statusCode":  resp.StatusCode,
			"bodyContent": string(plain),
		}}
		enc := json.NewEncoder(os.Stdout)
		must(enc.Encode(out) == nil, "encode output")
		return
	}
	fmt.Fprintln(os.Stderr, "jjv-api: all urls failed: "+lastErr)
	os.Exit(1)
}

func b64(b []byte) string {
	const t = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var sb strings.Builder
	for i := 0; i < len(b); i += 3 {
		var n uint32
		k := 0
		for ; k < 3 && i+k < len(b); k++ {
			n |= uint32(b[i+k]) << (16 - 8*k)
		}
		sb.WriteByte(t[(n>>18)&63])
		sb.WriteByte(t[(n>>12)&63])
		if k > 1 {
			sb.WriteByte(t[(n>>6)&63])
		} else {
			sb.WriteByte('=')
		}
		if k > 2 {
			sb.WriteByte(t[n&63])
		} else {
			sb.WriteByte('=')
		}
	}
	return sb.String()
}
