package mtproto

// Iran-side tunnels for MTProto proxies. For every proxy that is switched to "tunnel" mode the
// Node supervises one rathole client that dials the Iran server (reverse tunnel, Noise encrypted)
// and exposes the proxy's loopback port as a named service on the Iran server's forward port.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const ratholeVersion = "v0.5.0"

var (
	tunnelIDRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	tunnelAddrRe    = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}:[0-9]{1,5}$`)
	tunnelTokenRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	tunnelPubKeyRe  = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{20,128}$`)
	tunnelServiceRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	tunnelLocalRe   = regexp.MustCompile(`^127\.0\.0\.1:[0-9]{1,5}$`)
)

// TunnelConfig is what the panel sends for one proxy.
type TunnelConfig struct {
	RemoteAddr string `json:"remote_addr"`
	Token      string `json:"token"`
	PubKey     string `json:"pubkey"`
	Service    string `json:"service"`
	LocalAddr  string `json:"local_addr"`
}

// TunnelStatus is returned to the panel (secrets are never included).
type TunnelStatus struct {
	ID         string `json:"id"`
	RemoteAddr string `json:"remote_addr"`
	Service    string `json:"service"`
	LocalAddr  string `json:"local_addr"`
	Running    bool   `json:"running"`
	Restarts   int    `json:"restarts"`
	LastError  string `json:"last_error,omitempty"`
}

type tunnelItem struct {
	cfg      TunnelConfig
	cancel   context.CancelFunc
	running  bool
	restarts int
	lastErr  string
}

type TunnelManager struct {
	mu     sync.Mutex
	dir    string
	binary string
	items  map[string]*tunnelItem
}

func NewTunnelManager(dataDir, binary string) *TunnelManager {
	if strings.TrimSpace(binary) == "" {
		binary = "/usr/local/bin/rathole"
	}
	return &TunnelManager{dir: filepath.Join(dataDir, "mtproto", "tunnels"), binary: binary, items: map[string]*tunnelItem{}}
}

func validPort(addr string) bool {
	i := strings.LastIndex(addr, ":")
	var p int
	if i < 0 {
		return false
	}
	if _, err := fmt.Sscanf(addr[i+1:], "%d", &p); err != nil {
		return false
	}
	return p >= 1 && p <= 65535
}

func (c TunnelConfig) validate() error {
	switch {
	case !tunnelAddrRe.MatchString(c.RemoteAddr) || !validPort(c.RemoteAddr):
		return fmt.Errorf("invalid remote_addr")
	case !tunnelTokenRe.MatchString(c.Token):
		return fmt.Errorf("invalid token")
	case !tunnelPubKeyRe.MatchString(c.PubKey):
		return fmt.Errorf("invalid pubkey")
	case !tunnelServiceRe.MatchString(c.Service):
		return fmt.Errorf("invalid service name")
	case !tunnelLocalRe.MatchString(c.LocalAddr) || !validPort(c.LocalAddr):
		return fmt.Errorf("invalid local_addr (must be 127.0.0.1:port)")
	}
	return nil
}

func (c TunnelConfig) toml() string {
	return fmt.Sprintf(`[client]
remote_addr = %q
default_token = %q
heartbeat_timeout = 40
retry_interval = 1

[client.transport]
type = "noise"

[client.transport.tcp]
nodelay = true
keepalive_secs = 20
keepalive_interval = 8

[client.transport.noise]
remote_public_key = %q

[client.services.%s]
local_addr = %q
nodelay = true
`, c.RemoteAddr, c.Token, c.PubKey, c.Service, c.LocalAddr)
}

func (m *TunnelManager) statePath() string { return filepath.Join(m.dir, "tunnels.json") }
func (m *TunnelManager) confPath(id string) string {
	return filepath.Join(m.dir, id+".toml")
}

// Start restores saved tunnels after a Node restart.
func (m *TunnelManager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.statePath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	saved := map[string]TunnelConfig{}
	if err := json.Unmarshal(data, &saved); err != nil {
		return fmt.Errorf("invalid tunnels.json: %w", err)
	}
	for id, cfg := range saved {
		if tunnelIDRe.MatchString(id) && cfg.validate() == nil {
			_ = m.launchLocked(id, cfg)
		}
	}
	return nil
}

func (m *TunnelManager) persistLocked() error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	saved := make(map[string]TunnelConfig, len(m.items))
	for id, it := range m.items {
		saved[id] = it.cfg
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	tmp := m.statePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath())
}

