package rest

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Outbound generators for the panel's "Outbounds" page. Each returns a ready Xray
// outbound JSON object; the panel adds it to the core config and routes inbounds to
// its tag with ordinary routing rules. Nothing here touches the running core.

var outboundHTTP = &http.Client{Timeout: 20 * time.Second}

func wgKeypair() (priv, pub string, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(k.Bytes()), base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

func getJSON(req *http.Request, dst any) error {
	resp, err := outboundHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, dst)
}

func wgOutbound(tag, priv string, addrs []string, pub, endpoint string, reserved []int) map[string]any {
	settings := map[string]any{
		"secretKey": priv, "address": addrs, "mtu": 1280,
		"peers": []map[string]any{{"publicKey": pub, "endpoint": endpoint, "allowedIPs": []string{"0.0.0.0/0", "::/0"}}},
	}
	if len(reserved) == 3 {
		settings["reserved"] = reserved
	}
	return map[string]any{"tag": tag, "protocol": "wireguard", "settings": settings}
}

// CreateWarpOutbound registers a Cloudflare WARP device and returns a wireguard outbound.
func (s *Service) CreateWarpOutbound(w http.ResponseWriter, r *http.Request) {
	priv, pub, err := wgKeypair()
	if err != nil {
		http.Error(w, "key generation failed", http.StatusInternalServerError)
		return
	}
	payload, _ := json.Marshal(map[string]any{"key": pub, "install_id": "", "fcm_token": "", "tos": time.Now().UTC().Format(time.RFC3339), "type": "Android", "model": "PC", "locale": "en_US"})
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://api.cloudflareclient.com/v0a2158/reg", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("CF-Client-Version", "a-6.3-2158")
	var out struct {
		ClientID string `json:"client_id"`
		Config   struct {
			Peers []struct {
				PublicKey string `json:"public_key"`
				Endpoint  struct {
					Host string `json:"host"`
				} `json:"endpoint"`
			} `json:"peers"`
			Interface struct {
				Addresses struct {
					V4 string `json:"v4"`
					V6 string `json:"v6"`
				} `json:"addresses"`
			} `json:"interface"`
		} `json:"config"`
	}
	if err := getJSON(req, &out); err != nil || len(out.Config.Peers) == 0 {
		http.Error(w, "WARP registration failed", http.StatusBadGateway)
		return
	}
	var reserved []int
	if raw, err := base64.StdEncoding.DecodeString(out.ClientID); err == nil && len(raw) >= 3 {
		reserved = []int{int(raw[0]), int(raw[1]), int(raw[2])}
	}
	ep := out.Config.Peers[0].Endpoint.Host
	if ep == "" {
		ep = "engage.cloudflareclient.com:2408"
	}
	ob := wgOutbound("warp", priv, []string{out.Config.Interface.Addresses.V4 + "/32", out.Config.Interface.Addresses.V6 + "/128"}, out.Config.Peers[0].PublicKey, ep, reserved)
	reply(w, map[string]any{"outbound": ob}, nil)
}

