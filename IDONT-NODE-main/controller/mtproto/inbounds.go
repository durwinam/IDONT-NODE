package mtproto

// Multi-client MTProto inbounds with per-client volume and expiry limits.
// mtg serves one secret per process, so every active client gets its own mtg on
// loopback and this relay picks it by the FakeTLS ClientHello HMAC.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Client struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Secret     string     `json:"secret"`
	Enabled    bool       `json:"enabled"`
	Quota      string     `json:"quota"`
	QuotaReset string     `json:"quota_reset"`
	Expires    string     `json:"expires"`
	BytesIn    int64      `json:"bytes_in"`
	BytesOut   int64      `json:"bytes_out"`
	Period     string     `json:"period,omitempty"`
	LastSeen   *time.Time `json:"last_seen,omitempty"`
}

type Inbound struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	ListenHost string    `json:"listen_host"`
	PublicHost string    `json:"public_host"`
	Port       int       `json:"port"`
	Domain     string    `json:"domain"`
	Enabled    bool      `json:"enabled"`
	Clients    []*Client `json:"clients"`
	AdTag      string    `json:"ad_tag,omitempty"` // sponsor channel promotion tag (32 hex), served by telemt
	KeepAdTag  bool      `json:"-"`                // set by the API when the request did not mention ad_tag
}

type ClientStats struct {
	Connections    int        `json:"connections"`
	BytesIn        int64      `json:"bytes_in"`
	BytesOut       int64      `json:"bytes_out"`
	QuotaUsed      int64      `json:"quota_used"`
	Quota          int64      `json:"quota,omitempty"`
	QuotaRemaining int64      `json:"quota_remaining,omitempty"`
	LastSeen       *time.Time `json:"last_seen,omitempty"`
}

type backend struct {
	addr   string
	secret string
	adTag  string
	cancel context.CancelFunc
}

type InboundManager struct {
	mu        sync.Mutex
	path      string
	binary    string
	telemtBinary string
	telemtMu     sync.Mutex
	items     map[string]*Inbound
	listeners map[string]net.Listener
	backends  map[string]*backend
	conns     map[string]map[net.Conn]struct{}
	retryAt   map[string]time.Time
	dirty     bool
	closed    bool
	stop      chan struct{}
}

func NewInboundManager(dataDir, binary string) *InboundManager {
	if strings.TrimSpace(binary) == "" {
		binary = "/usr/local/bin/mtg"
	}
	return &InboundManager{
		path: filepath.Join(dataDir, "mtproto", "inbounds.json"), binary: binary,
		items: map[string]*Inbound{}, listeners: map[string]net.Listener{}, backends: map[string]*backend{},
		conns: map[string]map[net.Conn]struct{}{}, retryAt: map[string]time.Time{}, stop: make(chan struct{}),
	}
}

// Start restores saved inbounds and begins enforcing limits.
func (m *InboundManager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		var list []*Inbound
		if err := json.Unmarshal(data, &list); err != nil {
			backup := fmt.Sprintf("%s.corrupt-%d", m.path, time.Now().Unix())
			if renameErr := os.Rename(m.path, backup); renameErr != nil {
				return renameErr
			}
			log.Printf("[MTProto] damaged inbound state moved to %s: %v", backup, err)
		}
		for _, in := range list {
			if in == nil || !idPattern.MatchString(in.ID) {
				log.Printf("[MTProto] skipping saved inbound with invalid id")
				continue
			}
			// Client ids are used in config file names as well.
			clients := in.Clients[:0]
			for _, c := range in.Clients {
				if c != nil && idPattern.MatchString(c.ID) {
					clients = append(clients, c)
				} else {
					log.Printf("[MTProto] skipping saved client with invalid id in inbound %s", in.ID)
				}
			}
			in.Clients = clients
			m.items[in.ID] = in
		}
	}
	m.reconcileLocked()
	go m.loop()
	return nil
}

func (m *InboundManager) loop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			m.mu.Lock()
			m.reconcileLocked()
			if m.dirty {
				if err := m.saveLocked(); err != nil {
					log.Printf("[MTProto] save usage: %v", err)
				}
			}
			m.mu.Unlock()
		}
	}
}

func (m *InboundManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	close(m.stop)
	if m.dirty {
		_ = m.saveLocked()
	}
	for id := range m.listeners {
		m.closeListenerLocked(id)
	}
	for id := range m.backends {
		m.stopBackendLocked(id)
	}
}

