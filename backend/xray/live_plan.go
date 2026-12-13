package xray

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type liveStepKind int

const (
	liveRemoveOutbound liveStepKind = iota
	liveAddOutbound
	liveReplaceRouting
	liveRemoveInbound
	liveAddInbound
)

// liveStep is one xray API call of a live config update.
type liveStep struct {
	kind liveStepKind
	tag  string
}

func (s liveStep) String() string {
	switch s.kind {
	case liveAddOutbound:
		return fmt.Sprintf("add outbound %q", s.tag)
	case liveRemoveOutbound:
		return fmt.Sprintf("remove outbound %q", s.tag)
	case liveAddInbound:
		return fmt.Sprintf("add inbound %q", s.tag)
	case liveRemoveInbound:
		return fmt.Sprintf("remove inbound %q", s.tag)
	default:
		return "replace routing"
	}
}

// xray's RemoveOutbound only drops the handler from its tag table and never
// closes it. These protocols keep nothing running in the handler itself, so an
// outbound of theirs can be removed or replaced live. Any other protocol
// (wireguard, masque, or one added to xray later) needs a restart.
var outboundProtocolsSafeToRemove = map[string]struct{}{
	"freedom":     {},
	"direct":      {},
	"blackhole":   {},
	"block":       {},
	"loopback":    {},
	"dns":         {},
	"http":        {},
	"socks":       {},
	"shadowsocks": {},
	"vless":       {},
	"vmess":       {},
	"trojan":      {},
	"hysteria":    {},
}

type liveOutbound struct {
	tag  string
	raw  []byte
	safe bool
}

type liveInbound struct {
	tag string
	raw []byte
}

func parseLiveInbounds(cfg *Config) ([]liveInbound, error) {
	if cfg == nil {
		return nil, errors.New("nil config")
	}
	out := make([]liveInbound, 0, len(cfg.InboundConfigs))
	seen := make(map[string]struct{}, len(cfg.InboundConfigs))
	for _, inbound := range cfg.InboundConfigs {
		if inbound == nil {
			return nil, errors.New("an inbound is nil")
		}
		if inboundExcluded(inbound) {
			continue
		}
		if strings.TrimSpace(inbound.Tag) == "" {
			return nil, errors.New("an inbound has no tag")
		}
		if _, ok := seen[inbound.Tag]; ok {
			return nil, fmt.Errorf("inbound tag %q is used twice", inbound.Tag)
		}
		seen[inbound.Tag] = struct{}{}
		snapshot := snapshotInboundForSerialization(inbound)
		// User accounts are synchronized through AlterInbound separately. They
		// must not turn a listener add/remove plan into a full Core restart.
		delete(snapshot.Settings, "clients")
		delete(snapshot.Settings, "peers")
		data, err := json.Marshal(snapshot)
		if err != nil {
			return nil, err
		}
		out = append(out, liveInbound{tag: inbound.Tag, raw: data})
	}
	return out, nil
}

