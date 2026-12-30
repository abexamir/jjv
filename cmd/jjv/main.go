// Command jjv is a standalone, dependency-free CLI client for JumpJump VPN: log in, list
// servers, and run a server as a local SOCKS5 proxy with split routing — all without the
// official app or its proprietary core. The control plane is the pure-Go signed-API client
// (internal/jjvapi); the tunnel runs on the embedded, patched xray-core (internal/dataplane).
package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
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
	case "ping":
		err = cmdPing(args)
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
	case "rule":
		err = cmdRule(args)
	case "bundle":
		err = cmdBundle(args)
	case "geo":
		err = cmdGeo(args)
	case "bootstrap":
		err = cmdBootstrap(args)
	case "autostart":
		err = cmdAutostart(args)
	case "env":
		err = cmdEnv(args)
	case "update":
		err = cmdUpdate(args)
	case "completion":
		err = cmdCompletion(args)
	case "version", "--version":
		fmt.Println("jjv", versionString())
	case "mode":
		err = cmdMode(args)
	case "__launch": // hidden: starts the TUN daemon as root
		err = cmdLaunch(args)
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
  jjv ping [FILTER]                          test servers with real traffic, fastest first
  jjv connect [SERVER] [--port N] [--listen ADDR]
                                             test a server by code or name and start the proxy
                                             on it; without SERVER, refetch the current one
  jjv connect --fastest [FILTER]             connect to the fastest matching server
  jjv up [--port N] [--listen ADDR]          start the proxy (SOCKS5 and HTTP, one port)
  jjv down                                   stop the proxy
  jjv restart [--port N] [--listen ADDR]     restart the proxy
  jjv mode [proxy|tun]                       proxy: only programs you point at it use the tunnel
                                             tun: the whole system does (asks for sudo)
  jjv status                                 show proxy + account state
  jjv test                                   compare egress with and without the proxy
  jjv use NODE                               select a saved node
  jjv nodes                                  list saved nodes
  jjv rule list                              show split-routing rules (first match wins)
  jjv rule proxy|direct|block TARGET...      add rules: example.com, 10.0.0.0/8, geosite:netflix,
                                             geoip:ir, full:, keyword:, regexp:
  jjv rule rm TARGET... | clear              remove rules
  jjv rule default proxy|direct              where everything else goes
  jjv bundle export FILE [--tunnel-only]     pack device, session and nodes into one file
  jjv bundle import FILE                     install a bundle on this machine
  jjv geo                                    download or update geoip:/geosite: rule data
  jjv autostart on|off                       start the proxy at login
  jjv env                                    print proxy variables: eval "$(jjv env)"
  jjv bootstrap                              create a device identity and store the API keys (login
                                             does this too when needed)
  jjv update                                 install the newest release over this binary
  jjv completion bash|zsh|fish               print a shell completion script
  jjv version                                show the version
