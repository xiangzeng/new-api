package controller

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func groupNames(groups []cascadeGroupItem) []string {
	names := make([]string, 0, len(groups))
	for _, group := range groups {
		names = append(names, group.Name)
	}
	return names
}

func TestSortCascadeGroups(t *testing.T) {
	t.Run("未配置展示顺序时按组名升序（与旧版一致）", func(t *testing.T) {
		groups := []cascadeGroupItem{
			{Name: "kiro-高缓"},
			{Name: "default"},
			{Name: "kiro-特价"},
		}
		sortCascadeGroups(groups, map[string]int{})
		assert.Equal(t, []string{"default", "kiro-特价", "kiro-高缓"}, groupNames(groups))
	})

	t.Run("按配置顺序排，未入列的按组名升序垫底", func(t *testing.T) {
		groups := []cascadeGroupItem{
			{Name: "default"},
			{Name: "kiro-高缓"},
			{Name: "Q特价"},
			{Name: "vip"},
			{Name: "Q高缓"},
		}
		sortCascadeGroups(groups, map[string]int{"Q高缓": 1, "Q特价": 2, "kiro-高缓": 3})
		assert.Equal(t, []string{"Q高缓", "Q特价", "kiro-高缓", "default", "vip"}, groupNames(groups))
	})

	t.Run("孤儿分组一律沉底，即使排在配置列表里", func(t *testing.T) {
		groups := []cascadeGroupItem{
			{Name: "dead", Orphan: true},
			{Name: "default"},
			{Name: "Q高缓"},
		}
		sortCascadeGroups(groups, map[string]int{"dead": 1, "default": 2, "Q高缓": 3})
		assert.Equal(t, []string{"default", "Q高缓", "dead"}, groupNames(groups))
	})

	t.Run("配置里含已删除分组不影响其余顺序", func(t *testing.T) {
		groups := []cascadeGroupItem{
			{Name: "default"},
			{Name: "Q特价"},
			{Name: "Q高缓"},
		}
		sortCascadeGroups(groups, map[string]int{"已删除组": 1, "Q高缓": 2, "Q特价": 3})
		assert.Equal(t, []string{"Q高缓", "Q特价", "default"}, groupNames(groups))
	})
}

func TestNormalizeGroupSequence(t *testing.T) {
	assert.Equal(t,
		[]string{"Q高缓", "Q特价", "default"},
		normalizeGroupSequence([]string{" Q高缓 ", "", "Q特价", "Q高缓", "  ", "default"}),
	)
	assert.Equal(t, []string{}, normalizeGroupSequence(nil))
}

// noChannelGroups 用于不涉及旧版水位线落地的用例
func noChannelGroups(int) []string { return nil }

func TestMergeCascadeLimitsIsExclusivePerChannel(t *testing.T) {
	current := cascadeLimits{
		LegacyRpm: map[int]int{},
		GroupRpm: map[string]map[int]int{
			"高缓": {34: 20, 49: 8},
			"特价": {34: 10},
		},
		DailyQuota: map[int]int64{39: 50000000},
	}

	next, err := mergeCascadeLimits(current, []cascadeLimitItem{
		{ChannelId: 34, DailyQuota: 100000000}, // 水位线 → 每日额度：清掉全部分组的水位线
		{ChannelId: 39, Group: "高缓", Rpm: 30},  // 每日额度 → 水位线：清掉额度
		{ChannelId: 53, Group: "特价"},           // 未配置渠道清除：无副作用
	}, noChannelGroups)
	assert.NoError(t, err)
	assert.Equal(t, map[string]map[int]int{"高缓": {39: 30, 49: 8}}, next.GroupRpm)
	assert.Equal(t, map[int]int64{34: 100000000}, next.DailyQuota)

	// 入参 map 不被就地修改（它们是线上配置本体）
	assert.Equal(t, map[string]map[int]int{"高缓": {34: 20, 49: 8}, "特价": {34: 10}}, current.GroupRpm)
	assert.Equal(t, map[int]int64{39: 50000000}, current.DailyQuota)
}

func TestMergeCascadeLimitsGroupsAreIndependent(t *testing.T) {
	current := cascadeLimits{
		GroupRpm: map[string]map[int]int{"高缓": {59: 20}, "特价": {59: 20}},
	}

	next, err := mergeCascadeLimits(current, []cascadeLimitItem{
		{ChannelId: 59, Group: "特价", Rpm: 10},
	}, noChannelGroups)
	assert.NoError(t, err)
	assert.Equal(t, map[string]map[int]int{"高缓": {59: 20}, "特价": {59: 10}}, next.GroupRpm)

	// 带分组清除只清本组；分组清空后组名一并删掉
	next, err = mergeCascadeLimits(next, []cascadeLimitItem{
		{ChannelId: 59, Group: "特价"},
	}, noChannelGroups)
	assert.NoError(t, err)
	assert.Equal(t, map[string]map[int]int{"高缓": {59: 20}}, next.GroupRpm)
}

