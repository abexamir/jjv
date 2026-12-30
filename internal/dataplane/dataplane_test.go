package dataplane

import (
	"encoding/json"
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

func TestTunConfig(t *testing.T) {
	if !TunSupported {
		t.Skip("no TUN mode here")
	}
	s := jjvconf.DefaultSettings()
	s.Mode = jjvconf.ModeTun
	s.Rules = []jjvconf.Rule{{Action: "direct", Target: "10.0.0.0/8"}}
	conf, err := BuildConfig(jjvconf.Node{Name: "n", Outbound: map[string]any{"protocol": "freedom"}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(conf); err != nil {
		t.Fatal(err)
	}
	rules := conf["routing"].(map[string]any)["rules"].([]map[string]any)
	if rules[0]["outboundTag"] != "proxy" || rules[1]["outboundTag"] != "dns-out" || rules[len(rules)-1]["outboundTag"] != "block" {
		t.Errorf("rule order: %v", rules)
	}
	b, _ := json.Marshal(conf)
	if tunName(b) == "" {
		t.Error("the daemon would not see the TUN interface")
	}
}