func (m *TunnelManager) launchLocked(id string, cfg TunnelConfig) error {
	if err := m.ensureBinary(); err != nil {
		return err
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(m.confPath(id), []byte(cfg.toml()), 0o600); err != nil {
		return err
	}
	if old := m.items[id]; old != nil && old.cancel != nil {
		old.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	it := &tunnelItem{cfg: cfg, cancel: cancel}
	m.items[id] = it
	go m.supervise(ctx, id, it)
	return nil
}

// supervise keeps the rathole client alive with an exponential back-off (1s..30s).
func (m *TunnelManager) supervise(ctx context.Context, id string, it *tunnelItem) {
	backoff := time.Second
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, m.binary, m.confPath(id))
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		started := time.Now()
		err := cmd.Start()
		m.mu.Lock()
		it.running = err == nil
		if err != nil {
			it.lastErr = err.Error()
		}
		m.mu.Unlock()
		if err == nil {
			err = cmd.Wait()
		}
		m.mu.Lock()
		it.running = false
		it.restarts++
		if err != nil && ctx.Err() == nil {
			it.lastErr = err.Error()
		}
		m.mu.Unlock()
		if time.Since(started) > 30*time.Second {
			backoff = time.Second
		} else if backoff < 30*time.Second {
			backoff *= 2
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// Save creates or replaces the tunnel of one proxy.
func (m *TunnelManager) Save(id string, cfg TunnelConfig) (TunnelStatus, error) {
	if !tunnelIDRe.MatchString(id) {
		return TunnelStatus{}, fmt.Errorf("invalid tunnel id")
	}
	if err := cfg.validate(); err != nil {
		return TunnelStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.launchLocked(id, cfg); err != nil {
		return TunnelStatus{}, err
	}
	if err := m.persistLocked(); err != nil {
		return TunnelStatus{}, err
	}
	return m.statusLocked(id), nil
}

// Delete stops the tunnel and removes its files. Deleting a missing tunnel is not an error.
func (m *TunnelManager) Delete(id string) error {
	if !tunnelIDRe.MatchString(id) {
		return fmt.Errorf("invalid tunnel id")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if it := m.items[id]; it != nil && it.cancel != nil {
		it.cancel()
	}
	delete(m.items, id)
	_ = os.Remove(m.confPath(id))
	return m.persistLocked()
}

func (m *TunnelManager) statusLocked(id string) TunnelStatus {
	it := m.items[id]
	return TunnelStatus{ID: id, RemoteAddr: it.cfg.RemoteAddr, Service: it.cfg.Service, LocalAddr: it.cfg.LocalAddr,
		Running: it.running, Restarts: it.restarts, LastError: it.lastErr}
}

// Status reports one tunnel; os.ErrNotExist when unknown.
func (m *TunnelManager) Status(id string) (TunnelStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items[id] == nil {
		return TunnelStatus{}, os.ErrNotExist
	}
	return m.statusLocked(id), nil
}

func (m *TunnelManager) List() []TunnelStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TunnelStatus, 0, len(m.items))
	for id := range m.items {
		out = append(out, m.statusLocked(id))
	}
	return out
}

// Close stops every rathole client (state stays on disk for the next start).
func (m *TunnelManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range m.items {
		if it.cancel != nil {
			it.cancel()
		}
	}
}

// Prefetch downloads rathole ahead of time so the first tunnel request answers quickly.
func (m *TunnelManager) Prefetch() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureBinary()
}

// ensureBinary makes the Node self-sufficient: when rathole is not installed (bare-metal Node or an
// older image) it is downloaded once from the official release, so no reinstall of the Node is needed.
func (m *TunnelManager) ensureBinary() error {
	alt := filepath.Join(filepath.Dir(m.dir), "bin", "rathole")
	for _, path := range []string{m.binary, alt} {
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			m.binary = path
			return nil
		}
	}
	var asset string
	switch runtime.GOARCH {
	case "amd64":
		asset = "rathole-x86_64-unknown-linux-gnu.zip"
	case "arm64":
		asset = "rathole-aarch64-unknown-linux-musl.zip"
	default:
		return fmt.Errorf("invalid: rathole is not available for %s", runtime.GOARCH)
	}
	url := strings.TrimSpace(os.Getenv("RATHOLE_DOWNLOAD_URL"))
	if url == "" {
		url = "https://github.com/rathole-org/rathole/releases/download/" + ratholeVersion + "/" + asset
	}
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("rathole download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("rathole download failed: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("rathole download failed: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("rathole archive is invalid: %w", err)
	}
	var payload []byte
	for _, f := range zr.File {
		if filepath.Base(f.Name) != "rathole" || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		payload, err = io.ReadAll(io.LimitReader(rc, 64<<20))
		rc.Close()
		if err != nil {
			return err
		}
		break
	}
	if len(payload) == 0 {
		return fmt.Errorf("rathole archive is invalid: binary not found")
	}
	for _, target := range []string{alt, m.binary} {
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			continue
		}
		tmp := target + ".tmp"
		if err := os.WriteFile(tmp, payload, 0o755); err != nil {
			continue
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			continue
		}
		m.binary = target
		return nil
	}
	return fmt.Errorf("rathole could not be installed: no writable location")
}
