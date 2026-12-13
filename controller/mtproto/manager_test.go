package mtproto

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func validProxy() Proxy {
	return Proxy{ID: "mtp-test", Name: "test", Listen: "127.0.0.1:31281", Secret: "ee0123456789abcdef0123456789abcdef", Domain: "example.com", Enabled: false}
}

func TestValidFrontingDomain(t *testing.T) {
	valid := []string{"example.com", "cdn.example.co.uk", "edge-1.example.net"}
	for _, domain := range valid {
		if !validFrontingDomain(domain) {
			t.Errorf("valid domain rejected: %q", domain)
		}
	}
	invalid := []string{"", "localhost", "127.0.0.1", "example..com", "edge.-example.com", "-edge.example.com", "edge.example-.com", "bad_domain.example.com", "a" + strings.Repeat("b", 64) + ".com"}
	for _, domain := range invalid {
		if validFrontingDomain(domain) {
			t.Errorf("invalid domain accepted: %q", domain)
		}
	}
}

func TestValidateProxy(t *testing.T) {
	if err := validateProxy(validProxy()); err != nil {
		t.Fatalf("valid proxy rejected: %v", err)
	}
	bad := validProxy()
	bad.Listen = "not-a-listener"
	if err := validateProxy(bad); err == nil {
		t.Fatal("invalid listen address accepted")
	}
	bad = validProxy()
	bad.Secret = "short"
	if err := validateProxy(bad); err == nil {
		t.Fatal("short secret accepted")
	}
	bad = validProxy()
	bad.Domain = "example..com"
	if err := validateProxy(bad); err == nil {
		t.Fatal("invalid fronting domain accepted")
	}
}

func TestPersistenceAndDelete(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, filepath.Join(root, "missing-mtg"))
	created, err := m.Create(validProxy())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID != "mtp-test" || created.Running {
		t.Fatalf("unexpected created proxy: %+v", created)
	}
	state, err := os.Stat(filepath.Join(root, "mtproto", "proxies.json"))
	if err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	if state.Mode().Perm() != 0600 {
		t.Fatalf("state file permissions = %o, want 600", state.Mode().Perm())
	}
	loaded := NewManager(root, filepath.Join(root, "missing-mtg"))
	if err := loaded.LoadAndRestore(); err != nil {
		t.Fatalf("load: %v", err)
	}
	items := loaded.List()
	if len(items) != 1 || items[0].ID != "mtp-test" {
		t.Fatalf("unexpected restored items: %+v", items)
	}
	if err := loaded.Delete("mtp-test"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(loaded.List()) != 0 {
		t.Fatal("proxy remains after delete")
	}
}

func TestSecretGenerationAndProcessLifecycle(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "fake-mtg")
	script := "#!/bin/sh\nif [ \"$1\" = \"generate-secret\" ]; then echo ee0123456789abcdef0123456789abcdef; exit 0; fi\nexec sleep 60\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, binary)
	secret, err := m.GenerateSecret("example.com")
	if err != nil {
		t.Fatalf("generate secret: %v", err)
	}
	if secret != "ee0123456789abcdef0123456789abcdef" {
		t.Fatalf("unexpected secret: %s", secret)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	p := validProxy()
	p.Listen = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	p.PublicHost = "proxy.example.com"
	p.Enabled = true
	created, err := m.Create(p)
	if err != nil {
		t.Fatalf("create running proxy: %v", err)
	}
	if !created.Running || created.TGURL == "" {
		t.Fatalf("proxy did not start or link missing: %+v", created)
	}
	configPath := filepath.Join(root, "mtproto", p.ID+".toml")
	configInfo, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("secure runtime config missing: %v", err)
	}
	if configInfo.Mode().Perm() != 0600 {
		t.Fatalf("runtime config permissions = %o, want 600", configInfo.Mode().Perm())
	}
	configBytes, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(configBytes), "secret = \""+p.Secret+"\"") {
		t.Fatal("runtime config does not contain expected secret")
	}
	stopped, err := m.SetEnabled(p.ID, false)
	if err != nil {
		t.Fatalf("stop proxy: %v", err)
	}
	if stopped.Running || stopped.Enabled {
		t.Fatalf("proxy still running after stop: %+v", stopped)
	}
	m.Close()
}

func TestDiagnosticsUsesSavedProxyConfig(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "fake-mtg")
	script := "#!/bin/sh\nif [ \"$1\" = \"doctor\" ]; then echo 'All good'; exit 0; fi\nif [ \"$1\" = \"generate-secret\" ]; then echo ee0123456789abcdef0123456789abcdef; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, binary)
	if _, err := m.Create(validProxy()); err != nil {
		t.Fatal(err)
	}
	output, err := m.Test("mtp-test")
	if err != nil {
		t.Fatalf("doctor test failed: %v", err)
	}
	if !strings.Contains(output, "All good") {
		t.Fatalf("unexpected doctor output: %q", output)
	}
}

func TestUpdatePreservesIdentityAndPersistsChanges(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, filepath.Join(root, "missing-mtg"))
	created, err := m.Create(validProxy())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	next := validProxy()
	next.Name = "renamed proxy"
	next.PublicHost = "proxy.example.net"
	next.Secret = "eeabcdef0123456789abcdef0123456789"
	updated, err := m.Update(created.ID, next)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.ID != created.ID || updated.Name != next.Name || updated.PublicHost != next.PublicHost || updated.Secret != next.Secret {
		t.Fatalf("unexpected updated proxy: %+v", updated)
	}
	loaded := NewManager(root, filepath.Join(root, "missing-mtg"))
	if err := loaded.LoadAndRestore(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	items := loaded.List()
	if len(items) != 1 || items[0].Name != next.Name || items[0].PublicHost != next.PublicHost {
		t.Fatalf("updated proxy was not persisted: %+v", items)
	}
}