// planLiveUpdate returns the API calls that turn the running config cur into
// next, or the reason next needs a restart instead.
func planLiveUpdate(cur, next *Config) ([]liveStep, string) {
	same, err := sameOutsideLiveParts(cur, next)
	if err != nil {
		return nil, err.Error()
	}
	if !same {
		return nil, "the config changed outside routing rules, balancers and outbounds"
	}

	curOut, err := parseLiveOutbounds(cur.OutboundConfigs)
	if err != nil {
		return nil, "running config: " + err.Error()
	}
	nextOut, err := parseLiveOutbounds(next.OutboundConfigs)
	if err != nil {
		return nil, "new config: " + err.Error()
	}
	if len(curOut) == 0 || len(nextOut) == 0 {
		return nil, "a config without outbounds"
	}

	curByTag := make(map[string]liveOutbound, len(curOut))
	for _, o := range curOut {
		curByTag[o.tag] = o
	}
	nextByTag := make(map[string]liveOutbound, len(nextOut))
	for _, o := range nextOut {
		nextByTag[o.tag] = o
	}

	var steps []liveStep
	curIn, err := parseLiveInbounds(cur)
	if err != nil {
		return nil, "running config: " + err.Error()
	}
	nextIn, err := parseLiveInbounds(next)
	if err != nil {
		return nil, "new config: " + err.Error()
	}
	curInboundTags := make(map[string]struct{}, len(curIn))
	nextInboundTags := make(map[string]struct{}, len(nextIn))
	for _, in := range curIn {
		curInboundTags[in.tag] = struct{}{}
	}
	for _, in := range nextIn {
		nextInboundTags[in.tag] = struct{}{}
	}
	// Add listeners before updating the rest of the runtime. Only additions and
	// removals are live-safe; edits to an existing inbound keep the restart path.
	for _, in := range nextIn {
		if _, ok := curInboundTags[in.tag]; !ok {
			steps = append(steps, liveStep{kind: liveAddInbound, tag: in.tag})
		}
	}
	for _, in := range curIn {
		if _, ok := nextInboundTags[in.tag]; !ok {
			steps = append(steps, liveStep{kind: liveRemoveInbound, tag: in.tag})
		}
	}
	add := func(tag string) { steps = append(steps, liveStep{kind: liveAddOutbound, tag: tag}) }
	remove := func(tag string) { steps = append(steps, liveStep{kind: liveRemoveOutbound, tag: tag}) }
	notRemovable := func(tag string) string {
		if !curByTag[tag].safe {
			return fmt.Sprintf("outbound %q would keep running in xray after removal", tag)
		}
		return ""
	}
	handled := make(map[string]bool)

	// xray uses the first outbound as the default. Removing the default leaves
	// none until the next add, which becomes the new default.
	oldDefault, newDefault := curOut[0].tag, nextOut[0].tag
	if oldDefault != newDefault {
		reset := []string{oldDefault}
		if _, existed := curByTag[newDefault]; existed {
			reset = append(reset, newDefault)
		}
		for _, tag := range reset {
			if reason := notRemovable(tag); reason != "" {
				return nil, reason
			}
		}
		for _, tag := range reset {
			remove(tag)
		}
		add(newDefault)
		if _, kept := nextByTag[oldDefault]; kept {
			add(oldDefault)
		}
		handled[oldDefault] = true
		handled[newDefault] = true
	}

	// New outbounds go in before any rule can point at them.
	for _, o := range nextOut {
		if _, existed := curByTag[o.tag]; !existed && !handled[o.tag] {
			add(o.tag)
		}
	}
	// xray has no outbound edit: an edit is a remove and an add of the same tag.
	for _, o := range nextOut {
		old, existed := curByTag[o.tag]
		if !existed || handled[o.tag] || bytes.Equal(old.raw, o.raw) {
			continue
		}
		if reason := notRemovable(o.tag); reason != "" {
			return nil, reason
		}
		remove(o.tag)
		add(o.tag)
	}

	routingChanged, err := liveRoutingChanged(cur, next)
	if err != nil {
		return nil, err.Error()
	}
	if routingChanged {
		steps = append(steps, liveStep{kind: liveReplaceRouting})
	}

	// Deleted outbounds go only after no rule points at them.
	for _, o := range curOut {
		if _, kept := nextByTag[o.tag]; kept || handled[o.tag] {
			continue
		}
		if reason := notRemovable(o.tag); reason != "" {
			return nil, reason
		}
		remove(o.tag)
	}

	return steps, ""
}

