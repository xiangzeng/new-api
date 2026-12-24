package service

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	clientRoutingMinuteBuckets = 60
	clientRoutingMaxSamples    = 300

	ClientRoutingWindow15m   = "15m"
	ClientRoutingWindow1h    = "1h"
	ClientRoutingWindowToday = "today"
)

// ClientRoutingStatsInput 单次请求选路完成后的统计输入（绝不含请求正文、Prompt 或 API Key）。
type ClientRoutingStatsInput struct {
	Timestamp         time.Time
	RequestID         string
	Group             string
	Model             string
	RequestPath       string
	MaskedUA          string
	ClientProfile     string
	MatchedRule       string
	Mode              string
	SkippedChannels   []int
	WouldSkipChannels []int
	FinalChannelID    int
	Detour            bool
	DetourReason      string
	MatchedRiskTags   []string
	FallbackBypass    bool
}

// ClientRoutingSample 脱敏后的抽样明细记录（内存环形缓冲区）。
type ClientRoutingSample struct {
	Timestamp         int64    `json:"timestamp"`
	RequestID         string   `json:"request_id,omitempty"`
	Group             string   `json:"group"`
	Model             string   `json:"model,omitempty"`
	RequestPath       string   `json:"request_path"`
	MaskedUA          string   `json:"masked_ua"`
	ClientProfile     string   `json:"client_profile"`
	MatchedRule       string   `json:"matched_rule"`
	Mode              string   `json:"mode"`
	SkippedChannels   []int    `json:"skipped_channels,omitempty"`
	WouldSkipChannels []int    `json:"would_skip_channels,omitempty"`
	FinalChannelID    int      `json:"final_channel_id"`
	Detour            bool     `json:"detour"`
	MatchedRiskTags   []string `json:"matched_risk_tags,omitempty"`
	DetourReason      string   `json:"detour_reason,omitempty"`
	FallbackBypass    bool     `json:"fallback_bypass,omitempty"`
}

type channelProfileCounter struct {
	Allowed        int64
	Detoured       int64
	ShadowDetoured int64
}

type clientRoutingBucket struct {
	minuteTs int64 // unix / 60
	// group -> channelID -> profile -> counter
	byChannel map[string]map[int]map[string]*channelProfileCounter
	// group -> profile -> finalChannelID -> count
	flows map[string]map[string]map[int]int64
	// group -> profile -> detour/shadowDetour/total
	profileTotals map[string]map[string]*clientProfileTotalCounter
}

type clientProfileTotalCounter struct {
	Total          int64
	Detoured       int64
	ShadowDetoured int64
}

func newClientRoutingBucket(minuteTs int64) *clientRoutingBucket {
	return &clientRoutingBucket{
		minuteTs:      minuteTs,
		byChannel:     make(map[string]map[int]map[string]*channelProfileCounter),
		flows:         make(map[string]map[string]map[int]int64),
		profileTotals: make(map[string]map[string]*clientProfileTotalCounter),
	}
}

func (b *clientRoutingBucket) add(group string, profile string, finalChannelID int, skipped []int, wouldSkip []int) {
	if finalChannelID > 0 {
		chMap := ensureGroupChannelMap(b.byChannel, group, finalChannelID)
		c := ensureChannelProfileCounter(chMap, profile)
		c.Allowed++

		if b.flows[group] == nil {
			b.flows[group] = make(map[string]map[int]int64)
		}
		if b.flows[group][profile] == nil {
			b.flows[group][profile] = make(map[int]int64)
		}
		b.flows[group][profile][finalChannelID]++
	}

	for _, chID := range skipped {
		if chID <= 0 {
			continue
		}
		chMap := ensureGroupChannelMap(b.byChannel, group, chID)
		c := ensureChannelProfileCounter(chMap, profile)
		c.Detoured++
	}
	for _, chID := range wouldSkip {
		if chID <= 0 {
			continue
		}
		chMap := ensureGroupChannelMap(b.byChannel, group, chID)
		c := ensureChannelProfileCounter(chMap, profile)
		c.ShadowDetoured++
	}

	if b.profileTotals[group] == nil {
		b.profileTotals[group] = make(map[string]*clientProfileTotalCounter)
	}
	pt := b.profileTotals[group][profile]
	if pt == nil {
		pt = &clientProfileTotalCounter{}
		b.profileTotals[group][profile] = pt
	}
	pt.Total++
	if len(skipped) > 0 {
		pt.Detoured++
	} else if len(wouldSkip) > 0 {
		pt.ShadowDetoured++
	}
}

