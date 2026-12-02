package usageanomaly

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 保存时严格校验：任何一项不合法都整体拒绝。
func TestValidateSettingsRejects(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]any
		errHas string
	}{
		{"unknown key", map[string]any{"enabled": false}, "没有 enabled 这个配置项"},
		{"below min", map[string]any{"volume_min_excess_usd": 10.0}, "volume_min_excess_usd 需要在 100 到 1e+06 之间"},
		{"not a number", map[string]any{"rpm_spike_ratio": "3"}, "rpm_spike_ratio 需要是数字"},
		{"fraction for integer", map[string]any{"identity_window_hours": 2.5}, "identity_window_hours 需要是整数"},
		{"bad enum", map[string]any{"admin_op.redemption.create": "loud"}, "只能是 push / dashboard / off"},
		{"not a mention", map[string]any{"notify_mention": "@owner, everyone"}, `"everyone" 不是 @用户名`},
		{"notice above alert", map[string]any{"deviation_notice_usd": 5000.0}, "看板标黄门槛（5000）不能高于用量异常门槛（3000）"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]any{"push_rpm_spike": true}
			for k, v := range tc.values {
				values[k] = v
			}
			_, _, err := ValidateSettings(DefaultConfig(), values)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errHas)
		})
	}
}

// 合法的值规范化后生效；和默认值相同的项不存；默认配置（包括里面的 map）不被改动。
func TestValidateSettingsAppliesAndKeepsOnlyChanges(t *testing.T) {
	base := DefaultConfig()
	normalized, cfg, err := ValidateSettings(base, map[string]any{
		"volume_min_excess_usd":      5000.0,
		"identity_window_hours":      48.0,
		"rpm_spike_ratio":            3.0, // 和默认值相同
		"admin_op.redemption.create": "push",
		"identity.cold_start":        false,
		"notify_mention":             "@a，@b_2",
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"volume_min_excess_usd":      5000.0,
		"identity_window_hours":      int64(48),
		"admin_op.redemption.create": "push",
		"identity.cold_start":        false,
		"notify_mention":             "@a @b_2",
	}, normalized)

	assert.Equal(t, 5000.0, cfg.VolumeMinExcessUSD)
	assert.Equal(t, int64(48*3600), cfg.IdentityWindowS)
	assert.Equal(t, LevelPush, cfg.AdminActions["redemption.create"].Level)
	assert.False(t, cfg.IdentityOn(IdentityColdStart))
	assert.True(t, cfg.IdentityOn(IdentityNewToken))
	assert.Equal(t, "@a @b_2", cfg.NotifyMention)

	assert.Equal(t, LevelDashboard, base.AdminActions["redemption.create"].Level)
	assert.True(t, base.IdentityOn(IdentityColdStart))
}

// 读已存配置时，不认识或不合法的单项跳过并报出来，其余照常生效（比如回滚到旧版本后）。
func TestApplySettingsSkipsInvalidItems(t *testing.T) {
	cfg, errs := ApplySettings(DefaultConfig(), map[string]any{
		"volume_min_excess_usd":  4000.0,
		"removed_in_new_version": true,
		"rpm_spike_min":          -1.0,
	})
	assert.Len(t, errs, 2)
	assert.Equal(t, 4000.0, cfg.VolumeMinExcessUSD)
	assert.Equal(t, DefaultConfig().RPMSpikeMin, cfg.RPMSpikeMin)
}

// 「监测规则被修改」推送里的变更描述。
func TestDescribeSettingChanges(t *testing.T) {
	before := DefaultConfig()
	_, after, err := ValidateSettings(before, map[string]any{
		"volume_min_excess_usd":      5000.0,
		"distill_streamless_share":   0.9,
		"identity_window_hours":      24.0,
		"admin_op.redemption.create": "off",
		"push_daily_spike":           true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"用量异常门槛（比平时同一时刻最高多花） $3000 → $5000",
		"单独多花也推送 关 → 开",
		"像蒸馏的非流式占比 80% → 90%",
		"换人迹象往前看 72 小时 → 24 小时",
		"管理操作「生成兑换码」 只进看板 → 不记录",
	}, DescribeSettingChanges(before, after))
	assert.Empty(t, DescribeSettingChanges(after, after))
}

// 页面上每一项都能看到默认值和当前值。
func TestSettingStates(t *testing.T) {
	base := DefaultConfig()
	_, cfg, err := ValidateSettings(base, map[string]any{"admin_op.user.update": "dashboard"})
	require.NoError(t, err)
	states := SettingStates(base, cfg)
	require.Len(t, states, len(SettingFields()))
	var overridden []string
	for _, s := range states {
		if s.Overridden {
			overridden = append(overridden, s.Key)
			assert.Equal(t, "push", s.Default)
			assert.Equal(t, "dashboard", s.Value)
		}
	}
	assert.Equal(t, []string{"admin_op.user.update"}, overridden)
}