func (m *InboundManager) saveLocked() error {
	list := make([]*Inbound, 0, len(m.items))
	for _, in := range m.items {
		list = append(list, in)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, m.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Persist the rename itself so a power loss cannot drop it.
	if dir, derr := os.Open(filepath.Dir(m.path)); derr == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	m.dirty = false
	return nil
}

// ParseQuota accepts values such as 500MB or 1.5 GB (1024 based). Empty means unlimited.
func ParseQuota(value string) (int64, error) {
	v := strings.ToUpper(strings.TrimSpace(value))
	if v == "" {
		return 0, nil
	}
	mult := float64(1)
	for _, unit := range []struct {
		suffix string
		mult   float64
	}{{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(v, unit.suffix) {
			v, mult = strings.TrimSpace(strings.TrimSuffix(v, unit.suffix)), unit.mult
			break
		}
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || !(n > 0) || n*mult > float64(1<<62) {
		return 0, errors.New("invalid quota: use for example 500MB or 10GB")
	}
	return int64(n * mult), nil
}

// parseExpiry treats a bare date as valid through the end of that day (UTC).
func parseExpiry(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse("2006-01-02", value); err == nil {
		return t.Add(24 * time.Hour), nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, errors.New("invalid expiry: use YYYY-MM-DD")
	}
	return t, nil
}

func active(c *Client, now time.Time) bool {
	if !c.Enabled {
		return false
	}
	expires, err := parseExpiry(c.Expires)
	if err != nil || (!expires.IsZero() && !now.Before(expires)) {
		return false
	}
	quota, err := ParseQuota(c.Quota)
	return err == nil && (quota == 0 || c.BytesIn+c.BytesOut < quota)
}

func (m *InboundManager) reconcileLocked() {
	if m.closed {
		return
	}
	now := time.Now().UTC()
	wanted := map[string]bool{}
	for id, in := range m.items {
		for _, c := range in.Clients {
			if period := now.Format("2006-01"); c.QuotaReset == "monthly" && c.Period != period {
				if c.Period != "" {
					c.BytesIn, c.BytesOut = 0, 0
				}
				c.Period, m.dirty = period, true
			}
			if in.Enabled && active(c, now) {
				wanted[c.ID] = true
				if b := m.backends[c.ID]; b != nil && (b.secret != c.Secret || b.adTag != in.AdTag) {
					m.stopBackendLocked(c.ID)
				}
				if m.backends[c.ID] == nil && now.After(m.retryAt[c.ID]) {
					if err := m.startBackendLocked(c, in.AdTag); err != nil {
						m.retryAt[c.ID] = now.Add(10 * time.Second)
						log.Printf("[MTProto] client %s: %v", c.ID, err)
					}
				}
			} else {
				m.dropConnsLocked(c.ID)
			}
		}
		if in.Enabled && m.listeners[id] == nil {
			if err := m.listenLocked(in); err != nil {
				log.Printf("[MTProto] inbound %s: %v", id, err)
			}
		}
		if !in.Enabled {
			m.closeListenerLocked(id)
		}
	}
	for id := range m.backends {
		if !wanted[id] {
			m.stopBackendLocked(id)
		}
	}
}

func address(in *Inbound) string { return net.JoinHostPort(in.ListenHost, strconv.Itoa(in.Port)) }

func (m *InboundManager) listenLocked(in *Inbound) error {
	listener, err := net.Listen("tcp", address(in))
	if err != nil {
		return fmt.Errorf("cannot bind %s: %w", address(in), err)
	}
	m.listeners[in.ID] = listener
	id := in.ID
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				time.Sleep(200 * time.Millisecond)
				continue
			}
			go m.serve(id, conn)
		}
	}()
	return nil
}

func (m *InboundManager) closeListenerLocked(id string) {
	if l := m.listeners[id]; l != nil {
		_ = l.Close()
		delete(m.listeners, id)
	}
	m.dropConnsLocked("fallback:" + id)
}

func (m *InboundManager) dropConnsLocked(key string) {
	for conn := range m.conns[key] {
		_ = conn.Close()
	}
	delete(m.conns, key)
}

func (m *InboundManager) stopBackendLocked(id string) {
	if b := m.backends[id]; b != nil {
		b.cancel()
		delete(m.backends, id)
	}
	m.dropConnsLocked(id)
}

func (m *InboundManager) configFile(id string) string {
	return filepath.Join(filepath.Dir(m.path), "inbound-"+id+".toml")
}

