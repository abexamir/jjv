package dataplane

import (
	"testing"

	"github.com/abexamir/jjv/internal/jjvconf"
)

func TestRuleKind(t *testing.T) {
	for _, c := range []struct{ in, kind, matcher string }{
		{"Example.com", "domain", "domain:example.com"},
		{"*.example.com", "domain", "domain:example.com"},
		{"full:a.b", "domain", "full:a.b"},
		{"geosite:netflix", "domain", "geosite:netflix"},
		{"geoip:ir", "ip", "geoip:ir"},
		{"10.0.0.0/8", "ip", "10.0.0.0/8"},
		{"1.2.3.4", "ip", "1.2.3.4"},
		{"2001:db8::1", "ip", "2001:db8::1"},
	} {
		kind, m, err := RuleKind(c.in)
		if err != nil || kind != c.kind || m != c.matcher {
			t.Errorf("%s: got %s %s %v", c.in, kind, m, err)
		}
	}
	for _, bad := range []string{"", "a b", "http://x.com/"} {
		if _, _, err := RuleKind(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBuildConfigIsAcceptedByCore(t *testing.T) {
	node := jjvconf.Node{Name: "n", Outbound: map[string]any{"protocol": "freedom", "mux": map[string]any{"enabled": true}}}
	s := jjvconf.DefaultSettings()
	s.Default = "direct"
	s.Rules = []jjvconf.Rule{{Action: "proxy", Target: "keyword:tube"}, {Action: "block", Target: "1.2.3.4"}}
	conf, err := BuildConfig(node, s)
	if err != nil {
		t.Fatal(err)
	}
	outs := conf["outbounds"].([]map[string]any)
	if outs[0]["tag"] != "direct" {
		t.Errorf("default outbound is %v", outs[0]["tag"])
	}
	if outs[1]["mux"] != nil || node.Outbound["mux"] == nil {
		t.Error("mux must be stripped from the config and left on the node")
	}
	if err := Validate(conf); err != nil {
		t.Error(err)
	}
	s.Rules = []jjvconf.Rule{{Action: "proxy", Target: "regexp:("}}
	if conf, err = BuildConfig(node, s); err != nil {
		t.Fatal(err)
	}
	if Validate(conf) == nil {
		t.Error("bad regexp accepted")
	}
}

func TestBuildConfigRejectsMaskedNode(t *testing.T) {
	n := jjvconf.Node{Name: "n", Native: true}
	if _, err := BuildConfig(n, jjvconf.DefaultSettings()); err == nil {
		t.Fatal("masked node accepted")
	}
}