// sameOutsideLiveParts reports whether cur and next differ only in routing
// rules, balancers, outbounds, and whole-inbound additions/removals. Existing
// inbound listener settings remain restart-only; user accounts sync separately.
func sameOutsideLiveParts(cur, next *Config) (bool, error) {
	a, err := withoutLiveParts(cur)
	if err != nil {
		return false, err
	}
	b, err := withoutLiveParts(next)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(a, b) {
		return false, nil
	}
	curIn, err := parseLiveInbounds(cur)
	if err != nil {
		return false, err
	}
	nextIn, err := parseLiveInbounds(next)
	if err != nil {
		return false, err
	}
	curByTag := make(map[string][]byte, len(curIn))
	for _, in := range curIn {
		curByTag[in.tag] = in.raw
	}
	nextByTag := make(map[string][]byte, len(nextIn))
	for _, in := range nextIn {
		nextByTag[in.tag] = in.raw
	}
	for tag, raw := range curByTag {
		if nextRaw, ok := nextByTag[tag]; ok && !bytes.Equal(raw, nextRaw) {
			return false, nil
		}
	}
	// Excluded inbounds are managed outside this lifecycle and must remain
	// byte-for-byte and state-for-state unchanged.
	excluded := func(c *Config) map[string][]byte {
		out := map[string][]byte{}
		for _, in := range c.InboundConfigs {
			if in != nil && inboundExcluded(in) {
				b, e := json.Marshal(snapshotInboundForSerialization(in))
				if e == nil {
					out[in.Tag] = b
				}
			}
		}
		return out
	}
	ca, cb := excluded(cur), excluded(next)
	if len(ca) != len(cb) {
		return false, nil
	}
	for tag, raw := range ca {
		if other, ok := cb[tag]; !ok || !bytes.Equal(raw, other) {
			return false, nil
		}
	}
	return true, nil
}

// withoutLiveParts serializes c without the parts a live update replaces.
// Users are left out as well: Inbound.clients is not serialized.
func withoutLiveParts(c *Config) ([]byte, error) {
	stripped := *c
	stripped.OutboundConfigs = nil
	stripped.InboundConfigs = nil
	if c.RouterConfig != nil {
		router := *c.RouterConfig
		router.RuleList = nil
		router.Balancers = nil
		stripped.RouterConfig = &router
	}
	return json.Marshal(&stripped)
}

func inboundExcluded(i *Inbound) bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.exclude
}

func liveRoutingChanged(cur, next *Config) (bool, error) {
	a, err := json.Marshal(liveRouting(cur))
	if err != nil {
		return false, err
	}
	b, err := json.Marshal(liveRouting(next))
	if err != nil {
		return false, err
	}
	return !bytes.Equal(a, b), nil
}

func liveRouting(c *Config) any {
	if c.RouterConfig == nil {
		return nil
	}
	return []any{c.RouterConfig.RuleList, c.RouterConfig.Balancers}
}

func parseLiveOutbounds(raw any) ([]liveOutbound, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("outbounds is not a list")
	}

	out := make([]liveOutbound, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("an outbound is not an object")
		}
		tag, _ := obj["tag"].(string)
		if tag == "" {
			return nil, errors.New("an outbound has no tag")
		}
		if _, dup := seen[tag]; dup {
			return nil, fmt.Errorf("outbound tag %q is used twice", tag)
		}
		seen[tag] = struct{}{}

		data, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		protocol, _ := obj["protocol"].(string)
		out = append(out, liveOutbound{tag: tag, raw: data, safe: outboundSafeToRemove(strings.ToLower(protocol), obj["settings"])})
	}
	return out, nil
}

func outboundSafeToRemove(protocol string, settings any) bool {
	if _, ok := outboundProtocolsSafeToRemove[protocol]; !ok {
		return false
	}
	// A VLESS outbound with reverse keeps its reverse connection up, and one
	// with testpre keeps opening connections ahead of use. Both stop only on
	// the Close that RemoveOutbound never calls.
	return protocol != "vless" || !hasSetValue(settings, "reverse", "testpre")
}

// hasSetValue reports whether any of keys appears anywhere in v with a value
// other than null, false, 0 or "".
func hasSetValue(v any, keys ...string) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if slices.Contains(keys, k) && !isUnsetJSONValue(val) {
				return true
			}
			if hasSetValue(val, keys...) {
				return true
			}
		}
	case []any:
		for _, val := range t {
			if hasSetValue(val, keys...) {
				return true
			}
		}
	}
	return false
}

func isUnsetJSONValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case bool:
		return !t
	case float64:
		return t == 0
	case string:
		return t == ""
	}
	return false
}
