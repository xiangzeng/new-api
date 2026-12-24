package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
		relayInfo   *relaycommon.RelayInfo
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			// 上游余额 / 额度 / 号池用尽类错误改写成中性提示，不把上游欠费信息露给用户
			newAPIError = service.RewriteUpstreamAccountInsufficientError(newAPIError)
			// 已向客户端吐过内容时无法透明切换，但故障线路已被级联隔离，
			// 补一句提示说明重试即可换线路（流已写出时只随错误日志留痕）
			if relayInfo != nil && relayInfo.HasSendResponse() &&
				common.GetContextKeyBool(c, constant.ContextKeyCascadeRetryHint) {
				newAPIError.SetMessage(newAPIError.Error() + "（该线路已临时隔离，直接重试即可自动切换其他线路 | Faulty upstream isolated, just retry to be routed elsewhere）")
			}
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			// 流式响应已开始写出时禁止再写 JSON 错误体，避免污染已发送的响应
			if c.Writer.Written() {
				// 所有渠道都是空完成：客户端只收到过保活 ping，补一个 SSE 错误事件，免得它当成正常结束的空回答
				if newAPIError.GetErrorCode() == types.ErrorCodeEmptyResponse && relayFormat == types.RelayFormatOpenAI {
					newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
					_ = helper.ObjectData(c, gin.H{"error": newAPIError.ToOpenAIError()})
				}
				return
			}
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			if ra := newAPIError.GetRetryAfter(); ra != "" {
				c.Header("Retry-After", ra)
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		return
	}

	relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)

	priceData, err := helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			return
		}
	}

	defer func() {
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil

	// 级联模式下重试上限 = 候选渠道数，而非全局最大重试次数
	maxRetryTimes := common.RetryTimes
	if service.CascadeEnabled() {
		maxRetryTimes = service.GetCascadeMaxRetryTimes(c, relayInfo.TokenGroup, relayInfo.OriginModelName, c.Request.URL.Path)
	}
	empty502Count := 0

	for ; retryParam.GetRetry() <= maxRetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		// 渠道指标按 attempt 级计耗时：重试后不把前序失败渠道消耗的时间算到成功渠道头上
		attemptStart := time.Now()
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}
		addUsedChannel(c, channel.Id)
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			newAPIError = billingErr
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}

		if newAPIError == nil {
			relayInfo.LastError = nil
			if service.CascadeEnabled() {
				// 流式请求可能「表面成功」但实际异常断流（超时/读错误/未收到完成标记），
				// 这类失败无法透明切换（已向客户端吐字），但要计入熔断，让重发绕开坏渠道
				outcome, faultReason := service.ClassifyStreamEnd(relayInfo.StreamStatus)
				switch outcome {
				case service.StreamOutcomeFault:
					logger.LogWarn(c, fmt.Sprintf("级联：渠道 #%d（%s）流异常结束计入故障：%s", channel.Id, channel.Name, faultReason))
					model.RecordChannelAttempt(channel.Id, model.ChannelAttemptFault, 0, 0, false)
					if model.MarkChannelHealthFailure(channel.Id, faultReason) {
						model.RecordChannelTrip(channel.Id)
						model.AppendChannelHealthEvent(channel.Id, model.ChannelHealthEventTrip, faultReason)
						logger.LogWarn(c, fmt.Sprintf("级联：渠道 #%d（%s）触发熔断，进入冷却", channel.Id, channel.Name))
					}
					service.ClearCurrentChannelAffinityCacheOnFault(c)
				case service.StreamOutcomeSuccess:
					latencyMs := time.Since(attemptStart).Milliseconds()
					hasTtft := relayInfo.IsStream && relayInfo.HasSendResponse()
					ttftMs := int64(0)
					if hasTtft {
						ttftMs = relayInfo.FirstResponseTime.Sub(attemptStart).Milliseconds()
					}
					model.RecordChannelAttempt(channel.Id, model.ChannelAttemptSuccess, latencyMs, ttftMs, hasTtft)
					if model.MarkChannelHealthSuccess(channel.Id) {
						model.RecordChannelRestore(channel.Id)
						model.AppendChannelHealthEvent(channel.Id, model.ChannelHealthEventRestore, "连续成功恢复（真实流量）")
						logger.LogInfo(c, fmt.Sprintf("级联：渠道 #%d（%s）连续成功达标，恢复健康", channel.Id, channel.Name))
					}
				case service.StreamOutcomeNeutral:
					model.RecordChannelAttempt(channel.Id, model.ChannelAttemptOther, 0, 0, false)
				}
			}
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		isEmptyCompletion502 := service.IsUpstreamEmptyCompletionError(newAPIError, relayInfo.UpstreamEmptyCompletion)
		empty502RetryCapped := false
		if isEmptyCompletion502 {
			empty502Count++
			service.RecordEmptyCompletion502(c, channel.Id, relayInfo.OriginModelName)
			if maxEmptyRetries := service.MaxEmptyCompletion502Retries(c); maxEmptyRetries >= 0 && empty502Count > maxEmptyRetries {
				empty502RetryCapped = true
				service.MarkRequestGuardEmpty502RetryCapped(c)
				logger.LogWarn(c, fmt.Sprintf("request_guard: empty completion 502 retry capped at %d (max=%d), stop retrying channel #%d", empty502Count, maxEmptyRetries, channel.Id))
			}
		}

		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)

		// 请求级排除：本次请求内不再重选已失败的渠道
		retryParam.AddExcludedChannel(channel.Id)

		if empty502RetryCapped {
			break
		}

		// 上游空完成：处理器把上游块全部扣下了，客户端只收到过保活 ping，可以在同一个流上换渠道重放。
		// 客户端已经断开就没必要再试。
		if relayInfo.UpstreamEmptyCompletion {
			if c.Request.Context().Err() != nil {
				break
			}
			relayInfo.ResetAfterEmptyCompletion()
		} else if c.Writer.Written() {
			// 流已开始写出则不再重试，避免在已发送内容之后追加新响应
			break
		}

		if !shouldRetry(c, relayInfo, newAPIError, maxRetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil && shouldRecordPerfMetricsFailure(c, newAPIError) {
		gopool.Go(func() {
			perfmetrics.RecordRelaySample(relayInfo, false, 0)
		})
	}
}