`)
}

// loadAPI loads the API endpoints + crypto keys needed for control-plane calls.
func loadAPI() (jjvconf.ApiConfig, jjvconf.CryptoKeys, error) {
	cfg, err := jjvconf.LoadApiConf()
	if err != nil {
		return cfg, jjvconf.CryptoKeys{}, err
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

	if _, err := ensureDevice(); err != nil {
		return err
	}
	if err := ensureKeys(); err != nil {
		return err
	}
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
	cfg, keys, err := loadAPI()
	if err != nil {
		return err
	}
	refresh, err := jjvapi.RefreshAuth(cfg, keys)
	if err != nil {
		return err
	}
	for _, g := range filterGroups(refresh.Groups, strings.Join(args, " ")) {
		tier := "free"
		if g.MemberLevel > 0 {
			tier = "vip"
		}
		load := g.Congestion
		if c, ok := map[string]string{"low": green, "medium": yellow, "high": red}[load]; ok {
			load = paint(c, load)
		}
		fmt.Printf("%s %-26s %-20s %-5s %s\n", paint(bold, fmt.Sprintf("%-16s", g.Code)), g.Name, g.Country, tier, load)
	}
	return nil
}

func cmdUp(args []string) error {
	pos, port, listen := proxyFlags("up", args)
	if len(pos) != 0 {
		return fmt.Errorf("usage: jjv up [--port N] [--listen ADDR]")
	}
	if runningPid() > 0 {
		return fmt.Errorf("already running; use `jjv restart`")
	}
	s, err := loadSettings(port, listen)
	if err != nil {
		return err
	}
	return startNode(s)
}

// proxyFlags parses --port/-p and --listen, which may come before or after positionals.
func proxyFlags(name string, args []string) (pos []string, port int, listen string) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	addProxyFlags(fs, &port, &listen)
	return parseMixed(fs, args), port, listen
}

func addProxyFlags(fs *flag.FlagSet, port *int, listen *string) {
	fs.IntVar(port, "port", 0, "SOCKS port (remembered; default 1080)")
	fs.IntVar(port, "p", 0, "shorthand for --port")
	fs.StringVar(listen, "listen", "", "listen address (remembered; default 127.0.0.1)")
}

// parseMixed parses flags that may be interleaved with positionals, which it returns.
func parseMixed(fs *flag.FlagSet, args []string) (pos []string) {
	for {
		_ = fs.Parse(args)
		if fs.NArg() == 0 {
			return pos
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// loadSettings loads the saved settings with any command-line overrides applied.
func loadSettings(port int, listen string) (jjvconf.Settings, error) {
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return s, err
	}
	if port != 0 {
		s.Port = port
	}
	if listen != "" {
		s.Listen = listen
	}
	if s.Port < 1 || s.Port > 65535 {
		return s, fmt.Errorf("invalid port %d", s.Port)
	}
	return s, nil
}

// startNode runs the node selected in s, replacing any running tunnel. Everything that can
// be checked is checked before the old tunnel is stopped, so a bad config leaves it up.
func startNode(s jjvconf.Settings) error {
	if s.Node == "" {
		return jjvconf.ErrNoNode
	}
	node, err := jjvconf.LoadNode(s.Node)
	if err != nil {
		return err
	}
	conf, err := dataplane.BuildConfig(node, s)
	if err != nil {
		return err
	}
	if err := dataplane.Validate(conf); err != nil {
		return err
	}
	if err := authorize(s); err != nil {
		return err
	}
	if runningPid() > 0 {
		old, err := jjvconf.LoadSettings()
		if err != nil {
			return err
		}
		if s.Port != old.Port && dataplane.Listening(s.Listen, s.Port) {
			return portInUse(s.Port)
		}
		if err := cmdDown(nil); err != nil {
			return err
		}
	}
	if dataplane.Listening(s.Listen, s.Port) {
		return portInUse(s.Port)
	}
	if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	if err := jjvconf.WritePrivate(jjvconf.RunConfFile, conf); err != nil {
		return err
	}
	if err := launch(s); err != nil {
		return err
	}
	if ip := net.ParseIP(s.Listen); s.Listen != "localhost" && (ip == nil || !ip.IsLoopback()) {
		fmt.Fprintln(os.Stderr, "warning: this proxy has no password and is reachable from your network")
	}
	fmt.Printf(paint(green, "up")+": %s on socks5h://%s\n", node.Name, hostPort(s.Listen, s.Port))
	if s.Tun() {
		fmt.Println("the whole system now uses the tunnel; `jjv down` turns it off")
		if w := dataplane.DNSWarning(); w != "" {
			fmt.Fprintln(os.Stderr, "warning: "+w)
		}
	}
	return nil
}

// launchDaemon starts the tunnel process and waits until it has written its pidfile.
func launchDaemon(s jjvconf.Settings) error {
	_ = os.Remove(jjvconf.PIDFile)
	cmd, err := startDaemon()
	if err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	for i := 0; i < 500; i++ {
		select {
		case <-exited:
			return fmt.Errorf("the tunnel exited at startup:\n%s", logTail())
		case <-time.After(20 * time.Millisecond):
		}
		if readPid() == cmd.Process.Pid && dataplane.Listening(s.Listen, s.Port) {
			return nil
		}
	}
	_ = terminate(cmd.Process.Pid)
	return fmt.Errorf("the tunnel did not open its port; see %s", jjvconf.LogFile)
}

func portInUse(port int) error {
	return fmt.Errorf("port %d is already in use; pick another with --port", port)
}

func hostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// logTail returns the end of the tunnel log.
func logTail() string {
	b, err := os.ReadFile(jjvconf.LogFile)
	if err != nil {
		return err.Error()
	}
	if len(b) > 600 {
		b = b[len(b)-600:]
	}
	return strings.TrimSpace(string(b))
}

func startDaemon() (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	logF, err := os.OpenFile(jjvconf.LogFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer logF.Close()
	jjvconf.GiveBack(jjvconf.LogFile)
	cmd := exec.Command(exe, "__serve", "--config", jjvconf.RunConfFile)
	cmd.Stdout = logF
	cmd.Stderr = logF
	detach(cmd)
	return cmd, cmd.Start()
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("__serve", flag.ExitOnError)
	config := fs.String("config", jjvconf.RunConfFile, "")
	_ = fs.Parse(args)
	defer os.Remove(jjvconf.PIDFile)
	return dataplane.RunConfig(*config, func() {
		if err := jjvconf.WritePrivate(jjvconf.PIDFile, os.Getpid()); err != nil {
			fmt.Fprintf(os.Stderr, "jjv: pidfile: %v\n", err)
		}
	})
}

func cmdDown(_ []string) error {
	pid := runningPid()
	if pid <= 0 {
		fmt.Println("not running")
		return nil
	}
	if terminate(pid) != nil { // a TUN daemon belongs to root and watches this file instead
		_ = os.Remove(jjvconf.RunConfFile)
	}
	for i := 0; runningPid() == pid; i++ {
		if i == 250 {
			return fmt.Errorf("the tunnel (pid %d) did not stop", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = os.Remove(jjvconf.PIDFile)
	_ = os.Remove(jjvconf.RunConfFile)
	_ = os.Remove(jjvconf.FailoverFile)
	fmt.Println("down")
	return nil
}

func cmdRestart(args []string) error {
	pos, port, listen := proxyFlags("restart", args)
	if len(pos) != 0 {
		return fmt.Errorf("usage: jjv restart [--port N] [--listen ADDR]")
	}
	s, err := loadSettings(port, listen)
	if err != nil {
		return err
	}
	return startNode(s)
}

func cmdStatus(_ []string) error {
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	state := paint(red, "down")
	if pid := runningPid(); pid > 0 {
		state = paint(green, "up") + fmt.Sprintf(" (pid %d%s)", pid, uptime())
		if !dataplane.Listening(s.Listen, s.Port) {
			state = fmt.Sprintf(paint(red, "not answering")+" (pid %d); see %s", pid, jjvconf.LogFile)
		}
	}
	fmt.Printf("state:   %s\n", state)
	fmt.Printf("node:    %s\n", paint(bold, orDash(s.Node)))
	if node, err := jjvconf.LoadNode(s.Node); err == nil && len(node.Backups) > 0 {
		line := fmt.Sprintf("%d, with automatic failover", len(node.Backups)+1)
		if f, ok := jjvconf.LoadFailover(); ok {
			line += paint(yellow, fmt.Sprintf("; on server %d since %s", f.Server, time.Unix(f.Since, 0).Format("Jan 2 15:04")))
		}
		fmt.Printf("servers: %s\n", line)
	}
	fmt.Printf("%s\n", strings.Replace(describeMode(s), "mode: ", "mode:    ", 1))
	fmt.Printf("socks5:  %s\n", hostPort(s.Listen, s.Port))
	fmt.Printf("routing: %d rule(s), everything else %s\n", len(s.Rules), s.Default)
	if sess, err := jjvconf.LoadSession(); err == nil {
		fmt.Printf("account: %s (%s)\n", sess.Username, sess.ServiceName)
	}
	return nil
}

func cmdTest(_ []string) error {
	if runningPid() <= 0 {
		return fmt.Errorf("not running; start it with `jjv up`")
	}
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	directDone := make(chan string, 1)
	go func() {
		direct, _ := traceDirect()
		directDone <- direct
	}()
	stop := working("testing")
	viaProxy, ok := trace("socks5h://" + hostPort(dataplane.DialHost(s.Listen), s.Port))
	direct := <-directDone
	delay, delayErr := proxyDelay()
	stop()
	fmt.Printf("without proxy: %s\n", direct)
	fmt.Printf("through proxy: %s\n", viaProxy)
	if delayErr == nil {
		fmt.Printf("response time: %s\n", strings.TrimSpace(latency(delay)))
	}
	if !ok {
		return fmt.Errorf("proxy test failed; the server may have expired, refetch it with `jjv connect`")
	}
	return nil
}

func cmdUse(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: jjv use <node>")
	}
	node, err := jjvconf.LoadNode(args[0])
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no saved node '%s'; see `jjv nodes`", args[0])
	}
	if err != nil {
		return err
	}
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	s.Node = node.Name
	if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	fmt.Printf("selected: %s%s\n", s.Node, restartHint())
	return nil
}

func cmdNodes(_ []string) error {
	entries, err := os.ReadDir(jjvconf.NodesDir)
	if err != nil {
		fmt.Println("(no saved nodes)")
		return nil
	}
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	sel := s.Node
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

// uptime reads the daemon's age from its pidfile, which it writes at startup.
func uptime() string {
	fi, err := os.Stat(jjvconf.PIDFile)
	if err != nil {
		return ""
	}
	d := time.Since(fi.ModTime())
	switch {
	case d < time.Minute:
		return fmt.Sprintf(", for %ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf(", for %dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf(", for %dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf(", for %d days", int(d.Hours()/24))
}

// proxyDelay times one small request through the running proxy.
func proxyDelay() (time.Duration, error) {
	client, err := httpClient()
	if err != nil {
		return 0, err
	}
	client.Timeout = 10 * time.Second
	start := time.Now()
	resp, err := client.Get(dataplane.ProbeURL)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return time.Since(start), nil
}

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

// runningPid returns the tunnel daemon's pid, or 0. The pid must still belong to a process
// running our config, so a pid the OS has reused is never reported or signalled.
func runningPid() int {
	if pid := readPid(); pid > 0 && isDaemon(pid) {
		return pid
	}
	return 0
}

func restartHint() string {
	if runningPid() > 0 {
		return "; run `jjv restart` to apply"
	}
	return ""
}

// version is set by release builds.
var version string

func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" {
				return "dev-" + s.Value[:min(len(s.Value), 7)]
			}
		}
	}
	return "dev"
}

// cmdEnv prints shell exports for tools that honour proxy variables.
func cmdEnv(_ []string) error {
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	addr := hostPort(dataplane.DialHost(s.Listen), s.Port)
	fmt.Printf("export http_proxy=http://%[1]s https_proxy=http://%[1]s all_proxy=socks5h://%[1]s no_proxy=localhost,127.0.0.1,::1\n", addr)
	return nil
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
