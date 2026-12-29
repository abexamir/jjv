package jjvapi

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/abexamir/jjv/internal/jjvconf"
)

// ---- small JSON helpers (the API returns dynamic objects) ----

func jstr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%g", t)
	case json.Number:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", t)
	}
}

func jint(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		var n int
		fmt.Sscanf(t, "%d", &n)
		return n
	}
	return 0
}

func jmap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func jlist(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// Group is one server group the account can connect to (from /data or the app cache).
type Group struct {
	Code        string
	Name        string
	Country     string
	Param       string
	MemberLevel int
	Congestion  string
}

// ToGroup extracts the display fields from a raw group object.
func ToGroup(m map[string]any) Group {
	return Group{
		Code:        jstr(m["code"]),
		Name:        jstr(m["name"]),
		Country:     jstr(m["country"]),
		Param:       jstr(m["param"]),
		MemberLevel: jint(m["memberLevel"]),
		Congestion:  jstr(m["congestion"]),
	}
}

// LoginResult carries the fresh session from a successful /login.
type LoginResult struct {
	Session jjvconf.Session
	Groups  []Group
}

// Login authenticates (sending md5(password), per the API) and saves the session.
func Login(cfg jjvconf.ApiConfig, keys jjvconf.CryptoKeys, username, password string) (LoginResult, error) {
	var out LoginResult
	payload, err := jjvconf.DevicePayload(map[string]any{
		"username": username,
		"password": md5hex(password),
	})
	if err != nil {
		return out, err
	}
	resp, err := CallJSON(cfg, keys, "xapi", "/api/v1.0/login", payload)
	if err != nil {
		return out, err
	}
	if !resp.Success() {
		return out, fmt.Errorf("login failed (%s: %s)", resp.ErrCode(), resp.ErrMsg())
	}
	uc := jmap(jmap(resp.Body["data"])["userConfig"])
	if jstr(uc["authorization"]) == "" {
		return out, fmt.Errorf("login returned no authorization")
	}
	out.Session = sessionFromUserConfig(uc, username)
	if err := jjvconf.SaveSession(out.Session); err != nil {
		return out, err
	}
	return out, nil
}

func sessionFromUserConfig(uc map[string]any, fallbackUser string) jjvconf.Session {
	user := jstr(uc["username"])
	if user == "" {
		user = fallbackUser
	}
	return jjvconf.Session{
		Authorization:     jstr(uc["authorization"]),
		Token:             jstr(uc["token"]),
		Username:          user,
		AccountID:         jstr(uc["accountId"]),
		AccountRole:       jstr(uc["accountRole"]),
		MemberLevel:       jint(uc["memberLevel"]),
		ServiceName:       jstr(uc["serviceName"]),
		ServiceExpireTime: jstr(uc["serviceExpireTime"]),
	}
}

// Refresh is the result of a /data call: fresh auth + geo + app config + live groups.
type Refresh struct {
	Authorization string
	Geo           map[string]any
	AppCfg        map[string]any
	Groups        []Group
	Session       jjvconf.Session
}

// RefreshAuth calls /data for a fresh authorization token + userGeo + live groups, and
// updates the stored session. The live groups match the current appServiceId (the app's
// cached flutter.groupInfos can be stale).
func RefreshAuth(cfg jjvconf.ApiConfig, keys jjvconf.CryptoKeys) (Refresh, error) {
	var out Refresh
	sess, err := jjvconf.LoadSession()
	if err != nil {
		return out, fmt.Errorf("not logged in; run `jjv login`")
	}
	payload, err := jjvconf.DevicePayload(map[string]any{"authorization": sess.Authorization})
	if err != nil {
		return out, err
	}
	resp, err := CallJSON(cfg, keys, "xapi", "/api/v1.0/data", payload)
	if err != nil {
		return out, err
	}
	if !resp.Success() {
		return out, fmt.Errorf("session refresh failed (%s: %s); run `jjv login`",
			resp.ErrCode(), resp.ErrMsg())
	}
	data := jmap(resp.Body["data"])
	uc := jmap(data["userConfig"])
	if jstr(uc["authorization"]) == "" {
		return out, fmt.Errorf("session refresh returned no authorization; run `jjv login`")
	}
	out.Session = sessionFromUserConfig(uc, sess.Username)
	if err := jjvconf.SaveSession(out.Session); err != nil {
		return out, err
	}
	out.Authorization = jstr(uc["authorization"])
	out.Geo = jmap(data["userGeo"])
	if out.Geo == nil {
		out.Geo = map[string]any{}
	}
	out.AppCfg = jmap(data["appConfig"])
	if out.AppCfg == nil {
		out.AppCfg = map[string]any{}
	}
	normal := jmap(jmap(data["groups"])["normal"])
	for _, g := range jlist(normal["list"]) {
		if gm := jmap(g); gm != nil {
			out.Groups = append(out.Groups, ToGroup(gm))
		}
	}
	return out, nil
}

// GetNodes calls getNodesV2 (xrouter) for a group and returns the raw server nodes. Each
// node carries a coreType, a coreConfig (the xray config, as a JSON string) and runtime env.
func GetNodes(cfg jjvconf.ApiConfig, keys jjvconf.CryptoKeys, auth string, geo, appCfg map[string]any, groupParam string) ([]map[string]any, error) {
	ru := map[string]any{}
	for _, k := range []string{"ip", "countryCode", "region", "location", "isp",
		"ispLabel", "accountKey", "deviceid", "appServiceId"} {
		ru[k] = jstr(geo[k])
	}
	fetch := jint(jmap(jmap(appCfg["xvpnConfig"])["proxyConnectorStartOptions"])["routerApiFetchNodeCount"])
	if fetch <= 0 {
		fetch = 4
	}
	client := map[string]any{
		"inboundsSocksPort":               jjvconf.CorePort,
		"inboundsDirectSocksPort":         jjvconf.CorePort + 1,
		"outboundsByedpiSocksPort":        jjvconf.CorePort + 2,
		"outboundsDnsttPorts":             []any{},
		"logLevel":                        "warning",
		"platformOs":                      jjvconf.HostOS,
		"routingCountryCode":              jstr(geo["countryCode"]),
		"routingMode":                     "global",
		"sniffingDomainsExcluded":         []any{},
		"supportSniffOverrideDestination": true,
	}
	payload, err := jjvconf.DevicePayload(map[string]any{
		"authorization": auth,
		"routerUserGeo": ru,
		"groupParam":    groupParam,
		"callID":        fmt.Sprintf("jjv-%d", time.Now().UnixMilli()),
		"fetchCount":    fetch,
		"clientConfig":  client,
	})
	if err != nil {
		return nil, err
	}
	resp, err := CallJSON(cfg, keys, "xrouter", "/api/v1.0/getNodesV2", payload)
	if err != nil {
		return nil, err
	}
	if !resp.Success() {
		return nil, fmt.Errorf("fetch nodes failed (%s: %s)", resp.ErrCode(), resp.ErrMsg())
	}
	var nodes []map[string]any
	for _, n := range jlist(jmap(resp.Body["data"])["nodes"]) {
		if nm := jmap(n); nm != nil {
			nodes = append(nodes, nm)
		}
	}
	return nodes, nil
}

// CoreConfig parses a node's coreConfig, which the API sends as a JSON string (but tolerate
// an already-decoded object).
func CoreConfig(node map[string]any) (map[string]any, error) {
	switch v := node["coreConfig"].(type) {
	case map[string]any:
		return v, nil
	case string:
		var m map[string]any
		if err := json.Unmarshal([]byte(v), &m); err != nil {
			return nil, fmt.Errorf("parse coreConfig: %w", err)
		}
		return m, nil
	}
	return nil, fmt.Errorf("node has no coreConfig")
}

// ExtractOutbound pulls the plain proxy outbound from a getNodesV2 xray node so it
// runs on the embedded xray. It prefers an
// outbound whose tag is listed in XVPN_OUTBOUNDS_PROXY_TAGS, else the first proxy outbound.
// Returns nil if the node isn't a plain xray proxy (e.g. a sing-box node).
func ExtractOutbound(node map[string]any) (map[string]any, bool) {
	if jstr(node["coreType"]) != "xray" {
		return nil, false
	}
	cc, err := CoreConfig(node)
	if err != nil {
		return nil, false
	}
	env, _ := node["coreRuntimeEnvVars"].(map[string]any)
	ptags := map[string]bool{}
	for _, t := range splitNonEmpty(jstr(env["XVPN_OUTBOUNDS_PROXY_TAGS"])) {
		ptags[t] = true
	}
	var cand map[string]any
	for _, o := range jlist(cc["outbounds"]) {
		om := jmap(o)
		if om == nil {
			continue
		}
		proto := jstr(om["protocol"])
		if !containsProto(proto) {
			continue
		}
		if ptags[jstr(om["tag"])] {
			return om, true
		}
		if cand == nil {
			cand = om
		}
	}
	return cand, cand != nil
}

func containsProto(p string) bool {
	for _, pr := range jjvconf.ProxyProtocols {
		if pr == p {
			return true
		}
	}
	return false
}

func splitNonEmpty(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}