// shouldRecordPerfMetricsFailure 判断请求失败是否应计入性能健康（perf_metrics）的失败样本。
// 被拒绝的请求（4xx 拒绝/参数错误/额度不足/违规拦截/模型不存在等）与客户端主动断开不计入失败，
// 仅保留上游/网关 5xx、网络/读取错误及明确渠道故障。
func shouldRecordPerfMetricsFailure(c *gin.Context, apiErr *types.NewAPIError) bool {
	if apiErr == nil {
		return false
	}
	if (c != nil && c.Request != nil && c.Request.Context().Err() != nil) || errors.Is(apiErr, context.Canceled) {
		return false
	}
	code := apiErr.GetErrorCode()
	if service.IsViolationFeeCode(code) || service.HasCSAMViolationMarker(apiErr) {
		return false
	}
	switch code {
	case types.ErrorCodeInvalidRequest,
		types.ErrorCodeBadRequestBody,
		types.ErrorCodeReadRequestBodyFailed,
		types.ErrorCodeSensitiveWordsDetected,
		types.ErrorCodePromptBlocked,
		types.ErrorCodeAccessDenied,
		types.ErrorCodeModelNotFound,
		types.ErrorCodeModelPriceError,
		types.ErrorCodeInsufficientUserQuota,
		types.ErrorCodePreConsumeTokenQuotaFailed,
		types.ErrorCodeTokenDailyQuotaExhausted:
		return false
	}
	if service.IsChannelBackpressureError(apiErr) {
		return false
	}
	if !types.IsChannelError(apiErr) && apiErr.StatusCode >= http.StatusBadRequest && apiErr.StatusCode < http.StatusInternalServerError {
		return false
	}
	return true
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		detail := service.BuildChannelSelectionDetail(c, retryParam.TokenGroup, selectGroup, info.OriginModelName)
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s；%s", selectGroup, info.OriginModelName, err.Error(), detail), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		detail := service.BuildChannelSelectionDetail(c, retryParam.TokenGroup, selectGroup, info.OriginModelName)
		return nil, types.NewError(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）；%s", selectGroup, info.OriginModelName, detail), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func shouldRetry(c *gin.Context, info *relaycommon.RelayInfo, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	if service.CascadeEnabled() {
		return cascadeShouldRetry(c, info, openaiErr, retryTimes)
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

// cascadeShouldRetry 级联模式的切换判定：只有「渠道故障类」与「容量类」（本次请求超出该渠道
// 输入上限）错误才切换到下一个渠道，其余错误（如 400 格式错误）原样返回用户。
// 渠道亲和的 skip-retry 不阻断级联切换。
// 详见 docs/channel/cascade-failover.md
func cascadeShouldRetry(c *gin.Context, info *relaycommon.RelayInfo, openaiErr *types.NewAPIError, retryTimes int) bool {
	// 已向客户端发过内容后不能切换重试（会二次输出），交由熔断标记 + 客户端重试兜底
	if info != nil && info.HasSendResponse() {
		return false
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if code := openaiErr.StatusCode; code >= 200 && code < 300 {
		return false
	}
	return service.IsChannelFaultError(openaiErr) || service.IsChannelCapacityError(openaiErr) || service.IsChannelBackpressureError(openaiErr)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 级联模式：故障类错误记入健康注册表（可能触发熔断），并处理当前会话的渠道亲和：
	// 旧模式清除亲和、成功后重绑到新渠道；归属模式保留归属、本次绕行、恢复后回归。
	capacityErr := service.CascadeEnabled() && service.IsChannelCapacityError(err)
	backpressureErr := service.IsChannelBackpressureError(err)
	if service.CascadeEnabled() {
		if capacityErr {
			// 容量类错误（本次请求超出该渠道输入上限）是请求级的：计 attempt 不计 fault、不熔断、不改归属，
			// 并记住「亲和键 + 渠道」一段时间，期间同一亲和键的请求直接跳过该渠道
			model.RecordChannelAttempt(channelError.ChannelId, model.ChannelAttemptOther, 0, 0, false)
			service.RecordChannelAffinityCapacityDetour(c, channelError.ChannelId)
			logger.LogWarn(c, fmt.Sprintf("级联：渠道 #%d（%s）报本次请求超出输入上限，换渠道重试且不计故障", channelError.ChannelId, channelError.ChannelName))
		} else if backpressureErr {
			// 满槽/过载背压是受控保护信号：计 attempt 不计 fault、不熔断、不改归属、不禁用
			model.RecordChannelAttempt(channelError.ChannelId, model.ChannelAttemptOther, 0, 0, false)
			logger.LogWarn(c, fmt.Sprintf("级联：渠道 #%d（%s）触发满槽背压（HTTP %d），本次尝试换渠道但不计故障、不熔断、不禁用", channelError.ChannelId, channelError.ChannelName, err.StatusCode))
		} else if service.IsChannelFaultError(err) {
			model.RecordChannelAttempt(channelError.ChannelId, model.ChannelAttemptFault, 0, 0, false)
			if model.MarkChannelHealthFailure(channelError.ChannelId, err.ErrorWithStatusCode()) {
				model.RecordChannelTrip(channelError.ChannelId)
				model.AppendChannelHealthEvent(channelError.ChannelId, model.ChannelHealthEventTrip, err.ErrorWithStatusCode())
				logger.LogWarn(c, fmt.Sprintf("级联：渠道 #%d（%s）触发熔断，进入冷却", channelError.ChannelId, channelError.ChannelName))
			}
			if !model.IsChannelHealthAvailable(channelError.ChannelId) {
				common.SetContextKey(c, constant.ContextKeyCascadeRetryHint, true)
			}
			service.ClearCurrentChannelAffinityCacheOnFault(c)
		} else {
			// 非故障类错误（如 400）：计 attempt 不计 fault，错误率反映的是渠道质量
			model.RecordChannelAttempt(channelError.ChannelId, model.ChannelAttemptOther, 0, 0, false)
		}
	}
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	// 容量类错误与满槽背压是受控保护信号，绝不触发渠道自动禁用
	if !capacityErr && !backpressureErr && service.ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	auditEntry := logger.AuditEntry{
		Timestamp:    time.Now().Format(time.RFC3339),
		RequestId:    c.GetString(common.RequestIdKey),
		ChannelId:    channelError.ChannelId,
		ChannelName:  channelError.ChannelName,
		StatusCode:   err.StatusCode,
		ModelName:    c.GetString("original_model"),
		ErrorCode:    string(err.GetErrorCode()),
		ErrorSummary: err.Error(),
	}

	if !constant.ErrorLogEnabled {
		auditEntry.SkipReason = "error_log_disabled"
	} else if !types.IsRecordErrorLog(err) {
		auditEntry.SkipReason = "no_record_flag"
	} else {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId := c.GetInt("channel_id")
		other := make(map[string]interface{})
		if c.Request != nil && c.Request.URL != nil {
			other["request_path"] = c.Request.URL.Path
		}
		other["error_type"] = err.GetErrorType()
		other["error_code"] = err.GetErrorCode()
		other["status_code"] = err.StatusCode
		other["channel_id"] = channelId
		other["channel_name"] = c.GetString("channel_name")
		other["channel_type"] = c.GetInt("channel_type")
		adminInfo := make(map[string]interface{})
		adminInfo["use_channel"] = c.GetStringSlice("use_channel")
		isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
		if isMultiKey {
			adminInfo["is_multi_key"] = true
			adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
		}
		service.AppendChannelAffinityAdminInfo(c, adminInfo)
		service.AppendRequestGuardAdminInfo(c, adminInfo)
		service.AppendClientRoutingAdminInfo(c, adminInfo)
		logContent := err.MaskSensitiveErrorWithStatusCode()
		if rewritten := service.RewriteUpstreamAccountInsufficientError(err); rewritten != err {
			// 用户日志页只显示改写后的提示，上游原文仅管理员可见
			adminInfo["upstream_error"] = logContent
			logContent = rewritten.MaskSensitiveErrorWithStatusCode()
			other["error_code"] = rewritten.GetErrorCode()
			other["status_code"] = rewritten.StatusCode
		}
		other["admin_info"] = adminInfo
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		dbErr := model.RecordErrorLog(c, userId, channelId, modelName, tokenName, logContent, tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
		if dbErr != nil {
			auditEntry.SkipReason = "db_write_failed"
		} else {
			auditEntry.DbLogged = true
		}
	}

	logger.RecordErrorAudit(auditEntry)
}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if taskErr == nil {
			break
		}

		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		// 请求级排除：锁定渠道场景不排除（排除后将无渠道可选），其余场景避免重选已失败渠道
		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); !ok || lockedCh == nil {
			retryParam.AddExcludedChannel(channel.Id)
		}

		// 响应已开始写出则不再重试
		if c.Writer.Written() {
			break
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		perCallBilling := common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice
		if pricing := relayInfo.ResellerPricing; pricing != nil {
			pricing.SettlementReference = "task:" + relayInfo.PublicTaskID + ":final"
			pricing.DeferCommissionUntilTask = !perCallBilling
			if perCallBilling {
				service.SetResellerActualQuota(relayInfo, pricing.BasePreConsumedQuota, result.Quota)
			}
		}
		if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
			common.SysError("settle task billing error: " + settleErr.Error())
		}
		service.LogTaskConsumption(c, relayInfo)

		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			ModelPrice:      relayInfo.PriceData.ModelPrice,
			GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:      relayInfo.PriceData.ModelRatio,
			OtherRatios:     relayInfo.PriceData.OtherRatios(),
			OriginModelName: relayInfo.OriginModelName,
			PerCallBilling:  perCallBilling,
		}
		if pricing := relayInfo.ResellerPricing; pricing != nil {
			billingContext := task.PrivateData.BillingContext
			billingContext.ResellerId = pricing.ResellerId
			billingContext.ResellerCustomerId = pricing.CustomerId
			billingContext.ResellerCustomerBindingId = pricing.CustomerBindingId
			billingContext.ResellerMultiplierBps = pricing.MultiplierBps
			billingContext.ResellerMultiplierSource = pricing.MultiplierSource
			billingContext.BaseGroupRatio = pricing.BaseGroupRatio
			billingContext.RetailGroupRatio = pricing.RetailGroupRatio
			billingContext.BasePreConsumedQuota = pricing.BasePreConsumedQuota
			billingContext.RetailPreConsumedQuota = result.Quota
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if insertErr := task.Insert(); insertErr != nil {
			common.SysError("insert task error: " + insertErr.Error())
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	if service.IsUpstreamAccountInsufficientTaskMessage(taskErr.LocalError, taskErr.Message) {
		taskErr.StatusCode = service.UpstreamAccountInsufficientStatus
		taskErr.Code = service.UpstreamAccountInsufficientCode
		taskErr.Message = service.UpstreamAccountInsufficientMessage
	} else if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *taskdto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
