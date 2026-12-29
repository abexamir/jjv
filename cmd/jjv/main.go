// Command jjv is a standalone, dependency-free CLI client for JumpJump VPN: log in, list
// servers, and run a server as a local SOCKS5 proxy with split routing — all without the
// official app or its proprietary core. The control plane is the pure-Go signed-API client
// (internal/jjvapi); the tunnel runs on the embedded, patched xray-core (internal/dataplane).
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/abexamir/jjv/internal/dataplane"
	"github.com/abexamir/jjv/internal/jjvapi"
	"github.com/abexamir/jjv/internal/jjvconf"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "login":
		err = cmdLogin(args)
	case "whoami":
		err = cmdWhoami(args)
	case "logout":
		err = cmdLogout(args)
	case "servers":
		err = cmdServers(args)
	case "connect":
		err = cmdConnect(args)
	case "up":
		err = cmdUp(args)
	case "down":
		err = cmdDown(args)
	case "restart":
		err = cmdRestart(args)
	case "status":
		err = cmdStatus(args)
	case "test":
		err = cmdTest(args)
	case "use":
		err = cmdUse(args)
	case "nodes":
		err = cmdNodes(args)
	case "__serve": // hidden: the in-process tunnel daemon
		err = cmdServe(args)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "jjv: unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "jjv: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `jjv — standalone JumpJump VPN client

usage:
  jjv login [--user EMAIL] [--password PW]   authenticate
  jjv whoami                                 show the logged-in account
  jjv logout                                 forget the session
  jjv servers [FILTER]                       list available server groups
  jjv connect CODE                           fetch a server and make it the selected node
  jjv up [--port N] [--listen ADDR]          start the SOCKS5 proxy (daemon)
  jjv down                                   stop the proxy
  jjv restart                                restart the proxy
  jjv status                                 show proxy + account state
  jjv test                                   compare egress with and without the proxy
  jjv use NODE                               select a saved node
  jjv nodes                                  list saved nodes
`)
}

// loadAPI loads the API endpoints + crypto keys needed for control-plane calls.
func loadAPI() (jjvconf.ApiConfig, jjvconf.CryptoKeys, error) {
	cfg, err := jjvconf.LoadApiConf()
	if err != nil {
		return cfg, jjvconf.CryptoKeys{}, fmt.Errorf("no API config; run `jjv bootstrap` or import a bundle: %w", err)
	}
	keys, err := jjvconf.LoadCrypto()
	if err != nil {
		return cfg, keys, err
	}
	return cfg, keys, nil
}

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	user := fs.String("user", "", "account email")
	pass := fs.String("password", "", "password (prompted securely if omitted)")
	_ = fs.Parse(args)

	u := strings.TrimSpace(*user)
	if u == "" {
		fmt.Print("email: ")
		fmt.Scanln(&u)
		u = strings.TrimSpace(u)
	}
	p := *pass
	if p == "" {
		var err error
		p, err = readPasswordHidden("password: ")
		if err != nil {
			return err
		}
	}
	cfg, keys, err := loadAPI()
	if err != nil {
		return err
	}
	res, err := jjvapi.Login(cfg, keys, u, p)
	if err != nil {
		return err
	}
	s := res.Session
	fmt.Printf("logged in: %s (%s, %s; until %s)\n",
		s.Username, s.AccountRole, s.ServiceName, orQ(s.ServiceExpireTime))
	return nil
}

func cmdWhoami(_ []string) error {
	s, err := jjvconf.LoadSession()
	if err != nil {
		return fmt.Errorf("not logged in; run `jjv login`")
	}
	fmt.Printf("%s - %s, %s (until %s)\n",
		s.Username, s.AccountRole, s.ServiceName, orQ(s.ServiceExpireTime))
	return nil
}

func cmdLogout(_ []string) error {
	_ = os.Remove(jjvconf.SessionFile)
	fmt.Println("logged out")
	return nil
}

