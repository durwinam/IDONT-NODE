package xray

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"sync"
	"time"

	"github.com/pasarguard/node/common"
	"github.com/pasarguard/node/pkg/netutil"
)

const (
	probeURL            = "https://www.google.com/generate_204"
	probeDefaultTimeout = 5 * time.Second
	probeParallel       = 8
)

// probeOutbounds measures outbounds now, each through a short-lived xray of its
// own, so the running core and its live config are never touched.
func probeOutbounds(ctx context.Context, executable string, outbounds []map[string]any, name string, timeout time.Duration) (*common.LatencyResponse, error) {
	var targets []int
	for i, outbound := range outbounds {
		tag, _ := outbound["tag"].(string)
		protocol, _ := outbound["protocol"].(string)
		if _, excluded := observatoryExcludedProtocols[protocol]; excluded || tag == "" || (name != "" && tag != name) {
			continue
		}
		targets = append(targets, i)
	}

	latencies := make([]*common.Latency, len(targets))
	slots := make(chan struct{}, probeParallel)
	var wg sync.WaitGroup
	for n, i := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()

			tag := outbounds[i]["tag"].(string)
			now := time.Now().Unix()
			item := &common.Latency{Name: tag, Link: tag, Delay: -1, LastTryTime: now, Source: "node-live-probe"}
			// The target goes first (xray's default); the rest stay for chained outbounds.
			ordered := append([]map[string]any{outbounds[i]}, outbounds[:i]...)
			ordered = append(ordered, outbounds[i+1:]...)
			if delay, err := probeOne(ctx, executable, ordered, timeout); err == nil {
				item.Alive, item.Delay, item.LastSeenTime = true, delay.Milliseconds(), now
			}
			latencies[n] = item
		}()
	}
	wg.Wait()

	sort.Slice(latencies, func(a, b int) bool { return latencies[a].Name < latencies[b].Name })
	return &common.LatencyResponse{Latencies: latencies}, nil
}

func probeOne(ctx context.Context, executable string, outbounds []map[string]any, timeout time.Duration) (time.Duration, error) {
	port := netutil.FindFreePort()
	raw, err := json.Marshal(map[string]any{
		"log":       map[string]any{"loglevel": "none"},
		"inbounds":  []any{map[string]any{"listen": "127.0.0.1", "port": port, "protocol": "socks"}},
		"outbounds": outbounds,
	})
	if err != nil {
		return 0, err
	}
	file, err := os.CreateTemp("", "xray-probe-*.json")
	if err != nil {
		return 0, err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout+3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "run", "-c", file.Name())
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()

	address := fmt.Sprintf("127.0.0.1:%d", port)
	for {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}

	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", Host: address}), DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return 0, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return time.Since(start), nil
}
