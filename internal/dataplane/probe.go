package dataplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/outbound"

	"github.com/abexamir/jjv/internal/jjvconf"
)

// ProbeURL answers 204 with an empty body.
var ProbeURL = "http://cp.cloudflare.com/generate_204"

// ProbeInterface, if set, is the network interface that Race uses.
var ProbeInterface string

const (
	probeTimeout = 5 * time.Second
	raceGrace    = 400 * time.Millisecond
	backupPrefix = "backup-"
)

var (
	watchInterval = 20 * time.Second
	watchRetry    = time.Second
)

// Result is one outbound that carried traffic, by its index in Race's input.
type Result struct {
	Index int
	Time  time.Duration
}

// Race sends a real request through every outbound at once and returns those that answered,
// fastest first. It stops waiting for stragglers shortly after the first answer.
func Race(outbounds []map[string]any) []Result {
	log.RegisterHandler(discardLog{})
	return race(len(outbounds), func(ctx context.Context, i int) (time.Duration, error) {
		server, err := probeServer(outbounds[i])
		if err != nil {
			return 0, err
		}
		defer server.Close()
		return probe(ctx, server, "proxy")
	})
}

func race(n int, run func(context.Context, int) (time.Duration, error)) []Result {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	answers := make(chan *Result, n)
	for i := range n {
		go func() {
			if d, err := run(ctx, i); err == nil {
				answers <- &Result{i, d}
			} else {
				answers <- nil
			}
		}()
	}
	var results []Result
	var grace <-chan time.Time
collect:
	for range n {
		select {
		case r := <-answers:
			if r == nil {
				continue
			}
			if results = append(results, *r); grace == nil {
				grace = time.After(raceGrace)
			}
		case <-grace:
			break collect
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Time < results[j].Time })
	return results
}

var probeSetup sync.Mutex // the core registers process-wide state while starting

func probeServer(out map[string]any) (*core.Instance, error) {
	out, err := proxyOutbound(out)
	if err != nil {
		return nil, err
	}
	if ProbeInterface != "" {
		stream, _ := out["streamSettings"].(map[string]any)
		if stream == nil {
			stream = map[string]any{}
			out["streamSettings"] = stream
		}
		sockopt, _ := stream["sockopt"].(map[string]any)
		if sockopt == nil {
			sockopt = map[string]any{}
			stream["sockopt"] = sockopt
		}
		sockopt["interface"] = ProbeInterface
	}
	b, err := json.Marshal(map[string]any{
		"log": map[string]any{"loglevel": "none"}, "outbounds": []any{out}})
	if err != nil {
		return nil, err
	}
	probeSetup.Lock()
	defer probeSetup.Unlock()
	c, err := loadConfig(b)
	if err != nil {
		return nil, err
	}
	server, err := core.New(c)
	if err != nil {
		return nil, err
	}
	if err := server.Start(); err != nil {
		server.Close()
		return nil, err
	}
	return server, nil
}

// probe times one HTTP request through the outbound with the given tag.
func probe(ctx context.Context, server *core.Instance, tag string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			dest, err := xnet.ParseDestination("tcp:" + addr)
			if err != nil {
				return nil, err
			}
			return core.Dial(session.SetForcedOutboundTagToContext(context.Background(), tag), server, dest)
		}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ProbeURL, nil)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return 0, fmt.Errorf("unexpected answer: %s", resp.Status)
	}
	return time.Since(start), nil
}

// watch keeps the "proxy" outbound on a server that works. It stays on the current one until
// that fails twice, then moves to the fastest backup. If nothing answers, the network itself
// is probably down, and it changes nothing.
func watch(ctx context.Context, server *core.Instance, conf *core.Config) {
	var backups []*core.OutboundHandlerConfig
	for _, o := range conf.Outbound {
		if strings.HasPrefix(o.Tag, backupPrefix) {
			backups = append(backups, o)
		}
	}
	if len(backups) < 2 {
		return
	}
	active := 0
	for wait := time.Duration(0); ; wait = watchInterval {
		if !sleep(ctx, wait) {
			return
		}
		if _, err := probe(ctx, server, "proxy"); err == nil {
			continue
		}
		if !sleep(ctx, watchRetry) {
			return
		}
		if _, err := probe(ctx, server, "proxy"); err == nil {
			continue
		}
		results := race(len(backups), func(ctx context.Context, i int) (time.Duration, error) {
			if i == active {
				return 0, errors.New("already failed")
			}
			return probe(ctx, server, backups[i].Tag)
		})
		if len(results) == 0 || ctx.Err() != nil {
			continue
		}
		next := results[0].Index
		if err := switchProxy(server, backups[next]); err != nil {
			fmt.Fprintf(os.Stderr, "jjv: failover: %v\n", err)
			continue
		}
		fmt.Fprintf(os.Stderr, "%s jjv: server %d stopped answering; switched to server %d of %d\n",
			time.Now().Format("2006/01/02 15:04:05"), active+1, next+1, len(backups))
		active = next
		_ = jjvconf.WritePrivate(jjvconf.FailoverFile,
			jjvconf.Failover{Server: next + 1, Of: len(backups), Since: time.Now().Unix()})
	}
}

// switchProxy replaces the "proxy" outbound. Between the two steps the core refuses proxied
// traffic; it never sends it out directly.
func switchProxy(server *core.Instance, to *core.OutboundHandlerConfig) error {
	next := proto.Clone(to).(*core.OutboundHandlerConfig)
	next.Tag = "proxy"
	manager := server.GetFeature(outbound.ManagerType()).(outbound.Manager)
	if err := manager.RemoveHandler(context.Background(), "proxy"); err != nil {
		return err
	}
	return core.AddOutboundHandler(server, next)
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