func TestUpdateRejectsInvalidConfigWithoutLosingOldProxy(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, filepath.Join(root, "missing-mtg"))
	if _, err := m.Create(validProxy()); err != nil {
		t.Fatal(err)
	}
	next := validProxy()
	next.Name = "should not persist"
	next.Domain = "bad..domain"
	if _, err := m.Update("mtp-test", next); err == nil {
		t.Fatal("invalid update unexpectedly succeeded")
	}
	items := m.List()
	if len(items) != 1 || items[0].Name != "test" {
		t.Fatalf("old proxy was not preserved: %+v", items)
	}
}

func TestCreateRejectsDuplicateAndWildcardListenAddresses(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, filepath.Join(root, "missing-mtg"))
	first := validProxy()
	first.Listen = "127.0.0.1:31281"
	if _, err := m.Create(first); err != nil {
		t.Fatalf("create first: %v", err)
	}

	duplicate := validProxy()
	duplicate.ID = "mtp-duplicate"
	duplicate.Listen = "127.0.0.1:31281"
	if _, err := m.Create(duplicate); err == nil {
		t.Fatal("duplicate listen address accepted")
	}

	wildcard := validProxy()
	wildcard.ID = "mtp-wildcard"
	wildcard.Listen = "0.0.0.0:31281"
	if _, err := m.Create(wildcard); err == nil {
		t.Fatal("wildcard collision accepted")
	}

	differentPort := validProxy()
	differentPort.ID = "mtp-other-port"
	differentPort.Listen = "127.0.0.1:31282"
	if _, err := m.Create(differentPort); err != nil {
		t.Fatalf("different port rejected: %v", err)
	}
}

func TestUpdateRejectsListenCollisionWithoutChangingExistingProxy(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, filepath.Join(root, "missing-mtg"))
	first := validProxy()
	if _, err := m.Create(first); err != nil {
		t.Fatal(err)
	}
	second := validProxy()
	second.ID = "mtp-second"
	second.Listen = "127.0.0.1:31282"
	if _, err := m.Create(second); err != nil {
		t.Fatal(err)
	}

	second.Listen = first.Listen
	if _, err := m.Update(second.ID, second); err == nil {
		t.Fatal("update accepted a conflicting listener")
	}
	listed := m.List()
	if len(listed) != 2 {
		t.Fatalf("expected both proxies to remain, got %d", len(listed))
	}
	for _, item := range listed {
		if item.ID == "mtp-second" && item.Listen != "127.0.0.1:31282" {
			t.Fatalf("failed update mutated proxy: %+v", item)
		}
	}
}

func TestEnabledProxyRestartsAfterImmediateProcessExit(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "flaky-mtg")
	marker := filepath.Join(root, "runs.log")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"generate-secret\" ]; then echo ee0123456789abcdef0123456789abcdef; exit 0; fi\n" +
		"echo run >> \"" + marker + "\"\n" +
		"sleep 0.05\nexit 1\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, binary)
	defer m.Close()
	p := validProxy()
	p.Enabled = true
	if _, err := m.Create(p); err != nil {
		t.Fatalf("create enabled proxy: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(marker)
		if strings.Count(string(data), "run") >= 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	data, _ := os.ReadFile(marker)
	t.Fatalf("proxy process was not restarted after an immediate exit; run count=%d", strings.Count(string(data), "run"))
}

func TestValidateProxyRejectsMalformedSecret(t *testing.T) {
	for _, secret := range []string{"not-a-secret", "ee-not-hex-0123456789abcdef0123456789abcdef", "0123456789abcdef"} {
		p := validProxy()
		p.Secret = secret
		if err := validateProxy(p); err == nil {
			t.Errorf("malformed secret %q was accepted", secret)
		}
	}
	for _, secret := range []string{
		"0123456789abcdef0123456789abcdef",
		"ee0123456789abcdef0123456789abcdef",
		"dd0123456789abcdef0123456789abcdef",
	} {
		p := validProxy()
		p.Secret = secret
		if err := validateProxy(p); err != nil {
			t.Errorf("valid secret %q rejected: %v", secret, err)
		}
	}
}

func TestCreateNormalizesProxyFieldsAndKeepsConfigPrivate(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root, filepath.Join(root, "missing-mtg"))
	p := validProxy()
	p.Name = "  edge proxy  "
	p.Domain = " example.com. "
	p.Secret = " ee0123456789abcdef0123456789abcdef "
	created, err := m.Create(p)
	if err != nil {
		t.Fatalf("create normalized proxy: %v", err)
	}
	if created.Name != "edge proxy" || created.Domain != "example.com" {
		t.Fatalf("proxy fields were not normalized: %+v", created)
	}
	configPath, err := m.writeConfig(p)
	if err != nil {
		t.Fatalf("write config: %v", err)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("config permissions = %o, want 600", got)
	}
}

func TestValidateProxyAcceptsLongFakeTLSSecret(t *testing.T) {
	p := validProxy()
	p.Domain = "www.cloudflare.com"
	p.Secret = "ee0123456789abcdef0123456789abcdef7777772e636c6f7564666c6172652e636f6d"
	if err := validateProxy(p); err != nil {
		t.Fatalf("long FakeTLS secret rejected: %v", err)
	}
}
