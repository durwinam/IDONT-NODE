package mtproto

import (
	"encoding/hex"
	"strings"
	"testing"
)

func eeSecret(domain string) string {
	key := make([]byte, 16)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return "ee" + hex.EncodeToString(key) + hex.EncodeToString([]byte(domain))
}

func TestParseEESecret(t *testing.T) {
	key, domain, err := parseEESecret(eeSecret("example.com"))
	if err != nil || key != "0102030405060708090a0b0c0d0e0f10" || domain != "example.com" {
		t.Fatalf("got %q %q %v", key, domain, err)
	}
	for _, bad := range []string{"", "zz", "dd0102", "ee01"} {
		if _, _, err := parseEESecret(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestTelemtConfig(t *testing.T) {
	out, err := telemtConfig(eeSecret("example.com"), "127.0.0.1:41000", "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ad_tag = "0123456789abcdef0123456789abcdef"`, `use_middle_proxy = true`, `port = 41000`, `ip = "127.0.0.1"`, `tls_domain = "example.com"`, `enabled = false`} {
		if !strings.Contains(out, want) {
			t.Fatalf("config missing %q", want)
		}
	}
	if _, err := telemtConfig(eeSecret("example.com"), "127.0.0.1:41000", "short"); err == nil {
		t.Fatal("invalid tag accepted")
	}
}

func TestPickTelemtAsset(t *testing.T) {
	assets := []releaseAsset{
		{Name: "telemt-x86_64-linux-gnu.tar.gz", URL: "gnu"}, {Name: "telemt-x86_64-linux-musl.tar.gz", URL: "musl"},
		{Name: "telemt-aarch64-linux-musl.tar.gz", URL: "arm"}, {Name: "telemt-x86_64-linux-musl.tar.gz.sha256", URL: "sum"},
		{Name: "telemt-x86_64-darwin.tar.gz", URL: "mac"},
	}
	if u, ok := pickTelemtAsset(assets, "amd64"); !ok || u != "musl" {
		t.Fatalf("amd64 -> %q %v", u, ok)
	}
	if u, ok := pickTelemtAsset(assets, "arm64"); !ok || u != "arm" {
		t.Fatalf("arm64 -> %q %v", u, ok)
	}
	if _, ok := pickTelemtAsset(assets, "riscv64"); ok {
		t.Fatal("unsupported arch accepted")
	}
}
