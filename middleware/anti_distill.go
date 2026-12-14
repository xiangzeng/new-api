package middleware

import (
	"io"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const antiDistillMaxBody = 64 << 10

// AntiDistill 必须先于 Distribute 执行，避免被拒请求占用渠道 RPM 或推进轮询。
func AntiDistill() gin.HandlerFunc {
	return func(c *gin.Context) {
		var format types.RelayFormat
		switch c.Request.URL.Path {
		case "/v1/chat/completions":
			format = types.RelayFormatOpenAI
		case "/v1/messages":
			format = types.RelayFormatClaude
		case "/v1/responses":
			format = types.RelayFormatOpenAIResponses
		default:
			c.Next()
			return
		}
		if c.Request.ContentLength > antiDistillMaxBody {
			c.Next()
			return
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			c.Next()
			return
		}
		// GetBodyStorage 会关闭原始 body。分块或压缩请求以缓存中的实际大小为准。
		c.Request.Body = io.NopCloser(storage)
		if storage.Size() > antiDistillMaxBody {
			c.Next()
			return
		}
		body, err := storage.Bytes()
		if err != nil {
			c.Next()
			return
		}
		rejection := service.CheckAntiDistillation(c, format, body)
		if rejection == nil {
			c.Next()
			return
		}
		requestID := c.GetString(common.RequestIdKey)
		if format == types.RelayFormatClaude {
			e := rejection.ToClaudeError()
			e.Message = common.MessageWithRequestId(e.Message, requestID)
			c.AbortWithStatusJSON(rejection.StatusCode, gin.H{"type": "error", "error": e})
		} else {
			e := rejection.ToOpenAIError()
			e.Message = common.MessageWithRequestId(e.Message, requestID)
			c.AbortWithStatusJSON(rejection.StatusCode, gin.H{"error": e})
		}
	}
}