func TestMergeCascadeLimitsMaterializesLegacyRpm(t *testing.T) {
	current := cascadeLimits{
		LegacyRpm:  map[int]int{59: 20, 35: 5},
		GroupRpm:   map[string]map[int]int{},
		DailyQuota: map[int]int64{},
	}
	groups := func(channelId int) []string {
		if channelId == 59 {
			return []string{"高缓", "特价"}
		}
		return []string{"特价"}
	}

	// 首次改动 59：旧值 20 先落到它所在的每个分组，再按请求改特价为 10
	next, err := mergeCascadeLimits(current, []cascadeLimitItem{
		{ChannelId: 59, Group: "特价", Rpm: 10},
	}, groups)
	assert.NoError(t, err)
	assert.Equal(t, map[string]map[int]int{"高缓": {59: 20}, "特价": {59: 10}}, next.GroupRpm)
	assert.Equal(t, map[int]int{35: 5}, next.LegacyRpm, "未改动的渠道保留旧值")

	// 首次就清除：落地后再清本组，其他分组保留旧值，不会回落旧值
	next, err = mergeCascadeLimits(next, []cascadeLimitItem{
		{ChannelId: 35, Group: "特价"},
	}, groups)
	assert.NoError(t, err)
	assert.Empty(t, next.LegacyRpm)
	assert.Equal(t, map[string]map[int]int{"高缓": {59: 20}, "特价": {59: 10}}, next.GroupRpm)
}

func TestMergeCascadeLimitsClearsAllWithoutGroup(t *testing.T) {
	next, err := mergeCascadeLimits(cascadeLimits{
		LegacyRpm:  map[int]int{34: 20},
		GroupRpm:   map[string]map[int]int{"高缓": {34: 20, 49: 8}, "特价": {34: 10}},
		DailyQuota: map[int]int64{34: 1},
	}, []cascadeLimitItem{
		{ChannelId: 34},
	}, func(int) []string { return []string{"高缓", "特价"} })
	assert.NoError(t, err)
	assert.Empty(t, next.LegacyRpm)
	assert.Equal(t, map[string]map[int]int{"高缓": {49: 8}}, next.GroupRpm)
	assert.Empty(t, next.DailyQuota)
}

func TestMergeCascadeLimitsRejectsInvalid(t *testing.T) {
	_, err := mergeCascadeLimits(cascadeLimits{}, []cascadeLimitItem{{ChannelId: 34, Group: "高缓", Rpm: 20, DailyQuota: 1}}, noChannelGroups)
	assert.Error(t, err, "两种限流不能同时设置")

	_, err = mergeCascadeLimits(cascadeLimits{}, []cascadeLimitItem{{ChannelId: 0, Group: "高缓", Rpm: 20}}, noChannelGroups)
	assert.Error(t, err, "非法渠道 ID")

	_, err = mergeCascadeLimits(cascadeLimits{}, []cascadeLimitItem{{ChannelId: 34, Rpm: 20}}, noChannelGroups)
	assert.Error(t, err, "设置水位线须指定分组")
}

func TestCascadeShouldRetryCapacityError(t *testing.T) {
	setting := operation_setting.GetCascadeSetting()
	orig := *setting
	t.Cleanup(func() { *setting = orig })
	setting.ExtraFaultStatusCodes = nil
	setting.ExtraFaultKeywords = nil
	setting.IgnoreFaultKeywords = nil
	setting.CapacityDetourKeywords = []string{"native input budget"}

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	capacityErr := types.NewErrorWithStatusCode(errors.New("require approximately 136875 input tokens, exceeding the native input budget 124000"), types.ErrorCodeBadResponse, http.StatusBadRequest)
	plainErr := types.NewErrorWithStatusCode(errors.New("invalid request body"), types.ErrorCodeBadResponse, http.StatusBadRequest)

	assert.True(t, cascadeShouldRetry(ctx, info, capacityErr, 3), "容量类 400 应换渠道重试")
	assert.False(t, cascadeShouldRetry(ctx, info, capacityErr, 0), "无剩余重试次数")
	assert.False(t, cascadeShouldRetry(ctx, info, plainErr, 3), "普通 400 原样返回")

	setting.CapacityDetourKeywords = nil
	assert.False(t, cascadeShouldRetry(ctx, info, capacityErr, 3), "未配置关键词时行为不变")
}

