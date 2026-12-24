package middleware

import (
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ClientProfile 必须位于 RequestGuard / AntiDistill 之后、Distribute 之前：
// 被风控或防蒸馏拦截的请求不参与画像识别与分流统计；且在 Distribute 前完成打标供归属与级联选路使用。
func ClientProfile() gin.HandlerFunc {
	return func(c *gin.Context) {
		service.DetectClientProfile(c)
		c.Next()
	}
}