// CreateNordOutbound turns a NordVPN access token into a NordLynx (wireguard) outbound.
func (s *Service) CreateNordOutbound(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Token     string `json:"token"`
		CountryID int    `json:"country_id"`
		Tag       string `json:"tag"`
	}
	if !decodeJSON(w, r, &b) {
		return
	}
	if b.Token == "" {
		http.Error(w, "token is required", http.StatusBadRequest)
		return
	}
	if b.Tag == "" {
		b.Tag = "nord"
	}
	creds, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://api.nordvpn.com/v1/users/services/credentials", nil)
	creds.SetBasicAuth("token", b.Token)
	var c struct {
		Key string `json:"nordlynx_private_key"`
	}
	if err := getJSON(creds, &c); err != nil || c.Key == "" {
		http.Error(w, "NordVPN token rejected", http.StatusBadGateway)
		return
	}
	q := url.Values{"limit": {"1"}, "filters[servers_technologies][identifier]": {"wireguard_udp"}}
	if b.CountryID > 0 {
		q.Set("filters[country_id]", strconv.Itoa(b.CountryID))
	}
	srvReq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://api.nordvpn.com/v1/servers/recommendations?"+q.Encode(), nil)
	var servers []struct {
		Station      string `json:"station"`
		Technologies []struct {
			Identifier string                         `json:"identifier"`
			Metadata   []struct{ Name, Value string } `json:"metadata"`
		} `json:"technologies"`
	}
	if err := getJSON(srvReq, &servers); err != nil || len(servers) == 0 {
		http.Error(w, "no NordVPN WireGuard server found", http.StatusBadGateway)
		return
	}
	var pub string
	for _, t := range servers[0].Technologies {
		if t.Identifier == "wireguard_udp" {
			for _, m := range t.Metadata {
				if m.Name == "public_key" {
					pub = m.Value
				}
			}
		}
	}
	if pub == "" {
		http.Error(w, "NordVPN server has no public key", http.StatusBadGateway)
		return
	}
	reply(w, map[string]any{"outbound": wgOutbound(b.Tag, c.Key, []string{"10.5.0.2/32"}, pub, servers[0].Station+":51820", nil)}, nil)
}

// Psiphon runs as a sidecar (psiphon-tunnel-core) that exposes a local SOCKS5 port;
// Xray reaches it through an ordinary socks outbound.
type psiphonState struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	port   int
}

var psiphon psiphonState

func psiphonBinary() string {
	if p := os.Getenv("PSIPHON_EXECUTABLE_PATH"); p != "" {
		return p
	}
	return "/usr/local/bin/psiphon-tunnel-core"
}

// StartPsiphon body: {"config": {...psiphon client config...}, "socks_port": 10808}.
// The config must carry the operator's own PropagationChannelId/SponsorId.
func (s *Service) StartPsiphon(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Config    map[string]any `json:"config"`
		SocksPort int            `json:"socks_port"`
	}
	if !decodeJSON(w, r, &b) {
		return
	}
	if b.SocksPort < 1024 || b.SocksPort > 65535 || len(b.Config) == 0 {
		http.Error(w, "config and socks_port (1024-65535) are required", http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(psiphonBinary()); err != nil {
		http.Error(w, "psiphon-tunnel-core is not installed on this node", http.StatusServiceUnavailable)
		return
	}
	dir := filepath.Join(os.TempDir(), "idont-psiphon")
	_ = os.MkdirAll(dir, 0o700)
	b.Config["LocalSocksProxyPort"] = b.SocksPort
	b.Config["LocalHttpProxyPort"] = 0
	b.Config["DataRootDirectory"] = dir
	cfgPath := filepath.Join(dir, "config.json")
	data, _ := json.Marshal(b.Config)
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		http.Error(w, "cannot write config", http.StatusInternalServerError)
		return
	}
	psiphon.mu.Lock()
	defer psiphon.mu.Unlock()
	if psiphon.cancel != nil {
		psiphon.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	psiphon.cancel, psiphon.port = cancel, b.SocksPort
	go func() { // supervised: restart with backoff until stopped
		for delay := 2 * time.Second; ctx.Err() == nil; delay = min(delay*2, time.Minute) {
			err := exec.CommandContext(ctx, psiphonBinary(), "-config", cfgPath).Run()
			if ctx.Err() == nil {
				log.Printf("[Psiphon] exited: %v; restarting in %s", err, delay)
				select {
				case <-ctx.Done():
				case <-time.After(delay):
				}
			}
		}
	}()
	ob := map[string]any{"tag": "psiphon", "protocol": "socks", "settings": map[string]any{"servers": []map[string]any{{"address": "127.0.0.1", "port": b.SocksPort}}}}
	reply(w, map[string]any{"outbound": ob}, nil)
}

func (s *Service) StopPsiphon(w http.ResponseWriter, _ *http.Request) {
	psiphon.mu.Lock()
	defer psiphon.mu.Unlock()
	if psiphon.cancel != nil {
		psiphon.cancel()
		psiphon.cancel = nil
	}
	reply(w, map[string]string{"status": "stopped"}, nil)
}
