package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func performRequestGuardConfigUpdate(t *testing.T, body string) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/request_guard/config", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	c.Set("username", "root")
	UpdateRequestGuardConfig(c)
	require.Equal(t, http.StatusOK, w.Code)
	var payload map[string]any
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &payload))
	return payload
}

func TestRequestGuardConfigAPIValidatesAuditsAndBlocksGenericOption(t *testing.T) {
	db := setupUsageAnomalyControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
		operation_setting.SetRequestGuardJevApiKey("")
		_, _ = operation_setting.SetRequestGuardConfig(operation_setting.DefaultRequestGuardConfig())
	})

	// 1. 非法正则：整体拒绝，不写库不写审计
	rejected := performRequestGuardConfigUpdate(t, `{"blacklist_regexes":["[invalid-regex"]}`)
	assert.Equal(t, false, rejected["success"])
	assert.Contains(t, rejected["message"], "invalid blacklist regex")
	var optCount, auditCount int64
	require.NoError(t, db.Model(&model.Option{}).Count(&optCount).Error)
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeManage).Count(&auditCount).Error)
	assert.Zero(t, optCount)
	assert.Zero(t, auditCount)

	// 2. 非法策略参数（rate_limit 缺少 rpm_limit）整体拒绝
	rejectedPolicy := performRequestGuardConfigUpdate(t, `{"source_policies":[{"name":"bad","enabled":true,"groups":["g1"],"action":"rate_limit","rpm_limit":0}]}`)
	assert.Equal(t, false, rejectedPolicy["success"])
	assert.Contains(t, rejectedPolicy["message"], "rpm_limit")

	// 3. 合法配置：落库 options 表、热更新内存快照并写管理审计
	accepted := performRequestGuardConfigUpdate(t, `{
		"mode": "enforce",
		"empty_502_max_retries_normal": 1,
		"empty_502_max_retries_risk": 0,
		"blacklist_keywords": ["poison-template"],
		"source_policies": [{
			"name": "watch-laijuncheng",
			"enabled": true,
			"token_ids": [2985],
			"only_risk_shape": true,
			"action": "rate_limit",
			"rpm_limit": 5
		}]
	}`)
	require.Equal(t, true, accepted["success"], accepted["message"])

	var stored model.Option
	require.NoError(t, db.Where(&model.Option{Key: operation_setting.RequestGuardOptionKey}).First(&stored).Error)
	assert.Contains(t, stored.Value, `"poison-template"`)
	assert.Equal(t, []string{"poison-template"}, operation_setting.GetRequestGuardConfig().BlacklistKeywords)
	require.Len(t, operation_setting.GetRequestGuardConfig().CompiledPolicies, 1)
	assert.Equal(t, 5, operation_setting.GetRequestGuardConfig().CompiledPolicies[0].Raw.RpmLimit)

	var audit model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeManage).First(&audit).Error)
	assert.Contains(t, audit.Other, `"action":"request_guard.config_update"`)

	// 4. 通用设置接口 PUT /api/option/ 禁止覆盖 RequestGuardConfig
	wOpt := httptest.NewRecorder()
	cOpt, _ := gin.CreateTestContext(wOpt)
	cOpt.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"RequestGuardConfig","value":"{}"}`))
	UpdateOption(cOpt)
	assert.Contains(t, wOpt.Body.String(), `"success":false`)
	require.NoError(t, db.Where(&model.Option{Key: operation_setting.RequestGuardOptionKey}).First(&stored).Error)
	assert.Contains(t, stored.Value, `"poison-template"`)

	// 5. GET /api/request_guard/config 返回当前生效配置与默认值
	wGet := httptest.NewRecorder()
	cGet, _ := gin.CreateTestContext(wGet)
	cGet.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/config", nil)
	cGet.Set("role", common.RoleAdminUser)
	GetRequestGuardConfig(cGet)
	require.Equal(t, http.StatusOK, wGet.Code)
	assert.Contains(t, wGet.Body.String(), `"poison-template"`)
	assert.Contains(t, wGet.Body.String(), `"can_edit":false`)

	// 6. 二审配置校验：非法 second_stage_mode 或越界阈值整体拒绝
	badMode := performRequestGuardConfigUpdate(t, `{"second_stage_enabled":true,"second_stage_mode":"invalid_mode"}`)
	assert.Equal(t, false, badMode["success"])
	assert.Contains(t, badMode["message"], "second_stage_mode")

	badThresh := performRequestGuardConfigUpdate(t, `{"second_stage_threshold_jailbreak":1.5}`)
	assert.Equal(t, false, badThresh["success"])
	assert.Contains(t, badThresh["message"], "second_stage_threshold_jailbreak")

	// 7. 写入 jev_api_key：落入独立敏感 Option 键，不进 RequestGuardConfig JSON，GET 只返回脱敏状态且 GET /api/option/ 隐藏
	const secretKey = "tsai_live_secret_1234567890"
	savedKey := performRequestGuardConfigUpdate(t, `{
		"second_stage_enabled": true,
		"second_stage_mode": "shadow_async",
		"second_stage_threshold_jailbreak": 0.88,
		"jev_api_key": "`+secretKey+`"
	}`)
	require.Equal(t, true, savedKey["success"], savedKey["message"])
	assert.Equal(t, secretKey, operation_setting.GetRequestGuardJevApiKey())

	require.NoError(t, db.Where(&model.Option{Key: operation_setting.RequestGuardOptionKey}).First(&stored).Error)
	assert.NotContains(t, stored.Value, secretKey, "Jev API key must never be serialized into RequestGuardConfig")

	var storedKey model.Option
	require.NoError(t, db.Where(&model.Option{Key: operation_setting.RequestGuardJevApiKeyOptionKey}).First(&storedKey).Error)
	assert.Equal(t, secretKey, storedKey.Value)

	// GET /api/request_guard/config 只返回脱敏掩码
	wGetKey := httptest.NewRecorder()
	cGetKey, _ := gin.CreateTestContext(wGetKey)
	cGetKey.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/config", nil)
	cGetKey.Set("role", common.RoleAdminUser)
	GetRequestGuardConfig(cGetKey)
	assert.Contains(t, wGetKey.Body.String(), `"jev_api_key_configured":true`)
	assert.Contains(t, wGetKey.Body.String(), `"jev_api_key_masked":"tsai...7890"`)
	assert.NotContains(t, wGetKey.Body.String(), secretKey)

	// GET /api/option/ 自动隐藏 RequestGuardJevApiKey
	wAllOpt := httptest.NewRecorder()
	cAllOpt, _ := gin.CreateTestContext(wAllOpt)
	cAllOpt.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(cAllOpt)
	assert.NotContains(t, wAllOpt.Body.String(), operation_setting.RequestGuardJevApiKeyOptionKey)
	assert.NotContains(t, wAllOpt.Body.String(), secretKey)

	// PUT /api/option/ 禁止覆盖 RequestGuardJevApiKey
	wOptKey := httptest.NewRecorder()
	cOptKey, _ := gin.CreateTestContext(wOptKey)
	cOptKey.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"RequestGuardJevApiKey","value":"hijack"}`))
	UpdateOption(cOptKey)
	assert.Contains(t, wOptKey.Body.String(), `"success":false`)
	assert.Equal(t, secretKey, operation_setting.GetRequestGuardJevApiKey())

	// 后续 PUT /api/request_guard/config 不传 jev_api_key 时保留原密钥
	updatedOther := performRequestGuardConfigUpdate(t, `{"second_stage_enabled":true,"second_stage_mode":"enforce"}`)
	require.Equal(t, true, updatedOther["success"], updatedOther["message"])
	assert.Equal(t, secretKey, operation_setting.GetRequestGuardJevApiKey())

	// 8. 短期抽样取证 TTL 与 Jev 自定义知识库规则校验
	badTTL := performRequestGuardConfigUpdate(t, `{"second_stage_evidence_ttl_seconds":60}`)
	assert.Equal(t, false, badTTL["success"])
	assert.Contains(t, badTTL["message"], "second_stage_evidence_ttl_seconds")

	badRuleDim := performRequestGuardConfigUpdate(t, `{"second_stage_custom_rules":[{"dimension":"unknown","polarity":"false","text":"safe","enabled":true}]}`)
	assert.Equal(t, false, badRuleDim["success"])
	assert.Contains(t, badRuleDim["message"], "invalid dimension")

	badRulePol := performRequestGuardConfigUpdate(t, `{"second_stage_custom_rules":[{"dimension":"bulk_distillation_task","polarity":"maybe","text":"safe","enabled":true}]}`)
	assert.Equal(t, false, badRulePol["success"])
	assert.Contains(t, badRulePol["message"], "invalid polarity")

	tooMany := make([]string, 0, 21)
	for i := 0; i < 21; i++ {
		tooMany = append(tooMany, `{"dimension":"bulk_distillation_task","polarity":"false","text":"ok","enabled":true}`)
	}
	badTooMany := performRequestGuardConfigUpdate(t, `{"second_stage_custom_rules":[`+strings.Join(tooMany, ",")+`]}`)
	assert.Equal(t, false, badTooMany["success"])
	assert.Contains(t, badTooMany["message"], "exceeds max 20")

	validRules := performRequestGuardConfigUpdate(t, `{
		"second_stage_evidence_sampling_enabled": true,
		"second_stage_evidence_ttl_seconds": 3600,
		"second_stage_custom_rules": [
			{"id":"r1","dimension":"bulk_distillation_task","polarity":"false","text":"单轮报错翻译属于正常开发","enabled":true}
		]
	}`)
	require.Equal(t, true, validRules["success"], validRules["message"])
	compiled := operation_setting.GetRequestGuardConfig()
	assert.True(t, compiled.Config.SecondStageEvidenceSamplingEnabled)
	assert.Equal(t, 3600, compiled.Config.SecondStageEvidenceTTLSeconds)
	require.Len(t, compiled.EnabledJevCustomRules, 1)
	assert.NotEmpty(t, compiled.JevCriteriaHash)
}
