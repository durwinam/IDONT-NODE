package mtproto

import (
	"strings"
	"testing"
)

func goodTunnel() TunnelConfig {
	return TunnelConfig{
		RemoteAddr: "iran.example.ir:24001", Token: "0123456789abcdef0123456789abcdef",
		PubKey: "QmFzZTY0UHVibGljS2V5VGVzdDEyMzQ1Njc4OTBhYmNkZQ==", Service: "fwd-443", LocalAddr: "127.0.0.1:3128",
	}
}

func TestTunnelConfigValidate(t *testing.T) {
	if err := goodTunnel().validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := []func(*TunnelConfig){
		func(c *TunnelConfig) { c.RemoteAddr = "no-port" },
		func(c *TunnelConfig) { c.RemoteAddr = "host:99999" },
		func(c *TunnelConfig) { c.Token = "short" },
		func(c *TunnelConfig) { c.PubKey = "x" },
		func(c *TunnelConfig) { c.Service = "Bad Name" },
		func(c *TunnelConfig) { c.LocalAddr = "10.0.0.1:3128" },
		func(c *TunnelConfig) { c.Service = "a\"\n[evil]" },
	}
	for i, mutate := range bad {
		c := goodTunnel()
		mutate(&c)
		if err := c.validate(); err == nil {
			t.Fatalf("case %d: invalid config accepted", i)
		}
	}
}

func TestTunnelTOML(t *testing.T) {
	out := goodTunnel().toml()
	for _, want := range []string{`remote_addr = "iran.example.ir:24001"`, `type = "noise"`, `[client.services.fwd-443]`, `local_addr = "127.0.0.1:3128"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("toml missing %q", want)
		}
	}
}
