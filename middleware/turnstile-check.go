package middleware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// 人机验证中间件。开关是 TurnstileCheckEnabled，服务商由 CaptchaProvider 决定：
//   - turnstile：Cloudflare Turnstile
//   - cap：自托管 capd（https://github.com/tiagozip/cap），国内网络下比 Turnstile 稳
//
// 前端都把 token 放在 ?turnstile= 里，两种服务商共用。
//
// token 一律只用一次：每次敏感操作都要新 token。
// 只有发邮箱验证码在已登录时免验（个人中心绑定邮箱不带 token，登录时已经过了人机验证）。

const (
	CaptchaProviderTurnstile = "turnstile"
	CaptchaProviderCap       = "cap"

	turnstileSiteverifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	captchaVerifyTimeout   = 8 * time.Second
	captchaMaxTokenLength  = 4096
)

var errCaptchaUnavailable = errors.New("captcha verify service unavailable")

var captchaHTTPClient = &http.Client{Timeout: captchaVerifyTimeout}

type captchaCheckOptions struct {
	// 核验服务连不上时放行（只用于登录：服务挂了不能让所有人都登不上，登录另有限流和失败锁定）
	failOpen bool
	// 已登录（请求带有效的控制台凭证）时跳过
	skipWhenLoggedIn bool
}

// TurnstileCheck 每次请求都要一个新的人机验证 token，核验服务连不上时拒绝。
func TurnstileCheck() gin.HandlerFunc {
	return captchaCheck(captchaCheckOptions{})
}

// TurnstileCheckFailOpen 同 TurnstileCheck，但核验服务连不上时放行。只给登录用。
func TurnstileCheckFailOpen() gin.HandlerFunc {
	return captchaCheck(captchaCheckOptions{failOpen: true})
}

// TurnstileCheckSkipLoggedIn 同 TurnstileCheck，但已登录用户跳过。只给发邮箱验证码用。
func TurnstileCheckSkipLoggedIn() gin.HandlerFunc {
	return captchaCheck(captchaCheckOptions{skipWhenLoggedIn: true})
}

func captchaCheck(opts captchaCheckOptions) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.TurnstileCheckEnabled {
			c.Next()
			return
		}
		if opts.skipWhenLoggedIn {
			// 带着有效的控制台凭证（登录会话或个人访问令牌）且账号正常时免验
			user, _, kind, err := classifyDashboardCredential(c)
			if err == nil && kind != dashboardCredentialUnmatched && user != nil && user.Status == common.UserStatusEnabled {
				c.Next()
				return
			}
		}
		token := strings.TrimSpace(c.Query("turnstile"))
		if token == "" {
			abortCaptcha(c, "人机验证未完成（Turnstile token 为空），请稍候重试")
			return
		}
		if len(token) > captchaMaxTokenLength {
			abortCaptcha(c, "人机验证失败（Turnstile 校验失败），请刷新重试")
			return
		}
		ok, err := verifyCaptchaToken(c.Request.Context(), token, c.ClientIP())
		if err != nil {
			common.SysLog(fmt.Sprintf("human check (%s) unavailable on %s: %v", currentCaptchaProvider(), c.FullPath(), err))
			if opts.failOpen {
				c.Next()
				return
			}
			abortCaptcha(c, "人机验证服务暂时不可用，请稍后再试")
			return
		}
		if !ok {
			abortCaptcha(c, "人机验证失败（Turnstile 校验失败），请刷新重试")
			return
		}
		c.Next()
	}
}

// 前端靠错误信息里的「Turnstile」/「人机验证」判断要不要弹出验证（签到），改文案时两个词至少留一个
func abortCaptcha(c *gin.Context, message string) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": message,
	})
	c.Abort()
}

func currentCaptchaProvider() string {
	if common.CaptchaProvider == CaptchaProviderCap {
		return CaptchaProviderCap
	}
	return CaptchaProviderTurnstile
}

