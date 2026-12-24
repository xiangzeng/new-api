package middleware

import (
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// RequestGuard 必须先于 Distribute 执行：被拒请求不占渠道 RPM、不推进多 Key 轮询、不打上游、不扣费。
func RequestGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		var format types.RelayFormat
		switch c.Request.URL.Path {
		case "/v1/chat/completions", "/v1/completions":
			format = types.RelayFormatOpenAI
		case "/v1/messages":
			format = types.RelayFormatClaude
		case "/v1/responses", "/v1/responses/compact":
			format = types.RelayFormatOpenAIResponses
		default:
			if !service.IsGeminiGenerationPath(c.Request.URL.Path) {
				c.Next()
				return
			}
			format = types.RelayFormatGemini
		}

		compiled := operation_setting.GetRequestGuardConfig()
		if compiled == nil || !compiled.Config.Enabled || compiled.Config.Mode == operation_setting.RequestGuardModeOff {
			c.Next()
			return
		}

		maxBody := int64(compiled.Config.MaxInspectBodyBytes)
		var body []byte
		bodyTooLarge := false

		if c.Request.ContentLength > maxBody {
			bodyTooLarge = true
		} else {
			storage, err := common.GetBodyStorage(c)
			if err != nil {
				c.Next()
				return
			}
			// GetBodyStorage 会关闭原始 body，必须立即还原以便后续中间件与转发读取。
			c.Request.Body = io.NopCloser(storage)
			if storage.Size() > maxBody {
				bodyTooLarge = true
			} else if raw, readErr := storage.Bytes(); readErr == nil {
				body = raw
			}
		}

		_, rejection := service.CheckRequestGuard(c, format, body, bodyTooLarge)
		if rejection == nil {
			c.Next()
			return
		}
		if format == types.RelayFormatClaude {
			c.AbortWithStatusJSON(rejection.StatusCode, gin.H{"type": "error", "error": rejection.ToClaudeError()})
		} else {
			c.AbortWithStatusJSON(rejection.StatusCode, gin.H{"error": rejection.ToOpenAIError()})
		}
	}
}

// RequestGuardPeerAuth 校验内部跨节点取证同步请求的 HMAC-SHA256 签名与单跳防环头。
func RequestGuardPeerAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := service.VerifyRequestGuardPeerSignature(c.Request, time.Now()); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": "unauthorized peer request: " + err.Error(),
			})
			return
		}
		c.Next()
	}
}
