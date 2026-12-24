package service

import (
	"fmt"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// IsChannelFaultError 判断错误是否属于「渠道故障」：级联模式下触发切换 + 熔断计数。
//
// 默认视为渠道故障：网络/连接类错误、429、401、403、5xx。
// 默认不处理（原样返回用户）：400 等其余状态码。
// 白名单可扩展（extra_fault_status_codes / extra_fault_keywords），
// ignore_fault_keywords 反向排除且优先级最高；命中 capacity_detour_keywords 的
// 容量类错误也不算故障（见 IsChannelCapacityError）。
// 详见 docs/channel/cascade-failover.md
func IsChannelFaultError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	setting := operation_setting.GetCascadeSetting()

	lowerMessage := strings.ToLower(err.Error())
	if len(setting.IgnoreFaultKeywords) > 0 {
		if hit, _ := AcSearch(lowerMessage, setting.IgnoreFaultKeywords, true); hit {
			return false
		}
	}
	// 容量类错误是请求级的（渠道本身健康），由级联另行换渠道，不计故障
	if len(setting.CapacityDetourKeywords) > 0 {
		if hit, _ := AcSearch(lowerMessage, setting.CapacityDetourKeywords, true); hit {
			return false
		}
	}
	// 满槽/过载背压是受控保护信号，本次请求可平滑换渠道重试但不计渠道故障、不熔断、不清亲和
	if IsChannelBackpressureError(err) {
		return false
	}

	if types.IsChannelError(err) {
		return true
	}

	code := err.StatusCode
	switch {
	case code == 429, code == 401, code == 403:
		return true
	case code >= 500 && code <= 599:
		return true
	}

	for _, extraCode := range setting.ExtraFaultStatusCodes {
		if code == extraCode {
			return true
		}
	}
	if len(setting.ExtraFaultKeywords) > 0 {
		if hit, _ := AcSearch(lowerMessage, setting.ExtraFaultKeywords, true); hit {
			return true
		}
	}
	return false
}

// IsChannelBackpressureError 判断错误是否属于上游受控的「满槽/过载背压」信号
// （如 Kiro-RS 会话槽位硬上限返回的 HTTP 529 overloaded_error + Retry-After）。
// 此类错误允许单次请求平滑换渠道重试，但绝不触发渠道自动禁用、级联熔断或清空亲和缓存。
// 普通无上述特征的 429 不归入此类，以保持第三方上游通用限流故障语义兼容。
func IsChannelBackpressureError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if err.StatusCode == 529 {
		return true
	}
	parts := []string{strings.ToLower(err.Error())}
	switch re := err.RelayError.(type) {
	case types.OpenAIError:
		codeStr := ""
		if re.Code != nil {
			codeStr = fmt.Sprint(re.Code)
		}
		parts = append(parts, strings.ToLower(re.Type), strings.ToLower(codeStr))
	case types.ClaudeError:
		parts = append(parts, strings.ToLower(re.Type))
	}
	combined := strings.Join(parts, " ")
	for _, marker := range []string{
		"overloaded_error",
		"max active session slots",
		"slot_busy",
		"当前号池活跃会话槽位已满",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return false
}

// IsChannelCapacityError 判断错误是否属于「请求级容量不足」：上游明确报本次请求超出该渠道的
// 输入上限（如部分 Kiro 号商的 native input budget）。命中 capacity_detour_keywords 即是。
// 级联模式下本次换渠道重试，但不计故障、不熔断、不改归属。详见 docs/channel/cascade-failover.md
func IsChannelCapacityError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	keywords := operation_setting.GetCascadeSetting().CapacityDetourKeywords
	if len(keywords) == 0 {
		return false
	}
	hit, _ := AcSearch(strings.ToLower(err.Error()), keywords, true)
	return hit
}

// StreamOutcome 流式请求「表面成功」（未返回错误对象）时的健康判定结果
type StreamOutcome int

const (
	// StreamOutcomeSuccess 正常结束，计入恢复
	StreamOutcomeSuccess StreamOutcome = iota
	// StreamOutcomeNeutral 无法归因于渠道（客户端断开/内部 panic 等），不计成功也不计故障
	StreamOutcomeNeutral
	// StreamOutcomeFault 渠道故障型断流，计入熔断
	StreamOutcomeFault
)

// ClassifyStreamEnd 对未返回错误对象的（流式）请求做健康归因。
// 流已向客户端吐字后失败无法透明切换，但仍要计入熔断标记，
// 让用户重发时绕开故障渠道。详见 docs/channel/cascade-failover.md
func ClassifyStreamEnd(status *relaycommon.StreamStatus) (StreamOutcome, string) {
	if status == nil {
		// 非流式请求或未走通用扫描器的路径，维持成功语义
		return StreamOutcomeSuccess, ""
	}
	switch status.EndReason {
	case relaycommon.StreamEndReasonTimeout:
		if status.EndError != nil {
			// 首字节超时带 EndError，和「吐到一半停了」的空闲超时区分开
			return StreamOutcomeFault, "流式响应超时: " + status.EndError.Error()
		}
		return StreamOutcomeFault, "流式响应超时（上游停止发送数据）"
	case relaycommon.StreamEndReasonScannerErr:
		reason := "流读取错误"
		if status.EndError != nil {
			reason += ": " + status.EndError.Error()
		}
		return StreamOutcomeFault, reason
	case relaycommon.StreamEndReasonEOF:
		if operation_setting.GetCascadeSetting().IncompleteStreamAsFault &&
			status.TracksCompletion() && !status.HasCompletion() {
			return StreamOutcomeFault, "上游中途断流（未收到协议完成标记）"
		}
		return StreamOutcomeSuccess, ""
	case relaycommon.StreamEndReasonClientGone,
		relaycommon.StreamEndReasonPanic,
		relaycommon.StreamEndReasonPingFail:
		// 客户端断开/内部异常，无法归因于渠道
		return StreamOutcomeNeutral, ""
	}
	return StreamOutcomeSuccess, ""
}