func ensureGroupChannelMap(root map[string]map[int]map[string]*channelProfileCounter, group string, channelID int) map[string]*channelProfileCounter {
	if root[group] == nil {
		root[group] = make(map[int]map[string]*channelProfileCounter)
	}
	if root[group][channelID] == nil {
		root[group][channelID] = make(map[string]*channelProfileCounter)
	}
	return root[group][channelID]
}

func ensureChannelProfileCounter(m map[string]*channelProfileCounter, profile string) *channelProfileCounter {
	c := m[profile]
	if c == nil {
		c = &channelProfileCounter{}
		m[profile] = c
	}
	return c
}

type clientRoutingStatsStore struct {
	mu           sync.RWMutex
	buckets      [clientRoutingMinuteBuckets]*clientRoutingBucket
	todayDateKey string
	todayBucket  *clientRoutingBucket
	samples      [clientRoutingMaxSamples]ClientRoutingSample
	sampleHead   int
	sampleCount  int
}

var globalClientRoutingStats = &clientRoutingStatsStore{
	todayBucket: newClientRoutingBucket(0),
}

// NormalizeClientRoutingWindow 归一化查询窗口，默认 1h。
func NormalizeClientRoutingWindow(window string) string {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case ClientRoutingWindow15m:
		return ClientRoutingWindow15m
	case ClientRoutingWindowToday:
		return ClientRoutingWindowToday
	default:
		return ClientRoutingWindow1h
	}
}

// RecordClientRoutingStats 记录一次选路决策的画像统计与脱敏抽样（纯内存，零 DB 开销）。
func RecordClientRoutingStats(in ClientRoutingStatsInput) {
	if in.Group == "" || in.ClientProfile == "" {
		return
	}
	now := in.Timestamp
	if now.IsZero() {
		now = time.Now()
	}
	minuteTs := now.Unix() / 60
	slot := int(((minuteTs % clientRoutingMinuteBuckets) + clientRoutingMinuteBuckets) % clientRoutingMinuteBuckets)
	dateKey := now.Format("2006-01-02")

	s := globalClientRoutingStats
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.buckets[slot]
	if bucket == nil || bucket.minuteTs != minuteTs {
		bucket = newClientRoutingBucket(minuteTs)
		s.buckets[slot] = bucket
	}
	bucket.add(in.Group, in.ClientProfile, in.FinalChannelID, in.SkippedChannels, in.WouldSkipChannels)

	if s.todayDateKey != dateKey || s.todayBucket == nil {
		s.todayDateKey = dateKey
		s.todayBucket = newClientRoutingBucket(0)
	}
	s.todayBucket.add(in.Group, in.ClientProfile, in.FinalChannelID, in.SkippedChannels, in.WouldSkipChannels)

	sample := ClientRoutingSample{
		Timestamp:         now.Unix(),
		RequestID:         in.RequestID,
		Group:             in.Group,
		Model:             in.Model,
		RequestPath:       in.RequestPath,
		MaskedUA:          MaskUserAgent(in.MaskedUA),
		ClientProfile:     in.ClientProfile,
		MatchedRule:       in.MatchedRule,
		Mode:              in.Mode,
		SkippedChannels:   slices.Clone(in.SkippedChannels),
		WouldSkipChannels: slices.Clone(in.WouldSkipChannels),
		FinalChannelID:    in.FinalChannelID,
		Detour:            in.Detour,
		DetourReason:      in.DetourReason,
		MatchedRiskTags:   slices.Clone(in.MatchedRiskTags),
		FallbackBypass:    in.FallbackBypass,
	}
	s.samples[s.sampleHead] = sample
	s.sampleHead = (s.sampleHead + 1) % clientRoutingMaxSamples
	if s.sampleCount < clientRoutingMaxSamples {
		s.sampleCount++
	}
}

