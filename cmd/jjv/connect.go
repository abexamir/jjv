package main

import (
	"errors"
	"flag"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/abexamir/jjv/internal/dataplane"
	"github.com/abexamir/jjv/internal/jjvapi"
	"github.com/abexamir/jjv/internal/jjvconf"
)

// measured is a server group with its usable outbounds, fastest first.
type measured struct {
	group     jjvapi.Group
	outbounds []map[string]any
	best      time.Duration // 0 when nothing answered
	err       error
}

var (
	errUnsupported = errors.New("only the official app can use it")
	errSilent      = errors.New("no server answered")
)

func cmdConnect(args []string) error {
	flags := flag.NewFlagSet("connect", flag.ExitOnError)
	fastest := flags.Bool("fastest", false, "measure every match and take the fastest")
	force := flags.Bool("force", false, "connect without testing the server")
	var port int
	var listen string
	addProxyFlags(flags, &port, &listen)
	query := strings.Join(parseMixed(flags, args), " ")
	s, err := loadSettings(port, listen)
	if err != nil {
		return err
	}
	if *fastest && *force {
		return errors.New("--fastest needs the test that --force skips")
	}
	if query == "" && s.Node == "" && !*fastest {
		return errors.New("usage: jjv connect <server> | --fastest [FILTER]; see `jjv servers`")
	}
	stop := working("fetching servers")
	defer func() { stop() }()
	api, err := openAPI()
	if err != nil {
		return err
	}
	var groups []jjvapi.Group
	if *fastest {
		if groups = filterGroups(api.refresh.Groups, query); len(groups) == 0 {
			return fmt.Errorf("no server matches '%s'; see `jjv servers`", query)
		}
	} else {
		group, err := findGroup(api.refresh.Groups, query, s.Node)
		if err != nil {
			return err
		}
		groups = []jjvapi.Group{group}
	}
	stop()
	stop = working(fmt.Sprintf("testing %d location(s)", len(groups)))
	m := api.measure(groups, !*force)[0]
	stop()
	stop = func() {}
	switch {
	case m.err != nil && *fastest:
		return errors.New("none of the matching servers works right now")
	case errors.Is(m.err, errSilent):
		return fmt.Errorf("%s: %w right now; nothing was changed. Try another, or `jjv connect --fastest`", groupName(m.group), m.err)
	case m.err != nil:
		return fmt.Errorf("%s: %w", groupName(m.group), m.err)
	}
	node := jjvconf.Node{Name: nodeKey(m.group), Title: groupName(m.group), Country: m.group.Country,
		Synced: time.Now().Unix(), Outbound: m.outbounds[0], Backups: m.outbounds[1:]}
	if err := jjvconf.SaveNode(node); err != nil {
		return err
	}
	s.Node = node.Name
	speed := ""
	if m.best > 0 {
		speed = " in " + strings.TrimSpace(fmt.Sprintf("%d ms", m.best.Milliseconds()))
	}
	fmt.Printf("fetched: %s (%s), %d server(s) answered%s\n", node.Title, node.Country, len(m.outbounds), speed)
	return startNode(s)
}

// cmdPing measures the matching servers and lists them, fastest first.
func cmdPing(args []string) error {
	stop := working("fetching servers")
	defer func() { stop() }()
	api, err := openAPI()
	if err != nil {
		return err
	}
	query := strings.Join(args, " ")
	groups := filterGroups(api.refresh.Groups, query)
	if len(groups) == 0 {
		return fmt.Errorf("no server matches '%s'; see `jjv servers`", query)
	}
	stop()
	stop = working(fmt.Sprintf("testing %d location(s)", len(groups)))
	results := api.measure(groups, true)
	stop()
	stop = func() {}
	for _, m := range results {
		speed := latency(m.best)
		if m.err != nil {
			speed = paint(dim, fmt.Sprintf("%8s", "-")) + "  " + paint(dim, m.err.Error())
		}
		fmt.Printf("%s %-26s %-20s %s\n", paint(bold, fmt.Sprintf("%-16s", m.group.Code)), m.group.Name, m.group.Country, speed)
	}
	return nil
}