// verifyCaptchaToken 返回 (通过与否, 核验服务不可用的错误)。
// err != nil 表示没拿到结论（网络错误、5xx、返回不是 JSON），由调用方决定放行还是拒绝。
func verifyCaptchaToken(ctx context.Context, token, remoteIP string) (bool, error) {
	if currentCaptchaProvider() == CaptchaProviderCap {
		return verifyCap(ctx, token)
	}
	return verifyTurnstile(ctx, token, remoteIP)
}

type captchaVerifyResponse struct {
	Success    bool     `json:"success"`
	Error      string   `json:"error"`
	ErrorCodes []string `json:"error-codes"`
}

func verifyTurnstile(ctx context.Context, token, remoteIP string) (bool, error) {
	form := url.Values{
		"secret":   {common.TurnstileSecretKey},
		"response": {token},
	}
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, turnstileSiteverifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := doCaptchaVerify(req)
	if err != nil {
		return false, err
	}
	if !res.Success {
		for _, code := range res.ErrorCodes {
			// 这几个是我们自己配置的问题或 Cloudflare 的问题，不是用户的问题
			if code == "missing-input-secret" || code == "invalid-input-secret" || code == "internal-error" {
				return false, fmt.Errorf("%w: %s", errCaptchaUnavailable, code)
			}
		}
	}
	return res.Success, nil
}

// CapSiteverifyURL capd 的核验地址：<CapEndpoint>/<CapSiteKey>/siteverify
func CapSiteverifyURL() string {
	return capWidgetEndpoint() + "siteverify"
}

// capWidgetEndpoint 组件用的 data-cap-api-endpoint：<CapEndpoint>/<CapSiteKey>/
func capWidgetEndpoint() string {
	return strings.TrimRight(strings.TrimSpace(common.CapEndpoint), "/") + "/" + strings.TrimSpace(common.CapSiteKey) + "/"
}

func verifyCap(ctx context.Context, token string) (bool, error) {
	if strings.TrimSpace(common.CapEndpoint) == "" || strings.TrimSpace(common.CapSiteKey) == "" || common.CapSecretKey == "" {
		return false, fmt.Errorf("%w: cap endpoint / site key / secret not configured", errCaptchaUnavailable)
	}
	body, err := common.Marshal(map[string]string{
		"secret":   common.CapSecretKey,
		"response": token,
	})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, CapSiteverifyURL(), bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := doCaptchaVerify(req)
	if err != nil {
		return false, err
	}
	if !res.Success && res.Error != "" {
		common.SysLog("cap siteverify rejected: " + res.Error)
	}
	return res.Success, nil
}

func doCaptchaVerify(req *http.Request) (*captchaVerifyResponse, error) {
	resp, err := captchaHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errCaptchaUnavailable, err)
	}
	defer resp.Body.Close()
	// capd 对无效 token 回 4xx + {success:false}，这是正常的「不通过」；5xx 才算服务不可用
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: http %d", errCaptchaUnavailable, resp.StatusCode)
	}
	var res captchaVerifyResponse
	if err := common.DecodeJson(resp.Body, &res); err != nil {
		return nil, fmt.Errorf("%w: decode http %d: %v", errCaptchaUnavailable, resp.StatusCode, err)
	}
	return &res, nil
}

// CaptchaPublicSiteKey /api/status 里下发给前端的 site key（按当前服务商）
func CaptchaPublicSiteKey() string {
	if currentCaptchaProvider() == CaptchaProviderCap {
		return strings.TrimSpace(common.CapSiteKey)
	}
	return common.TurnstileSiteKey
}

// CaptchaPublicCapEndpoint /api/status 里下发给前端的 capd 组件地址；服务商不是 cap 时为空
func CaptchaPublicCapEndpoint() string {
	if currentCaptchaProvider() != CaptchaProviderCap {
		return ""
	}
	return capWidgetEndpoint()
}