// ChannelClientProfileSummary 单个渠道在指定窗口下的精简画像构成（供 overview 卡片迷你堆叠条）。
type ChannelClientProfileSummary struct {
	Total          int64            `json:"total"`
	Detoured       int64            `json:"detoured"`
	ShadowDetoured int64            `json:"shadow_detoured"`
	Counts         map[string]int64 `json:"counts"`
}

// GetChannelClientProfileSummary1h 获取某分组下某渠道近 1h 的画像分布快照。
func GetChannelClientProfileSummary1h(group string, channelID int) *ChannelClientProfileSummary {
	return getChannelClientProfileSummaryAt(group, channelID, time.Now(), ClientRoutingWindow1h)
}

func getChannelClientProfileSummaryAt(group string, channelID int, now time.Time, window string) *ChannelClientProfileSummary {
	s := globalClientRoutingStats
	s.mu.RLock()
	defer s.mu.RUnlock()

	buckets := s.selectBucketsLocked(now, window)
	var total, detoured, shadowDetoured int64
	counts := make(map[string]int64)
	for _, b := range buckets {
		chMap := b.byChannel[group][channelID]
		for profile, c := range chMap {
			if c.Allowed > 0 {
				counts[profile] += c.Allowed
				total += c.Allowed
			}
			detoured += c.Detoured
			shadowDetoured += c.ShadowDetoured
		}
	}
	if total == 0 && detoured == 0 && shadowDetoured == 0 {
		return nil
	}
	return &ChannelClientProfileSummary{
		Total:          total,
		Detoured:       detoured,
		ShadowDetoured: shadowDetoured,
		Counts:         counts,
	}
}

func (s *clientRoutingStatsStore) selectBucketsLocked(now time.Time, window string) []*clientRoutingBucket {
	window = NormalizeClientRoutingWindow(window)
	if window == ClientRoutingWindowToday {
		dateKey := now.Format("2006-01-02")
		if s.todayDateKey == dateKey && s.todayBucket != nil {
			return []*clientRoutingBucket{s.todayBucket}
		}
		return nil
	}
	nowMin := now.Unix() / 60
	span := int64(60)
	if window == ClientRoutingWindow15m {
		span = 15
	}
	cutoff := nowMin - span
	out := make([]*clientRoutingBucket, 0, span)
	for _, b := range s.buckets {
		if b != nil && b.minuteTs > cutoff && b.minuteTs <= nowMin {
			out = append(out, b)
		}
	}
	return out
}

// ClientRoutingStatsQuery 统计接口查询参数。
type ClientRoutingStatsQuery struct {
	Window      string
	Group       string
	ChannelID   int
	Profile     string
	OnlyDetour  bool
	SampleLimit int
}

// ClientRoutingFlowDest 画像流向的单个最终目标渠道。
type ClientRoutingFlowDest struct {
	ChannelID int   `json:"channel_id"`
	Count     int64 `json:"count"`
}

// ClientRoutingProfileFlowRow 单个画像在分组内的汇总与落点分布。
type ClientRoutingProfileFlowRow struct {
	Profile        string                  `json:"profile"`
	Total          int64                   `json:"total"`
	Detoured       int64                   `json:"detoured"`
	ShadowDetoured int64                   `json:"shadow_detoured"`
	Destinations   []ClientRoutingFlowDest `json:"destinations"`
}