type apiSession struct {
	cfg     jjvconf.ApiConfig
	keys    jjvconf.CryptoKeys
	refresh jjvapi.Refresh
}

func openAPI() (*apiSession, error) {
	cfg, keys, err := loadAPI()
	if err != nil {
		return nil, err
	}
	if err := bypassTun(); err != nil {
		return nil, err
	}
	refresh, err := jjvapi.RefreshAuth(cfg, keys)
	return &apiSession{cfg, keys, refresh}, err
}

// measure fetches the servers of each group and, if test is set, sends traffic through them.
// The working groups come first, by speed.
func (a *apiSession) measure(groups []jjvapi.Group, test bool) []measured {
	results := make([]measured, len(groups))
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, g := range groups {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = a.measureGroup(g, test)
		})
	}
	wg.Wait()
	sortMeasured(results)
	return results
}

func sortMeasured(results []measured) {
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if (a.err == nil) != (b.err == nil) {
			return a.err == nil
		}
		return a.best < b.best
	})
}

func (a *apiSession) measureGroup(g jjvapi.Group, test bool) measured {
	m := measured{group: g}
	nodes, err := jjvapi.GetNodes(a.cfg, a.keys, a.refresh.Authorization, a.refresh.Geo, a.refresh.AppCfg, g.Param)
	if err != nil {
		m.err = err
		return m
	}
	var usable []map[string]any
	for _, n := range nodes {
		if o, ok := jjvapi.ExtractOutbound(n); ok {
			delete(o, "mux")
			usable = append(usable, o)
		}
	}
	switch {
	case len(usable) == 0:
		m.err = errUnsupported
	case !test:
		m.outbounds = usable
	default:
		for _, r := range dataplane.Race(usable) {
			if m.best == 0 {
				m.best = r.Time
			}
			m.outbounds = append(m.outbounds, usable[r.Index])
		}
		if len(m.outbounds) == 0 {
			m.err = errSilent
		}
	}
	return m
}

func groupName(g jjvapi.Group) string {
	if g.Name == "" {
		return g.Code
	}
	return g.Name
}

// nodeKey is the name a group's node is saved under.
func nodeKey(g jjvapi.Group) string {
	return jjvconf.Slug(groupName(g) + "-" + g.Code)
}

func filterGroups(groups []jjvapi.Group, query string) (hits []jjvapi.Group) {
	for _, g := range groups {
		if strings.Contains(strings.ToLower(g.Name+" "+g.Country+" "+g.Code), strings.ToLower(query)) {
			hits = append(hits, g)
		}
	}
	return hits
}

// findGroup resolves query to one server: an exact code, else the only one whose name,
// country or code contains it. An empty query means the server behind the saved node current.
func findGroup(groups []jjvapi.Group, query, current string) (jjvapi.Group, error) {
	for _, g := range groups {
		if (query == "" && nodeKey(g) == current) || (query != "" && g.Code == query) {
			return g, nil
		}
	}
	if query == "" {
		return jjvapi.Group{}, fmt.Errorf("the current server '%s' is no longer offered; see `jjv servers`", current)
	}
	hits := filterGroups(groups, query)
	switch {
	case len(hits) == 0:
		return jjvapi.Group{}, fmt.Errorf("no server matches '%s'; see `jjv servers`", query)
	case len(hits) > 1:
		var b strings.Builder
		for _, g := range hits[:min(len(hits), 15)] {
			fmt.Fprintf(&b, "\n  %-16s %s (%s)", g.Code, g.Name, g.Country)
		}
		return jjvapi.Group{}, fmt.Errorf("%d servers match '%s'; pick one by code, or add --fastest:%s", len(hits), query, b.String())
	}
	return hits[0], nil
}
