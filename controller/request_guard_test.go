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
}