func (m *InboundManager) startBackendLocked(c *Client, adTag string) error {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	cfg := fmt.Sprintf("secret = %q\nbind-to = %q\n", c.Secret, addr)
	bin, args := m.binary, []string{"run", m.configFile(c.ID)}
	if adTag != "" {
		// Proxies with a sponsor tag run on telemt; if it is unavailable fall back to mtg so the proxy stays up.
		if tbin := m.telemtExisting(); tbin == "" {
			log.Printf("[MTProto] client %s: telemt is not installed, serving without the sponsor tag", c.ID)
		} else if tcfg, err := telemtConfig(c.Secret, addr, adTag); err != nil {
			log.Printf("[MTProto] client %s: %v, serving without the sponsor tag", c.ID, err)
		} else {
			cfg, bin, args = tcfg, tbin, []string{m.configFile(c.ID)}
		}
	}
	if err := os.WriteFile(m.configFile(c.ID), []byte(cfg), 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	b := &backend{addr: addr, secret: c.Secret, adTag: adTag, cancel: cancel}
	id := c.ID
	m.backends[id] = b
	go func() {
		err := cmd.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.backends[id] == b {
			log.Printf("[MTProto] client %s backend exited: %v", id, err)
			cancel()
			delete(m.backends, id)
			m.retryAt[id] = time.Now().Add(5 * time.Second)
		}
	}()
	return nil
}

// matchHello reports whether a ClientHello record was signed with this secret.
func matchHello(record []byte, secret string) bool {
	raw, err := hex.DecodeString(secret)
	if err != nil || len(raw) < 17 || raw[0] != 0xee || len(record) < 43 || record[0] != 0x16 || record[5] != 0x01 {
		return false
	}
	zeroed := append([]byte(nil), record...)
	for i := 11; i < 43; i++ {
		zeroed[i] = 0
	}
	mac := hmac.New(sha256.New, raw[1:17])
	mac.Write(zeroed)
	return hmac.Equal(mac.Sum(nil)[:28], record[11:39])
}

func readHello(conn net.Conn) ([]byte, error) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	head := make([]byte, 5)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(head[3:5]))
	if head[0] != 0x16 || n == 0 || n > 16384 {
		return head, nil
	}
	record := make([]byte, 5+n)
	copy(record, head)
	_, err := io.ReadFull(conn, record[5:])
	return record, err
}

func (m *InboundManager) serve(inboundID string, conn net.Conn) {
	defer conn.Close()
	hello, err := readHello(conn)
	if err != nil {
		return
	}
	m.mu.Lock()
	in := m.items[inboundID]
	if in == nil || !in.Enabled || m.closed {
		m.mu.Unlock()
		return
	}
	var client *Client
	key, addr := "fallback:"+inboundID, ""
	for _, c := range in.Clients {
		if matchHello(hello, c.Secret) {
			client, key = c, c.ID
			break
		}
	}
	if client != nil {
		if b := m.backends[client.ID]; b != nil && active(client, time.Now().UTC()) {
			addr = b.addr
			now := time.Now().UTC()
			client.LastSeen = &now
		}
	} else {
		// Unknown peers go to any mtg so it can do its usual domain fronting.
		for _, c := range in.Clients {
			if b := m.backends[c.ID]; b != nil {
				addr = b.addr
				break
			}
		}
	}
	if addr == "" {
		m.mu.Unlock()
		return
	}
	if m.conns[key] == nil {
		m.conns[key] = map[net.Conn]struct{}{}
	}
	m.conns[key][conn] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.conns[key], conn)
		m.mu.Unlock()
	}()

	var upstream net.Conn
	for attempt := 0; attempt < 10; attempt++ {
		if upstream, err = net.DialTimeout("tcp", addr, time.Second); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		return
	}
	defer upstream.Close()
	if _, err := upstream.Write(hello); err != nil {
		return
	}
	m.count(client, len(hello), 0)

	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn, up bool) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32*1024)
		for {
			n, readErr := src.Read(buf)
			if n > 0 {
				if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
					return
				}
				if up {
					m.count(client, n, 0)
				} else {
					m.count(client, 0, n)
				}
			}
			if readErr != nil {
				return
			}
		}
	}
	go pipe(upstream, conn, true)
	go pipe(conn, upstream, false)
	<-done
	_ = conn.Close()
	_ = upstream.Close()
	<-done
}

func (m *InboundManager) count(c *Client, in, out int) {
	if c == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c.BytesIn += int64(in)
	c.BytesOut += int64(out)
	m.dirty = true
	if quota, _ := ParseQuota(c.Quota); quota > 0 && c.BytesIn+c.BytesOut >= quota {
		m.stopBackendLocked(c.ID)
	}
}