func TestBackpressure529RetryNoTripNoDisableAndRetryAfter(t *testing.T) {
	setting := operation_setting.GetCascadeSetting()
	origSetting := *setting
	origDisableEnabled := common.AutomaticDisableChannelEnabled
	origDisableRanges := operation_setting.AutomaticDisableStatusCodeRanges
	t.Cleanup(func() {
		*setting = origSetting
		common.AutomaticDisableChannelEnabled = origDisableEnabled
		operation_setting.AutomaticDisableStatusCodeRanges = origDisableRanges
		model.ResetChannelHealth(9991)
	})

	setting.Enabled = true
	setting.FailureThreshold = 1
	setting.CooldownSeconds = 60
	common.AutomaticDisableChannelEnabled = true
	ranges, err := operation_setting.ParseHTTPStatusCodeRanges("401,429,529")
	require.NoError(t, err)
	operation_setting.AutomaticDisableStatusCodeRanges = ranges

	// 1. RelayErrorHandler 保留上游 Retry-After 响应头
	httpResp := &http.Response{
		StatusCode: 529,
		Header:     http.Header{"Retry-After": []string{"5"}},
		Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"overloaded_error","message":"All healthy credentials have reached max active session slots"}}`)),
	}
	parsedErr := service.RelayErrorHandler(t.Context(), httpResp, false)
	require.NotNil(t, parsedErr)
	assert.Equal(t, 529, parsedErr.StatusCode)
	assert.Equal(t, "5", parsedErr.GetRetryAfter())

	// 2. 级联允许单次请求平滑换渠道，且不计入 perf_metrics 失败
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := &relaycommon.RelayInfo{}
	assert.True(t, cascadeShouldRetry(ctx, info, parsedErr, 2), "529 满槽应允许平滑尝试下一渠道")
	assert.False(t, shouldRecordPerfMetricsFailure(ctx, parsedErr), "529 满槽不应计入性能故障率")

	// 3. processChannelError 不会熔断渠道也不会触发自动禁用（AutoBan=true 下同样安全）
	model.ResetChannelHealth(9991)
	processChannelError(ctx, *types.NewChannelError(9991, 14, "kiro-canary", false, "", true), parsedErr)
	assert.True(t, model.IsChannelHealthAvailable(9991), "529 满槽绝不可触发级联熔断")
	assert.False(t, service.ShouldDisableChannel(parsedErr), "529 满槽绝不可触发自动禁用")
}

func TestMergeClientRoutingPolicies(t *testing.T) {
	current := cascadeClientRoutingPolicyMaps{
		ChannelPolicies: map[int]operation_setting.ChannelClientRoutingPolicy{
			74: {Mode: operation_setting.ClientRoutingModeShadow, AllowedClientProfiles: []string{"codex_cli"}},
		},
		GroupChannelPolicies: map[string]map[int]operation_setting.ChannelClientRoutingPolicy{
			"codex": {74: {Mode: operation_setting.ClientRoutingModeEnforce, AllowedClientProfiles: []string{"codex_cli"}}},
		},
	}

	// 保存渠道级并携带 group="codex" 时，应清掉同组旧覆盖，避免保存后仍被旧覆盖遮挡
	next, err := mergeClientRoutingPolicies(current, []clientRoutingPolicyItem{
		{Scope: "channel", ChannelId: 74, Group: "codex", Mode: "enforce", AllowedClientProfiles: []string{"codex_cli", "cursor_cline"}},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"codex_cli", "cursor_cline"}, next.ChannelPolicies[74].AllowedClientProfiles)
	assert.Empty(t, next.GroupChannelPolicies)
	// 入参不被就地修改
	assert.Equal(t, "shadow", current.ChannelPolicies[74].Mode)

	// 重置为 off + 空列表应删键不留残渣
	next, err = mergeClientRoutingPolicies(next, []clientRoutingPolicyItem{
		{Scope: "channel", ChannelId: 74, Mode: "off", AllowedClientProfiles: nil},
	})
	require.NoError(t, err)
	assert.Empty(t, next.ChannelPolicies)

	// 非法参数拒绝
	_, err = mergeClientRoutingPolicies(current, []clientRoutingPolicyItem{{Scope: "group", ChannelId: 74, Mode: "enforce"}})
	assert.Error(t, err)
	_, err = mergeClientRoutingPolicies(current, []clientRoutingPolicyItem{{Scope: "channel", ChannelId: 74, Mode: "bad"}})
	assert.Error(t, err)
	_, err = mergeClientRoutingPolicies(current, []clientRoutingPolicyItem{{Scope: "channel", ChannelId: 74, Mode: "enforce", AllowedClientProfiles: []string{"invalid_bot"}}})
	assert.Error(t, err)
}

func TestMergeClientRoutingRiskPolicies(t *testing.T) {
	item := clientRoutingPolicyItem{Scope: "group", Group: "codex", ChannelId: 74, Mode: "enforce", BlockedRiskTags: []string{" Distillation ", "distillation", "risk_shape"}}
	saved, err := mergeClientRoutingPolicies(cascadeClientRoutingPolicyMaps{}, []clientRoutingPolicyItem{item})
	require.NoError(t, err)
	assert.Equal(t, []string{"distillation", "risk_shape"}, saved.GroupChannelPolicies["codex"][74].BlockedRiskTags)
	cloned, err := mergeClientRoutingPolicies(saved, nil)
	require.NoError(t, err)
	cloned.GroupChannelPolicies["codex"][74].BlockedRiskTags[0] = "suspect_ua"
	assert.Equal(t, "distillation", saved.GroupChannelPolicies["codex"][74].BlockedRiskTags[0])
	item.BlockedRiskTags = []string{"unknown"}
	_, err = mergeClientRoutingPolicies(saved, []clientRoutingPolicyItem{item})
	require.Error(t, err)
	item.BlockedRiskTags = []string{}
	item.Mode = "off"
	cleared, err := mergeClientRoutingPolicies(saved, []clientRoutingPolicyItem{item})
	require.NoError(t, err)
	assert.Empty(t, cleared.GroupChannelPolicies)
}
