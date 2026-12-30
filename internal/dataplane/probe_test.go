package dataplane

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xtls/xray-core/core"

	"github.com/abexamir/jjv/internal/jjvconf"
)

// site answers probes with 204 and anything else with its name.
func site(t *testing.T, name string, delay time.Duration) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		if r.URL.Path == "/generate_204" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		io.WriteString(w, name)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// via is an outbound that sends everything to srv, standing in for a VPN server.
func via(srv *httptest.Server) map[string]any {
	return map[string]any{"protocol": "freedom",
		"settings": map[string]any{"redirect": strings.TrimPrefix(srv.URL, "http://")}}
}

func TestRace(t *testing.T) {
	dead := site(t, "dead", 0)
	dead.Close()
	got := Race([]map[string]any{
		via(dead), via(site(t, "slow", 150*time.Millisecond)), {"protocol": "bogus"},
		via(site(t, "fast", 0)), via(site(t, "too slow", 2*time.Second)),
	})
	if len(got) != 2 || got[0].Index != 3 || got[1].Index != 1 {
		t.Fatalf("got %+v", got)
	}
	if got := Race([]map[string]any{via(dead)}); len(got) != 0 {
		t.Fatalf("dead server: got %+v", got)
	}
}

func TestFailover(t *testing.T) {
	oldFile, oldInterval, oldRetry := jjvconf.FailoverFile, watchInterval, watchRetry
	defer func() { jjvconf.FailoverFile, watchInterval, watchRetry = oldFile, oldInterval, oldRetry }()
	jjvconf.FailoverFile = filepath.Join(t.TempDir(), "failover.json")
	watchInterval, watchRetry = 50*time.Millisecond, 10*time.Millisecond

	first, second := site(t, "first", 0), site(t, "second", 0)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := jjvconf.DefaultSettings()
	s.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	// With "direct" as the default, a swap must not send proxied traffic out directly.
	s.Default = "direct"
	s.Rules = []jjvconf.Rule{{Action: "proxy", Target: "example.com"}, {Action: "proxy", Target: "cloudflare.com"}}
	conf, err := BuildConfig(jjvconf.Node{Name: "n", Outbound: via(first), Backups: []map[string]any{via(second)}}, s)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(conf)
	c, err := loadConfig(b)
	if err != nil {
		t.Fatal(err)
	}
	server, err := core.New(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { watch(ctx, server, c); close(done) }()
	defer func() { cancel(); <-done }()

	proxy := &url.URL{Scheme: "socks5h", Host: hostport(s)}
	client := &http.Client{Timeout: 2 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	fetch := func() string {
		resp, err := client.Get("http://example.com/")
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	time.Sleep(200 * time.Millisecond)
	if got := fetch(); got != "first" {
		t.Fatalf("before: %q", got)
	}
	first.Close()
	deadline := time.Now().Add(10 * time.Second)
	for got := ""; got != "second"; got = fetch() {
		if got != "" {
			t.Fatalf("traffic went to %q", got)
		}
		if time.Now().After(deadline) {
			t.Fatal("did not switch")
		}
	}
	for range 100 { // the record is written just after the switch
		if f, ok := jjvconf.LoadFailover(); ok {
			if f.Server != 2 || f.Of != 2 {
				t.Errorf("recorded %+v", f)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("failover not recorded")
}

func hostport(s jjvconf.Settings) string { return net.JoinHostPort(s.Listen, strconv.Itoa(s.Port)) }
