package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// GetRequestGuardConfig GET /api/request_guard/config
// 管理员可查看当前生效配置与默认配置，仅 root 允许修改。
func GetRequestGuardConfig(c *gin.Context) {
	current := operation_setting.GetRequestGuardConfig().Config
	common.ApiSuccess(c, gin.H{
		"config":   current,
		"defaults": operation_setting.DefaultRequestGuardConfig(),
		"can_edit": c.GetInt("role") >= common.RoleRootUser,
	})
}

// UpdateRequestGuardConfig PUT /api/request_guard/config
// 仅 root 可改；未传字段回落默认值，任一字段不合法整体拒绝。保存后通过 options 表双节点热同步。
func UpdateRequestGuardConfig(c *gin.Context) {
	cfg := operation_setting.DefaultRequestGuardConfig()
	if err := common.DecodeJson(c.Request.Body, &cfg); err != nil {
		common.ApiErrorMsg(c, "invalid request body: "+err.Error())
		return
	}
	compiled, err := operation_setting.CompileRequestGuardConfig(cfg)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	serialized := operation_setting.RequestGuardConfigToJSONString(compiled.Config)
	if err := model.UpdateOption(operation_setting.RequestGuardOptionKey, serialized); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, usageanomaly.ActionRequestGuardConfigUpdate, map[string]interface{}{
		"enabled":         compiled.Config.Enabled,
		"mode":            compiled.Config.Mode,
		"source_policies": len(compiled.Config.SourcePolicies),
	})
	common.ApiSuccess(c, gin.H{
		"config":   operation_setting.GetRequestGuardConfig().Config,
		"can_edit": true,
	})
}