// ClientRoutingGroupStats 分组维度的分流汇总。
type ClientRoutingGroupStats struct {
	Group               string                               `json:"group"`
	TotalRequests       int64                                `json:"total_requests"`
	TotalDetoured       int64                                `json:"total_detoured"`
	TotalShadowDetoured int64                                `json:"total_shadow_detoured"`
	Channels            map[int]*ChannelClientProfileSummary `json:"channels"`
	Flows               []ClientRoutingProfileFlowRow        `json:"flows"`
}

// ClientRoutingStatsResponse GET /api/cascade/client_routing_stats 返回体。
type ClientRoutingStatsResponse struct {
	Window     string                              `json:"window"`
	NodeScope  string                              `json:"node_scope"`
	GlobalMode string                              `json:"global_mode"`
	Groups     map[string]*ClientRoutingGroupStats `json:"groups"`
	Samples    []ClientRoutingSample               `json:"samples"`
}

// GetClientRoutingStats 聚合指定窗口下的分流统计与脱敏抽样明细。
func GetClientRoutingStats(query ClientRoutingStatsQuery) ClientRoutingStatsResponse {
	return getClientRoutingStatsAt(query, time.Now())
}

func getClientRoutingStatsAt(query ClientRoutingStatsQuery, now time.Time) ClientRoutingStatsResponse {
	window := NormalizeClientRoutingWindow(query.Window)
	filterGroup := strings.TrimSpace(query.Group)
	filterProfile := strings.ToLower(strings.TrimSpace(query.Profile))
	limit := query.SampleLimit
	if limit <= 0 {
		limit = 50
	}
	if limit > clientRoutingMaxSamples {
		limit = clientRoutingMaxSamples
	}

	s := globalClientRoutingStats
	s.mu.RLock()
	defer s.mu.RUnlock()

	buckets := s.selectBucketsLocked(now, window)

	type flowAgg map[string]map[int]int64
	flowByGroup := make(map[string]flowAgg)
	totalsByGroup := make(map[string]map[string]*clientProfileTotalCounter)
	channelsByGroup := make(map[string]map[int]*ChannelClientProfileSummary)

	for _, b := range buckets {
		for g, chMap := range b.byChannel {
			if filterGroup != "" && g != filterGroup {
				continue
			}
			if channelsByGroup[g] == nil {
				channelsByGroup[g] = make(map[int]*ChannelClientProfileSummary)
			}
			for chID, pMap := range chMap {
				sum := channelsByGroup[g][chID]
				if sum == nil {
					sum = &ChannelClientProfileSummary{Counts: make(map[string]int64)}
					channelsByGroup[g][chID] = sum
				}
				for profile, c := range pMap {
					if c.Allowed > 0 {
						sum.Counts[profile] += c.Allowed
						sum.Total += c.Allowed
					}
					sum.Detoured += c.Detoured
					sum.ShadowDetoured += c.ShadowDetoured
				}
			}
		}

		for g, pFlows := range b.flows {
			if filterGroup != "" && g != filterGroup {
				continue
			}
			if flowByGroup[g] == nil {
				flowByGroup[g] = make(flowAgg)
			}
			for profile, destMap := range pFlows {
				if flowByGroup[g][profile] == nil {
					flowByGroup[g][profile] = make(map[int]int64)
				}
				for chID, cnt := range destMap {
					flowByGroup[g][profile][chID] += cnt
				}
			}
		}

		for g, pTotals := range b.profileTotals {
			if filterGroup != "" && g != filterGroup {
				continue
			}
			if totalsByGroup[g] == nil {
				totalsByGroup[g] = make(map[string]*clientProfileTotalCounter)
			}
			for profile, pt := range pTotals {
				agg := totalsByGroup[g][profile]
				if agg == nil {
					agg = &clientProfileTotalCounter{}
					totalsByGroup[g][profile] = agg
				}
				agg.Total += pt.Total
				agg.Detoured += pt.Detoured
				agg.ShadowDetoured += pt.ShadowDetoured
			}
		}
	}

	groupSet := make(map[string]struct{})
	for g := range channelsByGroup {
		groupSet[g] = struct{}{}
	}
	for g := range totalsByGroup {
		groupSet[g] = struct{}{}
	}

	groups := make(map[string]*ClientRoutingGroupStats, len(groupSet))
	for g := range groupSet {
		gs := &ClientRoutingGroupStats{
			Group:    g,
			Channels: channelsByGroup[g],
			Flows:    make([]ClientRoutingProfileFlowRow, 0, len(operation_setting.AllClientProfiles)),
		}
		if gs.Channels == nil {
			gs.Channels = map[int]*ChannelClientProfileSummary{}
		}
		for _, profile := range operation_setting.AllClientProfiles {
			pt := totalsByGroup[g][profile]
			if pt == nil || pt.Total == 0 {
				continue
			}
			gs.TotalRequests += pt.Total
			gs.TotalDetoured += pt.Detoured
			gs.TotalShadowDetoured += pt.ShadowDetoured

			destMap := flowByGroup[g][profile]
			dests := make([]ClientRoutingFlowDest, 0, len(destMap))
			for chID, cnt := range destMap {
				dests = append(dests, ClientRoutingFlowDest{ChannelID: chID, Count: cnt})
			}
			sort.Slice(dests, func(i, j int) bool {
				if dests[i].Count != dests[j].Count {
					return dests[i].Count > dests[j].Count
				}
				return dests[i].ChannelID < dests[j].ChannelID
			})
			gs.Flows = append(gs.Flows, ClientRoutingProfileFlowRow{
				Profile:        profile,
				Total:          pt.Total,
				Detoured:       pt.Detoured,
				ShadowDetoured: pt.ShadowDetoured,
				Destinations:   dests,
			})
		}
		groups[g] = gs
	}

	// 倒序遍历环形缓冲，返回最新匹配的脱敏抽样
	samples := make([]ClientRoutingSample, 0, min(limit, s.sampleCount))
	for i := 0; i < s.sampleCount && len(samples) < limit; i++ {
		idx := (s.sampleHead - 1 - i + clientRoutingMaxSamples) % clientRoutingMaxSamples
		item := s.samples[idx]
		if filterGroup != "" && item.Group != filterGroup {
			continue
		}
		if filterProfile != "" && item.ClientProfile != filterProfile {
			continue
		}
		if query.ChannelID > 0 {
			hit := item.FinalChannelID == query.ChannelID ||
				slices.Contains(item.SkippedChannels, query.ChannelID) ||
				slices.Contains(item.WouldSkipChannels, query.ChannelID)
			if !hit {
				continue
			}
		}
		if query.OnlyDetour && !item.Detour && len(item.SkippedChannels) == 0 && len(item.WouldSkipChannels) == 0 {
			continue
		}
		item.MatchedRiskTags = slices.Clone(item.MatchedRiskTags)
		item.SkippedChannels = slices.Clone(item.SkippedChannels)
		item.WouldSkipChannels = slices.Clone(item.WouldSkipChannels)
		samples = append(samples, item)
	}

	return ClientRoutingStatsResponse{
		Window:     window,
		NodeScope:  "local",
		GlobalMode: operation_setting.GetCascadeSetting().GetClientRoutingMode(),
		Groups:     groups,
		Samples:    samples,
	}
}

// resetClientRoutingStatsForTest 仅供单元测试清空内存统计。
func resetClientRoutingStatsForTest() {
	s := globalClientRoutingStats
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.buckets {
		s.buckets[i] = nil
	}
	s.todayDateKey = ""
	s.todayBucket = newClientRoutingBucket(0)
	s.sampleHead = 0
	s.sampleCount = 0
}