func cmdServers(args []string) error {
	filter := ""
	if len(args) > 0 {
		filter = strings.ToLower(args[0])
	}
	cfg, keys, err := loadAPI()
	if err != nil {
		return err
	}
	refresh, err := jjvapi.RefreshAuth(cfg, keys)
	if err != nil {
		return err
	}
	groups := refresh.Groups
	for _, g := range groups {
		if filter != "" &&
			!strings.Contains(strings.ToLower(g.Name+" "+g.Country+" "+g.Code), filter) {
			continue
		}
		tier := "free"
		if g.MemberLevel > 0 {
			tier = "vip"
		}
		fmt.Printf("%-16s %-26s %-20s %-5s %s\n", g.Code, g.Name, g.Country, tier, g.Congestion)
	}
	return nil
}

func cmdConnect(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: jjv connect <code>")
	}
	code := args[0]
	cfg, keys, err := loadAPI()
	if err != nil {
		return err
	}
	refresh, err := jjvapi.RefreshAuth(cfg, keys)
	if err != nil {
		return err
	}
	var group jjvapi.Group
	found := false
	for _, g := range refresh.Groups {
		if g.Code == code {
			group, found = g, true
			break
		}
	}
	if !found {
		return fmt.Errorf("no server '%s'; see `jjv servers`", code)
	}
	nodes, err := jjvapi.GetNodes(cfg, keys, refresh.Authorization, refresh.Geo, refresh.AppCfg, group.Param)
	if err != nil {
		return err
	}
	name := group.Name
	if name == "" {
		name = code
	}
	key := jjvconf.Slug(name + "-" + group.Code)

	var outbound map[string]any
	for _, n := range nodes {
		if o, ok := jjvapi.ExtractPortableOutbound(n); ok {
			outbound = o
			break
		}
	}
	if outbound == nil {
		return fmt.Errorf("the group served no xray node (sing-box only); that needs the masked core")
	}
	outbound["tag"] = "proxy"
	delete(outbound, "mux")

	node := jjvconf.Node{Name: key, Title: name, Country: group.Country,
		Synced: time.Now().Unix(), Outbound: outbound}
	if err := jjvconf.SaveNode(node); err != nil {
		return err
	}
	s := jjvconf.LoadSettings()
	s.Node = key
	if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	fmt.Printf("fetched: %s (%s) [portable]\n", name, group.Country)

	if isRunning() {
		return cmdRestart(nil)
	}
	return upNode(s)
}

func cmdUp(args []string) error {
	if isRunning() {
		return fmt.Errorf("already running; use `jjv restart`")
	}
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	port := fs.Int("port", 0, "SOCKS port")
	listen := fs.String("listen", "", "listen address")
	_ = fs.Parse(args)
	s := jjvconf.LoadSettings()
	if *port != 0 {
		s.Port = *port
	}
	if *listen != "" {
		s.Listen = *listen
	}
	return upNode(s)
}

