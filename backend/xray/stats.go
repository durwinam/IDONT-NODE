package xray

import (
	"context"
	"errors"
	"sort"

	"github.com/pasarguard/node/common"
)

func (x *Xray) GetSysStats(ctx context.Context) (*common.BackendStatsResponse, error) {
	return x.handler.GetSysStats(ctx)
}

func (x *Xray) scopedInboundTags() []string {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.config == nil {
		return nil
	}
	tags := make([]string, 0, len(x.config.InboundConfigs))
	seen := make(map[string]struct{})
	for _, inbound := range x.config.InboundConfigs {
		if inbound.exclude || !inbound.canHoldUsers() {
			continue
		}
		if _, ok := seen[inbound.Tag]; ok {
			continue
		}
		seen[inbound.Tag] = struct{}{}
		tags = append(tags, inbound.Tag)
	}
	sort.Strings(tags)
	return tags
}

func (x *Xray) GetUserOnlineStats(ctx context.Context, email string) (*common.OnlineStatResponse, error) {
	if email == "" {
		return nil, errors.New("email required")
	}
	var total int64
	found := false
	var lastErr error
	for _, tag := range x.scopedInboundTags() {
		result, err := x.handler.GetUserOnlineStats(ctx, InboundScopedEmail(email, tag))
		if err != nil {
			lastErr = err
			continue
		}
		found = true
		total += result.GetValue()
	}
	if !found && lastErr != nil {
		return nil, lastErr
	}
	return &common.OnlineStatResponse{Name: email, Value: total}, nil
}

func (x *Xray) GetUserOnlineIpListStats(ctx context.Context, email string) (*common.StatsOnlineIpListResponse, error) {
	if email == "" {
		return nil, errors.New("email required")
	}
	ips := make(map[string]int64)
	found := false
	var lastErr error
	for _, tag := range x.scopedInboundTags() {
		result, err := x.handler.GetUserOnlineIpListStats(ctx, InboundScopedEmail(email, tag))
		if err != nil {
			lastErr = err
			continue
		}
		found = true
		for ip, count := range result.GetIps() {
			ips[ip] += count
		}
	}
	if !found && lastErr != nil {
		return nil, lastErr
	}
	return &common.StatsOnlineIpListResponse{Name: email, Ips: ips}, nil
}

func (x *Xray) GetUserStats(ctx context.Context, email string, reset bool) (*common.StatResponse, error) {
	if email == "" {
		return nil, errors.New("email required")
	}
	totals := make(map[string]int64)
	var lastErr error
	found := false
	for _, tag := range x.scopedInboundTags() {
		result, err := x.handler.GetUserStats(ctx, InboundScopedEmail(email, tag), reset)
		if err != nil {
			lastErr = err
			continue
		}
		found = true
		for _, stat := range result.GetStats() {
			totals[stat.GetType()] += stat.GetValue()
		}
	}
	if !found && lastErr != nil {
		return nil, lastErr
	}
	response := &common.StatResponse{}
	for _, kind := range []string{"uplink", "downlink"} {
		if value, ok := totals[kind]; ok {
			response.Stats = append(response.Stats, &common.Stat{Name: email, Type: kind, Value: value})
		}
	}
	return response, nil
}

func (x *Xray) GetStats(ctx context.Context, request *common.StatRequest) (*common.StatResponse, error) {
	switch request.GetType() {

	case common.StatType_Outbounds:
		return x.handler.GetOutboundsStats(ctx, request.GetReset_())
	case common.StatType_Outbound:
		return x.handler.GetOutboundStats(ctx, request.GetName(), request.GetReset_())

	case common.StatType_Inbounds:
		return x.handler.GetInboundsStats(ctx, request.GetReset_())
	case common.StatType_Inbound:
		return x.handler.GetInboundStats(ctx, request.GetName(), request.GetReset_())

	case common.StatType_UsersStat:
		return x.handler.GetUsersStats(ctx, request.GetReset_())
	case common.StatType_UserStat:
		return x.GetUserStats(ctx, request.GetName(), request.GetReset_())

	default:
		return nil, errors.New("not implemented stat type")
	}
}
