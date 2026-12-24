package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientRoutingStatsWindowsAndFlows(t *testing.T) {
	resetClientRoutingStatsForTest()
	cs := operation_setting.GetCascadeSetting()
	origMode := cs.ClientRoutingMode
	cs.ClientRoutingMode = operation_setting.ClientRoutingModeEnforce
	t.Cleanup(func() { cs.ClientRoutingMode = origMode })

	now := time.Now()
	// 50 分钟前：计入 1h 与 today，不计入 15m
	RecordClientRoutingStats(ClientRoutingStatsInput{
		Timestamp:       now.Add(-50 * time.Minute),
		Group:           "codex",
		ClientProfile:   operation_setting.ClientProfileOpenCode,
		MatchedRule:     "ua:opencode",
		Mode:            "enforce",
		MaskedUA:        "opencode/0.3.0",
		SkippedChannels: []int{74},
		FinalChannelID:  80,
		Detour:          true,
		DetourReason:    ClientAffinityDetourReasonProfileMismatch,
	})
	// 5 分钟前：计入 15m、1h 与 today
	RecordClientRoutingStats(ClientRoutingStatsInput{
		Timestamp:      now.Add(-5 * time.Minute),
		Group:          "codex",
		ClientProfile:  operation_setting.ClientProfileCodexCLI,
		MatchedRule:    "header:originator",
		Mode:           "enforce",
		MaskedUA:       "codex_cli_rs/0.24.0",
		FinalChannelID: 74,
	})
	// 3 分钟前 shadow 观测
	RecordClientRoutingStats(ClientRoutingStatsInput{
		Timestamp:         now.Add(-3 * time.Minute),
		Group:             "codex",
		ClientProfile:     operation_setting.ClientProfileCursorCline,
		MatchedRule:       "ua:cursor",
		Mode:              "shadow",
		MaskedUA:          "Cursor/1.4.2",
		WouldSkipChannels: []int{74},
		FinalChannelID:    74,
	})

	resp15 := getClientRoutingStatsAt(ClientRoutingStatsQuery{Window: ClientRoutingWindow15m, Group: "codex"}, now)
	require.Contains(t, resp15.Groups, "codex")
	assert.Equal(t, int64(2), resp15.Groups["codex"].TotalRequests)
	assert.Equal(t, int64(0), resp15.Groups["codex"].TotalDetoured)
	assert.Equal(t, int64(1), resp15.Groups["codex"].TotalShadowDetoured)

	resp1h := getClientRoutingStatsAt(ClientRoutingStatsQuery{Window: ClientRoutingWindow1h, Group: "codex"}, now)
	assert.Equal(t, int64(3), resp1h.Groups["codex"].TotalRequests)
	assert.Equal(t, int64(1), resp1h.Groups["codex"].TotalDetoured)
	assert.Equal(t, int64(1), resp1h.Groups["codex"].TotalShadowDetoured)
	assert.Equal(t, int64(2), resp1h.Groups["codex"].Channels[74].Total)
	assert.Equal(t, int64(1), resp1h.Groups["codex"].Channels[74].Detoured)
	assert.Equal(t, int64(1), resp1h.Groups["codex"].Channels[74].ShadowDetoured)
	assert.Equal(t, int64(1), resp1h.Groups["codex"].Channels[80].Total)

	// 仅看绕行/拟绕行抽样筛选
	onlyDetour := getClientRoutingStatsAt(ClientRoutingStatsQuery{Window: ClientRoutingWindow1h, Group: "codex", OnlyDetour: true}, now)
	assert.Len(t, onlyDetour.Samples, 2)
	// 按画像筛选
	onlyOpenCode := getClientRoutingStatsAt(ClientRoutingStatsQuery{Window: ClientRoutingWindow1h, Group: "codex", Profile: "opencode"}, now)
	assert.Len(t, onlyOpenCode.Samples, 1)
	assert.Equal(t, "opencode", onlyOpenCode.Samples[0].ClientProfile)
	assert.Equal(t, "local", onlyOpenCode.NodeScope)
}

func TestClientRoutingSampleRingBufferCap(t *testing.T) {
	resetClientRoutingStatsForTest()
	now := time.Now()
	for i := 0; i < clientRoutingMaxSamples+25; i++ {
		RecordClientRoutingStats(ClientRoutingStatsInput{
			Timestamp:      now,
			RequestID:      fmt.Sprintf("req-%d", i),
			Group:          "codex",
			ClientProfile:  operation_setting.ClientProfileCodexCLI,
			FinalChannelID: 74,
		})
	}
	resp := getClientRoutingStatsAt(ClientRoutingStatsQuery{Window: ClientRoutingWindow1h, SampleLimit: 500}, now)
	assert.Len(t, resp.Samples, clientRoutingMaxSamples)
	assert.Equal(t, fmt.Sprintf("req-%d", clientRoutingMaxSamples+24), resp.Samples[0].RequestID)
}