// upNode writes the run config, launches the detached tunnel daemon and waits for the port.
func upNode(s jjvconf.Settings) error {
	node, err := jjvconf.SelectedNode()
	if err != nil {
		return err
	}
	if dataplane.Listening(s.Listen, s.Port) {
		return fmt.Errorf("port %d is already in use; pick another with --port", s.Port)
	}
	conf, err := dataplane.BuildConfig(node, s)
	if err != nil {
		return err
	}
	if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	if err := jjvconf.WritePrivate(jjvconf.RunConfFile, conf); err != nil {
		return err
	}
	if err := launchDaemon(); err != nil {
		return err
	}
	for i := 0; i < 50; i++ {
		if dataplane.Listening(s.Listen, s.Port) {
			fmt.Printf("up: %s on socks5h://%s:%d\n", node.Name, s.Listen, s.Port)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("tunnel did not open the port; see %s", jjvconf.LogFile)
}

func launchDaemon() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logF, err := os.OpenFile(jjvconf.LogFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer logF.Close()
	cmd := exec.Command(exe, "__serve", "--config", jjvconf.RunConfFile)
	cmd.Stdout = logF
	cmd.Stderr = logF
	detach(cmd)
	return cmd.Start()
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("__serve", flag.ExitOnError)
	config := fs.String("config", jjvconf.RunConfFile, "")
	_ = fs.Parse(args)
	_ = os.WriteFile(jjvconf.PIDFile, []byte(fmt.Sprint(os.Getpid())), 0o600)
	defer os.Remove(jjvconf.PIDFile)
	return dataplane.RunConfig(*config)
}

func cmdDown(_ []string) error {
	pid := readPid()
	if pid <= 0 && !isRunning() {
		fmt.Println("not running")
		return nil
	}
	if pid > 0 {
		terminate(pid)
		for i := 0; i < 50; i++ {
			if !processAlive(pid) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	_ = os.Remove(jjvconf.PIDFile)
	_ = os.Remove(jjvconf.RunConfFile)
	fmt.Println("down")
	return nil
}

func cmdRestart(_ []string) error {
	_ = cmdDown(nil)
	return cmdUp(nil)
}

func cmdStatus(_ []string) error {
	s := jjvconf.LoadSettings()
	pid := readPid()
	up := pid > 0 && processAlive(pid) && dataplane.Listening(s.Listen, s.Port)
	state := "down"
	if up {
		state = fmt.Sprintf("up (pid %d)", pid)
	}
	fmt.Printf("state:   %s\n", state)
	fmt.Printf("node:    %s\n", orDash(s.Node))
	fmt.Printf("socks5:  %s:%d\n", s.Listen, s.Port)
	fmt.Printf("routing: %d rule(s), everything else %s\n", len(s.Rules), s.Default)
	if jjvconf.HasSession() {
		if sess, err := jjvconf.LoadSession(); err == nil {
			fmt.Printf("account: %s (%s)\n", sess.Username, sess.ServiceName)
		}
	}
	return nil
}

func cmdTest(_ []string) error {
	if !isRunning() {
		return fmt.Errorf("not running; start it with `jjv up`")
	}
	s := jjvconf.LoadSettings()
	host := s.Listen
	if host == "0.0.0.0" {
		host = "127.0.0.1"
	} else if host == "::" {
		host = "[::1]"
	}
	direct, _ := trace("")
	viaProxy, ok := trace(fmt.Sprintf("socks5h://%s:%d", host, s.Port))
	fmt.Printf("without proxy: %s\n", direct)
	fmt.Printf("through proxy: %s\n", viaProxy)
	if !ok {
		return fmt.Errorf("proxy test failed")
	}
	return nil
}

func cmdUse(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: jjv use <node>")
	}
	name := args[0]
	if _, err := jjvconf.LoadNode(name); err != nil {
		return fmt.Errorf("no saved node '%s'; see `jjv nodes`", name)
	}
	s := jjvconf.LoadSettings()
	s.Node = name
	return jjvconf.SaveSettings(s)
}

func cmdNodes(_ []string) error {
	entries, err := os.ReadDir(jjvconf.NodesDir)
	if err != nil {
		fmt.Println("(no saved nodes)")
		return nil
	}
	sel := jjvconf.LoadSettings().Node
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		marker := " "
		if strings.TrimSuffix(e.Name(), ".json") == sel {
			marker = "*"
		}
		fmt.Printf("%s %s\n", marker, strings.TrimSuffix(e.Name(), ".json"))
	}
	return nil
}

// ---- helpers ----

func readPid() int {
	b, err := os.ReadFile(jjvconf.PIDFile)
	if err != nil {
		return -1
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &pid); err != nil {
		return -1
	}
	return pid
}

func isRunning() bool {
	pid := readPid()
	if pid > 0 && processAlive(pid) {
		s := jjvconf.LoadSettings()
		return dataplane.Listening(s.Listen, s.Port)
	}
	return false
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}