package mtproto

// Sponsor-channel ("Proxy Sponsor") support. mtg v2 removed promotion tags, so proxies that have an
// ad tag are served by telemt (Rust MTProxy with middle-proxy mode) behind the same relay; all other
// proxies keep using mtg. telemt is downloaded on first use, no Node reinstall is needed.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var adTagRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// parseEESecret splits an "ee" fake-TLS secret into its 32-hex key and the fronting domain.
func parseEESecret(secret string) (key, domain string, err error) {
	raw, err := hex.DecodeString(secret)
	if err != nil || len(raw) < 18 || raw[0] != 0xee {
		return "", "", errors.New("invalid ee secret")
	}
	return hex.EncodeToString(raw[1:17]), string(raw[17:]), nil
}

// telemtConfig renders a single-user telemt config that listens on addr (loopback, behind the relay).
func telemtConfig(secret, addr, adTag string) (string, error) {
	key, domain, err := parseEESecret(secret)
	if err != nil {
		return "", err
	}
	if !adTagRe.MatchString(adTag) {
		return "", errors.New("invalid ad_tag")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`[general]
use_middle_proxy = true
ad_tag = %q
log_level = "normal"

[general.modes]
classic = false
secure = false
tls = true

[server]
port = %s

[server.api]
enabled = false

[[server.listeners]]
ip = %q

[censorship]
tls_domain = %q
mask = false
tls_emulation = false

[access.users]
client = %q
`, adTag, port, host, domain, key), nil
}

func (m *InboundManager) SetTelemtBinary(path string) { m.telemtBinary = strings.TrimSpace(path) }

func (m *InboundManager) telemtPaths() []string {
	primary := m.telemtBinary
	if primary == "" {
		primary = "/usr/local/bin/telemt"
	}
	return []string{primary, filepath.Join(filepath.Dir(m.path), "bin", "telemt")}
}

// telemtExisting returns an installed telemt binary, or "".
func (m *InboundManager) telemtExisting() string {
	for _, p := range m.telemtPaths() {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// pickTelemtAsset chooses the Linux asset for this CPU from a GitHub release (musl preferred: static).
func pickTelemtAsset(assets []releaseAsset, goarch string) (string, bool) {
	var arch []string
	switch goarch {
	case "amd64":
		arch = []string{"x86_64", "amd64"}
	case "arm64":
		arch = []string{"aarch64", "arm64"}
	default:
		return "", false
	}
	best, bestScore := "", -1
	for _, a := range assets {
		n := strings.ToLower(a.Name)
		if !strings.Contains(n, "linux") || strings.HasSuffix(n, ".sha256") || strings.HasSuffix(n, ".sig") ||
			strings.HasSuffix(n, ".asc") || strings.HasSuffix(n, ".sbom") || strings.HasSuffix(n, ".txt") || strings.HasSuffix(n, ".json") {
			continue
		}
		hit := false
		for _, t := range arch {
			if strings.Contains(n, t) {
				hit = true
			}
		}
		if !hit {
			continue
		}
		score := 1
		if strings.Contains(n, "musl") {
			score += 2
		}
		if strings.HasSuffix(n, ".tar.gz") || strings.HasSuffix(n, ".tgz") || strings.HasSuffix(n, ".zip") {
			score++
		}
		if score > bestScore {
			best, bestScore = a.URL, score
		}
	}
	return best, best != ""
}

func httpGet(url string, limit int64) ([]byte, error) {
	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func extractBinary(name string, data []byte, want string) ([]byte, error) {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == want && !f.FileInfo().IsDir() {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 256<<20))
			}
		}
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == want {
				return io.ReadAll(io.LimitReader(tr, 256<<20))
			}
		}
	default:
		return data, nil // a bare binary
	}
	return nil, fmt.Errorf("%s not found in archive", want)
}

// EnsureTelemt installs telemt when it is missing. Call it before saving a proxy that has an ad tag.
func (m *InboundManager) EnsureTelemt() error {
	m.telemtMu.Lock()
	defer m.telemtMu.Unlock()
	if m.telemtExisting() != "" {
		return nil
	}
	url := strings.TrimSpace(os.Getenv("TELEMT_DOWNLOAD_URL"))
	if url == "" {
		body, err := httpGet("https://api.github.com/repos/telemt/telemt/releases/latest", 4<<20)
		if err != nil {
			return fmt.Errorf("telemt release lookup failed: %w", err)
		}
		var rel struct {
			Assets []releaseAsset `json:"assets"`
		}
		if err := json.Unmarshal(body, &rel); err != nil {
			return fmt.Errorf("telemt release lookup failed: %w", err)
		}
		var ok bool
		if url, ok = pickTelemtAsset(rel.Assets, runtime.GOARCH); !ok {
			return fmt.Errorf("no telemt build found for %s; set TELEMT_DOWNLOAD_URL", runtime.GOARCH)
		}
	}
	data, err := httpGet(url, 256<<20)
	if err != nil {
		return fmt.Errorf("telemt download failed: %w", err)
	}
	payload, err := extractBinary(url, data, "telemt")
	if err != nil || len(payload) == 0 {
		return fmt.Errorf("telemt archive is invalid: %v", err)
	}
	dirs := m.telemtPaths()
	for _, target := range []string{dirs[1], dirs[0]} {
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
		return nil
	}
	return errors.New("telemt could not be installed: no writable location")
}
