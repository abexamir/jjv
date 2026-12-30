package jjvapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/abexamir/jjv/internal/jjvconf"
)

const userAgent = "req/v3 (https://github.com/imroc/req)"

var dialer = &net.Dialer{Timeout: 4 * time.Second}

// SetDialControl sets a hook for every API connection's socket. Call it before any request.
func SetDialControl(control func(network, address string, c syscall.RawConn) error) {
	dialer.Control = control
}

// transport gives up quickly on hosts that don't accept connections, so that Call moves on.
var transport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = dialer.DialContext
	t.TLSHandshakeTimeout = 6 * time.Second
	return t
}()

// Request is one signed API call. BodyContent is the JSON-stringified payload (the device
// identity block plus per-endpoint fields such as authorization or groupParam); the crypto
// and headers are added here.
type Request struct {
	ApiGroup    string // "xapi" (login/data) or "xrouter" (getNodesV2)
	UrlSubPath  string // e.g. "/api/v1.0/login"
	Method      string // defaults to POST
	TimeoutMS   int
	BodyContent string
}

// Response is a decoded API result: the HTTP status plus the parsed (decrypted) body.
type Response struct {
	StatusCode int
	Body       map[string]any
	Raw        string
}

// Success reports whether the API body's "success" field is true.
func (r Response) Success() bool {
	b, _ := r.Body["success"].(bool)
	return b
}

// ErrCode returns the business error code (e.g. "51005"), if any.
func (r Response) ErrCode() string {
	switch v := r.Body["errorCode"].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%.0f", v)
	}
	return ""
}

// ErrMsg returns the business error message, if any.
func (r Response) ErrMsg() string {
	s, _ := r.Body["errorMessage"].(string)
	if r.ErrCode() == "43004" {
		s += "; the server wants a newer app version: update jjv, or set JJV_APP_VER"
	}
	return s
}

// Call performs one signed API call through the pure-Go crypto path (no proprietary core).
// It tries each URL in the endpoint group in turn, then the fallback URLs — the API hosts
// rotate, so a single call can hit a dead one — and returns the first response that decrypts
// to a JSON object.
func Call(cfg jjvconf.ApiConfig, keys jjvconf.CryptoKeys, req Request) (Response, error) {
	urls := append([]string{}, cfg.ApiGroupUrls[req.ApiGroup]...)
	for _, u := range cfg.FallbackApiGroupUrls[req.ApiGroup] {
		if !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return Response{}, fmt.Errorf("no API endpoints for group %q", req.ApiGroup)
	}
	method := req.Method
	if method == "" {
		method = "POST"
	}
	timeout := req.TimeoutMS
	if timeout <= 0 {
		timeout = 30000
	}

	client := &http.Client{Transport: transport, Timeout: time.Duration(timeout)*time.Millisecond + 10*time.Second}
	var lastErr string
	for _, base := range urls {
		// Encrypt per attempt: the server rejects a stale timestamp, and earlier dead hosts
		// may have used up a full timeout each.
		body, err := Encrypt([]byte(keys.ReqKey), []byte(req.BodyContent))
		if err != nil {
			return Response{}, fmt.Errorf("encrypt: %w", err)
		}
		// X-Nl-Device is just Encrypt("{}") — a per-request encrypted-timestamp token, not
		// the real device fingerprint (the identity travels inside bodyContent).
		device, err := Encrypt([]byte(keys.ReqKey), []byte("{}"))
		if err != nil {
			return Response{}, fmt.Errorf("device token: %w", err)
		}
		u := strings.TrimRight(base, "/") + req.UrlSubPath
		httpReq, err := http.NewRequest(method, u, bytes.NewReader(body))
		if err != nil {
			lastErr = err.Error()
			continue
		}
		httpReq.Header.Set("User-Agent", userAgent)
		httpReq.Header.Set("Content-Type", "application/octet-stream")
		httpReq.Header.Set("Accept-Encoding", "identity")
		httpReq.Header.Set("X-Nl-Crypto-Key", keys.CryptoKeyHdr)
		httpReq.Header.Set("X-Nl-Device", base64.StdEncoding.EncodeToString(device))

		resp, err := client.Do(httpReq)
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
		plain, err := Decrypt([]byte(keys.RespKey), raw, isBr)
		if err != nil {
			lastErr = fmt.Sprintf("decrypt %s: %v", u, err)
			continue
		}
		var parsed map[string]any
		if err := json.Unmarshal(plain, &parsed); err != nil || parsed == nil {
			lastErr = fmt.Sprintf("%s: HTTP %d with an unreadable body", u, resp.StatusCode)
			continue
		}
		return Response{StatusCode: resp.StatusCode, Body: parsed, Raw: string(plain)}, nil
	}
	return Response{}, fmt.Errorf("all API endpoints failed: %s", lastErr)
}

// CallJSON is Call for a payload marshalled from a Go map.
func CallJSON(cfg jjvconf.ApiConfig, keys jjvconf.CryptoKeys, apiGroup, urlSubPath string, payload map[string]any) (Response, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return Response{}, err
	}
	return Call(cfg, keys, Request{ApiGroup: apiGroup, UrlSubPath: urlSubPath, BodyContent: string(b)})
}
