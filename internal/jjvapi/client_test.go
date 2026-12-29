package jjvapi

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"

	"github.com/abexamir/jjv/internal/jjvconf"
)

var testKeys = jjvconf.CryptoKeys{
	ReqKey: strings.Repeat("q", 32), RespKey: strings.Repeat("p", 32), CryptoKeyHdr: "test"}

func TestCryptoRoundTrip(t *testing.T) {
	key := []byte(testKeys.ReqKey)
	for _, n := range []int{0, 1, 7, 8, 9, 1000} {
		want := bytes.Repeat([]byte("x"), n)
		ct, err := Encrypt(key, want)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decrypt(key, ct, false)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("len %d: got %q, %v", n, got, err)
		}
	}
}

func TestDecryptBrotli(t *testing.T) {
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	io.WriteString(w, `{"a":1}`)
	w.Close()
	ct, err := Encrypt([]byte(testKeys.RespKey), buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decrypt([]byte(testKeys.RespKey), ct, true)
	if err != nil || string(got) != `{"a":1}` {
		t.Fatalf("got %q, %v", got, err)
	}
}

func server(t *testing.T, h http.HandlerFunc) string {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

// A dead primary, then one answering garbage, must not stop the fallback being reached.
func TestCallFallsThroughBadHosts(t *testing.T) {
	garbage := server(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "<html>blocked</html>", http.StatusForbidden)
	})
	notJSON := server(t, func(w http.ResponseWriter, _ *http.Request) {
		b, _ := Encrypt([]byte(testKeys.RespKey), []byte("nope"))
		w.Write(b)
	})
	good := server(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req, err := Decrypt([]byte(testKeys.ReqKey), raw, false)
		if err != nil || string(req) != `{"hello":"world"}` || r.URL.Path != "/api/x" {
			t.Errorf("request: %q %s %v", req, r.URL.Path, err)
		}
		b, _ := Encrypt([]byte(testKeys.RespKey), []byte(`{"success":true}`))
		w.Write(b)
	})
	cfg := jjvconf.ApiConfig{
		ApiGroupUrls:         map[string][]string{"xapi": {"http://127.0.0.1:1", garbage, notJSON}},
		FallbackApiGroupUrls: map[string][]string{"xapi": {good}},
	}
	resp, err := CallJSON(cfg, testKeys, "xapi", "/api/x", map[string]any{"hello": "world"})
	if err != nil || !resp.Success() {
		t.Fatalf("got %+v, %v", resp, err)
	}
	cfg.FallbackApiGroupUrls = nil
	if _, err := CallJSON(cfg, testKeys, "xapi", "/api/x", nil); err == nil {
		t.Fatal("want an error when every host is bad")
	}
}

func TestExtractOutboundPrefersTagged(t *testing.T) {
	node := map[string]any{
		"coreType": "xray",
		"coreConfig": `{"outbounds":[{"protocol":"freedom","tag":"d"},
			{"protocol":"vless","tag":"a"},{"protocol":"vmess","tag":"b"}]}`,
		"coreRuntimeEnvVars": map[string]any{"XVPN_OUTBOUNDS_PROXY_TAGS": "x,b"},
	}
	if o, ok := ExtractOutbound(node); !ok || o["tag"] != "b" {
		t.Fatalf("got %v", o)
	}
	delete(node, "coreRuntimeEnvVars")
	if o, ok := ExtractOutbound(node); !ok || o["tag"] != "a" {
		t.Fatalf("got %v", o)
	}
	node["coreType"] = "sing-box"
	if _, ok := ExtractOutbound(node); ok {
		t.Fatal("sing-box node accepted")
	}
}
