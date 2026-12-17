package mtproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	idPattern     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	domainPattern = regexp.MustCompile(`^(?i)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	secretPattern = regexp.MustCompile(`^(?i)(?:ee[0-9a-f]{32,538}|(?:dd)?[0-9a-f]{32,64})$`)
)

type Proxy struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Listen     string    `json:"listen"`
	PublicHost string    `json:"public_host"`
	Secret     string    `json:"secret"`
	Domain     string    `json:"domain"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
}

type PublicProxy struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Listen     string    `json:"listen"`
	PublicHost string    `json:"public_host"`
	Domain     string    `json:"domain"`
	Enabled    bool      `json:"enabled"`
	Running    bool      `json:"running"`
	Secret     string    `json:"secret,omitempty"`
	TGURL      string    `json:"tg_url,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type Manager struct {
	mu              sync.Mutex
	path            string
	binary          string
	items           map[string]Proxy
	process         map[string]*exec.Cmd
	cancels         map[string]context.CancelFunc
	done            map[string]chan struct{}
	restartAttempts map[string]int
	closed          bool
}

func NewManager(dataDir, binary string) *Manager {
	if strings.TrimSpace(binary) == "" {
		binary = "/usr/local/bin/mtg"
	}
	return &Manager{
		path:            filepath.Join(dataDir, "mtproto", "proxies.json"),
		binary:          binary,
		items:           make(map[string]Proxy),
		process:         make(map[string]*exec.Cmd),
		cancels:         make(map[string]context.CancelFunc),
		done:            make(map[string]chan struct{}),
		restartAttempts: make(map[string]int),
	}
}

func (m *Manager) LoadAndRestore() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []Proxy
	if err := json.Unmarshal(data, &list); err != nil {
		// Keep the damaged file for recovery and let the node start; leaving it
		// in place would stop every backend from coming up.
		backup := fmt.Sprintf("%s.corrupt-%d", m.path, time.Now().Unix())
		if renameErr := os.Rename(m.path, backup); renameErr != nil {
			return fmt.Errorf("decode MTProto state: %w (backup failed: %v)", err, renameErr)
		}
		log.Printf("[MTProto] damaged state moved to %s: %v", backup, err)
		return nil
	}
	for _, p := range list {
		if err := validateProxy(p); err != nil {
			log.Printf("[MTProto] skipping invalid saved proxy %q: %v", p.ID, err)
			continue
		}
		m.items[p.ID] = p
		if p.Enabled {
			if err := m.startLocked(p); err != nil {
				log.Printf("[MTProto] failed to restore %s: %v", p.ID, err)
				// The port may still be held at boot; retry with backoff.
				m.restartAttempts[p.ID] = 1
				go m.restart(p.ID)
			}
		}
	}
	return nil
}

func (m *Manager) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0700); err != nil {
		return err
	}
	list := make([]Proxy, 0, len(m.items))
	for _, p := range m.items {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, m.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Persist the directory entry as well as file contents so a sudden power
	// loss cannot silently discard the atomic rename on filesystems that require
	// an explicit directory fsync.
	dir, err := os.Open(filepath.Dir(m.path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// validFrontingDomain enforces DNS hostname label rules. The previous broad
// expression accepted malformed labels such as "edge.-example.com", which
// mtg rejects later and surfaced to the Panel as a generic proxy-creation error.
func validFrontingDomain(value string) bool {
	value = strings.TrimSuffix(strings.TrimSpace(value), ".")
	if len(value) < 3 || len(value) > 253 || net.ParseIP(value) != nil {
		return false
	}
	labels := strings.Split(value, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

func validateProxy(p Proxy) error {
	if !idPattern.MatchString(p.ID) {
		return errors.New("invalid proxy id")
	}
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 {
		return errors.New("name is required and must be at most 128 characters")
	}
	host, port, err := net.SplitHostPort(p.Listen)
	if err != nil || port == "" {
		return errors.New("listen must be a host:port address")
	}
	if host == "" {
		return errors.New("listen host cannot be empty")
	}
	if p.PublicHost != "" && (strings.ContainsAny(p.PublicHost, " /\\:@?#") || len(p.PublicHost) > 253 || strings.Contains(p.PublicHost, "..") || (net.ParseIP(p.PublicHost) == nil && !domainPattern.MatchString(p.PublicHost))) {
		return errors.New("invalid public host")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return errors.New("listen port must be between 1 and 65535")
	}
	if !secretPattern.MatchString(p.Secret) {
		return errors.New("invalid MTProto secret: expected 32-64 hexadecimal characters (dd prefix optional), or an ee FakeTLS secret")
	}
	if !validFrontingDomain(p.Domain) {
		return errors.New("invalid fronting domain")
	}
	return nil
}

// listenConflicts treats wildcard listeners as conflicting with every address
// on the same port. Exact-address collisions are rejected even while a proxy
// is disabled, so enabling it later cannot silently steal another proxy's port.
func listenConflicts(left, right string) bool {
	leftHost, leftPort, leftErr := net.SplitHostPort(left)
	rightHost, rightPort, rightErr := net.SplitHostPort(right)
	if leftErr != nil || rightErr != nil || leftPort != rightPort {
		return false
	}
	if leftHost == rightHost {
		return true
	}
	leftIP := net.ParseIP(strings.Trim(leftHost, "[]"))
	rightIP := net.ParseIP(strings.Trim(rightHost, "[]"))
	leftWildcard := leftHost == "" || (leftIP != nil && leftIP.IsUnspecified())
	rightWildcard := rightHost == "" || (rightIP != nil && rightIP.IsUnspecified())
	return leftWildcard || rightWildcard
}

func (m *Manager) ensureListenAvailable(candidate Proxy, exceptID string) error {
	for id, existing := range m.items {
		if id == exceptID {
			continue
		}
		if listenConflicts(candidate.Listen, existing.Listen) {
			return fmt.Errorf("MTProto listen address %s conflicts with proxy %s (%s)", candidate.Listen, id, existing.Listen)
		}
	}
	return nil
}

func (m *Manager) GenerateSecret(domain string) (string, error) {
	if !validFrontingDomain(domain) {
		return "", errors.New("invalid domain")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, m.binary, "generate-secret", "--hex", domain).Output()
	if err != nil {
		return "", fmt.Errorf("mtg generate-secret failed (is mtg installed?): %w", err)
	}
	secret := strings.TrimSpace(string(out))
	if !secretPattern.MatchString(secret) || !strings.HasPrefix(strings.ToLower(secret), "ee") {
		return "", errors.New("mtg returned an invalid Telegram secret")
	}
	return secret, nil
}

func (m *Manager) Create(p Proxy) (PublicProxy, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Listen = strings.TrimSpace(p.Listen)
	p.PublicHost = strings.TrimSpace(strings.TrimSuffix(p.PublicHost, "."))
	p.Domain = strings.TrimSpace(strings.TrimSuffix(p.Domain, "."))
	p.Secret = strings.TrimSpace(p.Secret)
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ID == "" {
		p.ID = fmt.Sprintf("mtp-%d", time.Now().UnixNano())
	}
	if _, exists := m.items[p.ID]; exists {
		return PublicProxy{}, errors.New("proxy id already exists")
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	if err := validateProxy(p); err != nil {
		return PublicProxy{}, err
	}
	if err := m.ensureListenAvailable(p, ""); err != nil {
		return PublicProxy{}, err
	}
	// Publish the desired state before starting the child process. If mtg exits
	// immediately, its supervisor goroutine must already be able to see that
	// this proxy is enabled and eligible for bounded restart.
	m.items[p.ID] = p
	if p.Enabled {
		if err := m.startLocked(p); err != nil {
			delete(m.items, p.ID)
			_ = os.Remove(filepath.Join(filepath.Dir(m.path), p.ID+".toml"))
			return PublicProxy{}, err
		}
	}
	if err := m.persistLocked(); err != nil {
		m.stopLocked(p.ID)
		delete(m.items, p.ID)
		_ = os.Remove(filepath.Join(filepath.Dir(m.path), p.ID+".toml"))
		return PublicProxy{}, err
	}
	return m.publicLocked(p), nil
}

func (m *Manager) writeConfig(p Proxy) (string, error) {
	dir := filepath.Dir(m.path)
	configPath := filepath.Join(dir, p.ID+".toml")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	config := "secret = " + strconv.Quote(p.Secret) + "\nbind-to = " + strconv.Quote(p.Listen) + "\n"
	// Write atomically: a concurrent doctor request must never observe a
	// partially-truncated config while the supervisor is starting a process.
	tmp, err := os.CreateTemp(dir, "."+p.ID+"-*.toml.tmp")
	if err != nil {
		return "", fmt.Errorf("create temporary MTProto config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", err
	}
	if _, err := tmp.WriteString(config); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", fmt.Errorf("write MTProto config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", err
	}
	if err := os.Rename(tmpName, configPath); err != nil {
		cleanup()
		return "", fmt.Errorf("publish MTProto config: %w", err)
	}
	return configPath, nil
}

func (m *Manager) startLocked(p Proxy) error {
	if m.closed {
		return errors.New("MTProto manager is closed")
	}
	if _, ok := m.process[p.ID]; ok {
		return nil
	}
	ln, err := net.Listen("tcp", p.Listen)
	if err != nil {
		return fmt.Errorf("cannot bind MTProto listener %s: %w", p.Listen, err)
	}
	_ = ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	configPath, err := m.writeConfig(p)
	if err != nil {
		cancel()
		return err
	}
	cmd := exec.CommandContext(ctx, m.binary, "run", configPath)
	cmd.Stdout = log.Writer()
	cmd.Stderr = log.Writer()
	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("start mtg: %w", err)
	}
	m.process[p.ID] = cmd
	m.cancels[p.ID] = cancel
	done := make(chan struct{})
	m.done[p.ID] = done
	go func(id string, proc *exec.Cmd, finished chan struct{}, runCtx context.Context) {
		err := proc.Wait()
		// Determine whether this was an unexpected exit before canceling the
		// process context below. Calling cancel first makes runCtx.Err() non-nil
		// and previously suppressed every automatic restart.
		unexpectedExit := err != nil && runCtx.Err() == nil
		close(finished)
		m.mu.Lock()
		shouldRestart := false
		if m.process[id] == proc {
			delete(m.process, id)
			if c := m.cancels[id]; c != nil {
				delete(m.cancels, id)
				c()
			}
			delete(m.done, id)
			if unexpectedExit {
				log.Printf("[MTProto] proxy %s exited unexpectedly: %v", id, err)
				if saved, exists := m.items[id]; exists && saved.Enabled {
					if m.restartAttempts[id] < 5 {
						m.restartAttempts[id]++
						shouldRestart = true
					} else {
						log.Printf("[MTProto] automatic restart attempts exhausted for %s", id)
					}
				}
			}
		}
		m.mu.Unlock()
		if shouldRestart {
			go m.restart(id)
		}
	}(p.ID, cmd, done, ctx)
	go func(id string, proc *exec.Cmd) {
		time.Sleep(60 * time.Second)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.process[id] == proc {
			m.restartAttempts[id] = 0
		}
	}(p.ID, cmd)
	return nil
}

func (m *Manager) restart(id string) {
	m.mu.Lock()
	attempt := m.restartAttempts[id]
	if attempt < 1 || attempt > 5 {
		m.mu.Unlock()
		return
	}
	delay := time.Second << (attempt - 1)
	m.mu.Unlock()
	time.Sleep(delay)
	m.mu.Lock()
	p, exists := m.items[id]
	if !exists || !p.Enabled || m.process[id] != nil {
		m.mu.Unlock()
		return
	}
	err := m.startLocked(p)
	shouldRetry := false
	if err != nil && m.restartAttempts[id] < 5 {
		m.restartAttempts[id]++
		shouldRetry = true
	}
	m.mu.Unlock()
	if err != nil {
		log.Printf("[MTProto] restart attempt %d for %s failed: %v", attempt, id, err)
	}
	if shouldRetry {
		go m.restart(id)
	}
}

func (m *Manager) stopLocked(id string) {
	if cancel := m.cancels[id]; cancel != nil {
		cancel()
		delete(m.cancels, id)
	}
	if done := m.done[id]; done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			if proc := m.process[id]; proc != nil && proc.Process != nil {
				_ = proc.Process.Kill()
				select {
				case <-done:
				case <-time.After(time.Second):
				}
			}
		}
		delete(m.done, id)
	}
	delete(m.process, id)
}

// Update replaces a proxy's configuration transactionally. The old process and
// persisted definition are restored if validation, bind, or persistence fails.
func (m *Manager) Update(id string, next Proxy) (PublicProxy, error) {
	next.Name = strings.TrimSpace(next.Name)
	next.Listen = strings.TrimSpace(next.Listen)
	next.PublicHost = strings.TrimSpace(strings.TrimSuffix(next.PublicHost, "."))
	next.Domain = strings.TrimSpace(strings.TrimSuffix(next.Domain, "."))
	next.Secret = strings.TrimSpace(next.Secret)
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.items[id]
	if !ok {
		return PublicProxy{}, os.ErrNotExist
	}
	next.ID = id
	next.CreatedAt = old.CreatedAt
	if strings.TrimSpace(next.Secret) == "" {
		if next.Domain == old.Domain {
			next.Secret = old.Secret
		} else {
			secret, err := m.GenerateSecret(next.Domain)
			if err != nil {
				return PublicProxy{}, err
			}
			next.Secret = secret
		}
	}
	if err := validateProxy(next); err != nil {
		return PublicProxy{}, err
	}
	if err := m.ensureListenAvailable(next, id); err != nil {
		return PublicProxy{}, err
	}
	// Stop the old listener before validating the replacement bind address.
	wasRunning := m.process[id] != nil
	m.stopLocked(id)
	m.items[id] = next
	if next.Enabled {
		if err := m.startLocked(next); err != nil {
			m.items[id] = old
			if old.Enabled || wasRunning {
				_ = m.startLocked(old)
			}
			return PublicProxy{}, err
		}
	} else {
		_ = os.Remove(filepath.Join(filepath.Dir(m.path), id+".toml"))
	}
	if err := m.persistLocked(); err != nil {
		m.stopLocked(id)
		m.items[id] = old
		if old.Enabled || wasRunning {
			_ = m.startLocked(old)
		}
		return PublicProxy{}, err
	}
	return m.publicLocked(next), nil
}

func (m *Manager) SetEnabled(id string, enabled bool) (PublicProxy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.items[id]
	if !ok {
		return PublicProxy{}, os.ErrNotExist
	}
	old := p
	p.Enabled = enabled
	// Store the new desired state before start/stop so the process supervisor
	// observes the correct restart policy even if mtg exits immediately.
	m.items[id] = p
	if enabled {
		m.restartAttempts[id] = 0
		if err := m.startLocked(p); err != nil {
			m.items[id] = old
			_ = os.Remove(filepath.Join(filepath.Dir(m.path), id+".toml"))
			return PublicProxy{}, err
		}
	} else {
		m.stopLocked(id)
		delete(m.restartAttempts, id)
	}
	if err := m.persistLocked(); err != nil {
		m.items[id] = old
		if old.Enabled {
			_ = m.startLocked(old)
		} else {
			m.stopLocked(id)
			_ = os.Remove(filepath.Join(filepath.Dir(m.path), id+".toml"))
		}
		return PublicProxy{}, err
	}
	return m.publicLocked(p), nil
}

func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[id]; !ok {
		return os.ErrNotExist
	}
	old := m.items[id]
	m.stopLocked(id)
	delete(m.items, id)
	delete(m.restartAttempts, id)
	if err := m.persistLocked(); err != nil {
		m.items[id] = old
		if old.Enabled {
			_ = m.startLocked(old)
		}
		return err
	}
	_ = os.Remove(filepath.Join(filepath.Dir(m.path), id+".toml"))
	return nil
}

func (m *Manager) List() []PublicProxy {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PublicProxy, 0, len(m.items))
	for _, p := range m.items {
		out = append(out, m.publicLocked(p))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) publicLocked(p Proxy) PublicProxy {
	host, port, _ := net.SplitHostPort(p.Listen)
	_ = host
	server := p.PublicHost
	if server == "" && host != "0.0.0.0" && host != "::" {
		server = host
	}
	result := PublicProxy{ID: p.ID, Name: p.Name, Listen: p.Listen, PublicHost: server, Domain: p.Domain, Enabled: p.Enabled,
		Running: m.process[p.ID] != nil, Secret: p.Secret, CreatedAt: p.CreatedAt}
	if server != "" {
		result.TGURL = "tg://proxy?server=" + url.QueryEscape(server) + "&port=" + url.QueryEscape(port) + "&secret=" + url.QueryEscape(p.Secret)
	}
	return result
}

// Close stops every managed child process during Node shutdown.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for id := range m.process {
		m.stopLocked(id)
	}
}

// Test runs mtg's own connectivity/configuration diagnostics for a saved proxy.
func (m *Manager) Test(id string) (string, error) {
	m.mu.Lock()
	if !idPattern.MatchString(id) {
		m.mu.Unlock()
		return "", errors.New("invalid proxy id")
	}
	p, ok := m.items[id]
	if !ok {
		m.mu.Unlock()
		return "", os.ErrNotExist
	}
	m.mu.Unlock()
	// Use a private, disposable config for diagnostics so a test does not
	// overwrite the live supervisor config or leave another copy of the secret.
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	configFile, err := os.CreateTemp(dir, ".mtproto-doctor-*.toml")
	if err != nil {
		return "", fmt.Errorf("create temporary MTProto diagnostic config: %w", err)
	}
	configPath := configFile.Name()
	defer os.Remove(configPath)
	if err := configFile.Chmod(0600); err != nil {
		_ = configFile.Close()
		return "", err
	}
	config := "secret = " + strconv.Quote(p.Secret) + "\nbind-to = " + strconv.Quote(p.Listen) + "\n"
	if _, err := configFile.WriteString(config); err != nil {
		_ = configFile.Close()
		return "", fmt.Errorf("write temporary MTProto diagnostic config: %w", err)
	}
	if err := configFile.Sync(); err != nil {
		_ = configFile.Close()
		return "", err
	}
	if err := configFile.Close(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, m.binary, "doctor", configPath).CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("mtg doctor failed: %w", err)
	}
	return string(output), nil
}