func newID(prefix string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

func copyInbound(in *Inbound) Inbound {
	out := *in
	out.Clients = make([]*Client, len(in.Clients))
	for i, c := range in.Clients {
		cp := *c
		out.Clients[i] = &cp
	}
	return out
}

func (m *InboundManager) List() []Inbound {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Inbound, 0, len(m.items))
	for _, in := range m.items {
		out = append(out, copyInbound(in))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

func (m *InboundManager) Get(id string) (Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in := m.items[id]; in != nil {
		return copyInbound(in), nil
	}
	return Inbound{}, os.ErrNotExist
}

// Save creates an inbound (empty id) or edits one, keeping its clients.
func (m *InboundManager) Save(id string, p Inbound) (Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ListenHost == "" {
		p.ListenHost = "0.0.0.0"
	}
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 {
		return Inbound{}, errors.New("name is required and must be at most 128 characters")
	}
	if p.Port < 1 || p.Port > 65535 || !validFrontingDomain(p.Domain) {
		return Inbound{}, errors.New("invalid port or fronting domain")
	}
	old := m.items[id]
	if id != "" && old == nil {
		return Inbound{}, os.ErrNotExist
	}
	if p.KeepAdTag && old != nil {
		p.AdTag = old.AdTag
	}
	p.KeepAdTag = false
	p.AdTag = strings.ToLower(strings.TrimSpace(p.AdTag))
	if p.AdTag != "" && !adTagRe.MatchString(p.AdTag) {
		return Inbound{}, errors.New("invalid ad_tag: expected 32 hex characters")
	}
	for otherID, other := range m.items {
		if otherID != id && listenConflicts(address(&p), address(other)) {
			return Inbound{}, fmt.Errorf("cannot bind %s: already used by inbound %s", address(&p), other.Name)
		}
	}
	if old == nil {
		var err error
		if p.ID, err = newID("in-"); err != nil {
			return Inbound{}, err
		}
		p.Clients = []*Client{}
	} else {
		p.ID, p.Clients = old.ID, old.Clients
	}
	if old == nil || address(old) != address(&p) {
		probe, err := net.Listen("tcp", address(&p))
		if err != nil {
			return Inbound{}, fmt.Errorf("cannot bind %s: %w", address(&p), err)
		}
		_ = probe.Close()
		m.closeListenerLocked(id)
	}
	if old != nil && old.Domain != p.Domain {
		for _, c := range p.Clients {
			if len(c.Secret) >= 34 {
				c.Secret = c.Secret[:34] + hex.EncodeToString([]byte(p.Domain))
			}
		}
	}
	m.items[p.ID] = &p
	m.reconcileLocked()
	if err := m.saveLocked(); err != nil {
		// Do not keep a state that was never persisted.
		if old == nil {
			delete(m.items, p.ID)
		} else {
			m.items[p.ID] = old
		}
		m.reconcileLocked()
		return Inbound{}, err
	}
	return copyInbound(&p), nil
}

func (m *InboundManager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.items[id]
	if in == nil {
		return os.ErrNotExist
	}
	m.closeListenerLocked(id)
	for _, c := range in.Clients {
		m.stopBackendLocked(c.ID)
		_ = os.Remove(m.configFile(c.ID))
	}
	delete(m.items, id)
	return m.saveLocked()
}

func (m *InboundManager) findLocked(inboundID, clientID string) (*Inbound, int, error) {
	if in := m.items[inboundID]; in != nil {
		for i, c := range in.Clients {
			if c.ID == clientID {
				return in, i, nil
			}
		}
	}
	return nil, 0, os.ErrNotExist
}

// SaveClient adds a client (empty clientID) or edits one, keeping its usage.
func (m *InboundManager) SaveClient(inboundID, clientID string, p Client) (Inbound, error) {
	if _, err := exec.LookPath(m.binary); err != nil {
		return Inbound{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.items[inboundID]
	if in == nil {
		return Inbound{}, os.ErrNotExist
	}
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 {
		return Inbound{}, errors.New("name is required and must be at most 128 characters")
	}
	if _, err := ParseQuota(p.Quota); err != nil {
		return Inbound{}, err
	}
	if _, err := parseExpiry(p.Expires); err != nil {
		return Inbound{}, err
	}
	if p.QuotaReset == "" {
		p.QuotaReset = "none"
	}
	if p.QuotaReset != "none" && p.QuotaReset != "monthly" {
		return Inbound{}, errors.New("invalid quota_reset: use none or monthly")
	}
	index := -1
	if clientID != "" {
		var err error
		if _, index, err = m.findLocked(inboundID, clientID); err != nil {
			return Inbound{}, err
		}
		old := in.Clients[index]
		p.ID, p.BytesIn, p.BytesOut, p.Period, p.LastSeen = old.ID, old.BytesIn, old.BytesOut, old.Period, old.LastSeen
		if p.Secret == "" {
			p.Secret = old.Secret
		}
	} else {
		var err error
		if p.ID, err = newID("cl-"); err != nil {
			return Inbound{}, err
		}
		if p.Secret == "" {
			key := make([]byte, 16)
			if _, err := rand.Read(key); err != nil {
				return Inbound{}, err
			}
			p.Secret = "ee" + hex.EncodeToString(key) + hex.EncodeToString([]byte(in.Domain))
		}
	}
	p.Secret = strings.ToLower(p.Secret)
	if raw, err := hex.DecodeString(p.Secret); err != nil || len(raw) < 18 || raw[0] != 0xee {
		return Inbound{}, errors.New("invalid secret: an ee FakeTLS secret is required")
	}
	for _, c := range in.Clients {
		if c.ID != p.ID && c.Secret[:34] == p.Secret[:34] {
			return Inbound{}, errors.New("secret already exists on this inbound")
		}
	}
	// *p is stored in place so live connections keep counting on the same object.
	if index >= 0 {
		*in.Clients[index] = p
		m.dropConnsLocked(p.ID)
	} else {
		if len(in.Clients) == 0 && p.Enabled {
			in.Enabled = true // the first client starts the inbound
		}
		in.Clients = append(in.Clients, &p)
	}
	delete(m.retryAt, p.ID)
	m.reconcileLocked()
	return copyInbound(in), m.saveLocked()
}

func (m *InboundManager) SetClientEnabled(inboundID, clientID string, enabled bool) (Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in, i, err := m.findLocked(inboundID, clientID)
	if err != nil {
		return Inbound{}, err
	}
	in.Clients[i].Enabled = enabled
	m.reconcileLocked()
	return copyInbound(in), m.saveLocked()
}

func (m *InboundManager) ResetQuota(inboundID, clientID string) (Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in, i, err := m.findLocked(inboundID, clientID)
	if err != nil {
		return Inbound{}, err
	}
	in.Clients[i].BytesIn, in.Clients[i].BytesOut = 0, 0
	m.reconcileLocked()
	return copyInbound(in), m.saveLocked()
}

func (m *InboundManager) DeleteClient(inboundID, clientID string) (Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in, i, err := m.findLocked(inboundID, clientID)
	if err != nil {
		return Inbound{}, err
	}
	m.stopBackendLocked(clientID)
	_ = os.Remove(m.configFile(clientID))
	in.Clients = append(in.Clients[:i], in.Clients[i+1:]...)
	m.reconcileLocked()
	return copyInbound(in), m.saveLocked()
}

func (m *InboundManager) Stats(id string) (int, map[string]ClientStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.items[id]
	if in == nil {
		return 0, nil, os.ErrNotExist
	}
	total, users := 0, map[string]ClientStats{}
	for _, c := range in.Clients {
		quota, _ := ParseQuota(c.Quota)
		s := ClientStats{Connections: len(m.conns[c.ID]), BytesIn: c.BytesIn, BytesOut: c.BytesOut,
			QuotaUsed: c.BytesIn + c.BytesOut, Quota: quota, LastSeen: c.LastSeen}
		if quota > s.QuotaUsed {
			s.QuotaRemaining = quota - s.QuotaUsed
		}
		total += s.Connections
		users[c.ID] = s
	}
	return total, users, nil
}

// Test runs mtg doctor with the first client's configuration.
func (m *InboundManager) Test(id string) (string, error) {
	in, err := m.Get(id)
	if err != nil {
		return "", err
	}
	if len(in.Clients) == 0 {
		return "", errors.New("a client is required before testing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	path := m.configFile("test-" + in.ID)
	cfg := fmt.Sprintf("secret = %q\nbind-to = %q\n", in.Clients[0].Secret, address(&in))
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		return "", err
	}
	defer os.Remove(path)
	out, err := exec.CommandContext(ctx, m.binary, "doctor", path).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("mtg doctor: %v: %s", err, out)
	}
	return string(out), nil
}
