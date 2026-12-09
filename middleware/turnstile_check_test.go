package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// fakeCapd 模拟 capd 的 /<siteKey>/siteverify：token "good" 通过，"down" 回 503，其他回 400 不通过。
// 返回调用次数指针，便于断言有没有真的去核验。
func fakeCapd(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/site123/siteverify", r.URL.Path)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, _ := io.ReadAll(r.Body)
		var req map[string]string
		require.NoError(t, common.Unmarshal(body, &req))
		require.Equal(t, "secret456", req["secret"])
		w.Header().Set("Content-Type", "application/json")
		switch req["response"] {
		case "good":
			_, _ = w.Write([]byte(`{"success":true}`))
		case "down":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"success":false,"error":"Invalid token"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func withCapConfig(t *testing.T, endpoint string) {
	t.Helper()
	prev := []any{common.TurnstileCheckEnabled, common.CaptchaProvider, common.CapEndpoint, common.CapSiteKey, common.CapSecretKey}
	common.TurnstileCheckEnabled = true
	common.CaptchaProvider = CaptchaProviderCap
	common.CapEndpoint = endpoint + "/" // 带不带结尾斜杠都要能拼对
	common.CapSiteKey = "site123"
	common.CapSecretKey = "secret456"
	t.Cleanup(func() {
		common.TurnstileCheckEnabled = prev[0].(bool)
		common.CaptchaProvider = prev[1].(string)
		common.CapEndpoint = prev[2].(string)
		common.CapSiteKey = prev[3].(string)
		common.CapSecretKey = prev[4].(string)
	})
}

func newCaptchaRouter(handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/protected", handler, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "passed"})
	})
	return r
}

// doGet 发 GET；bearer 非空时带上控制台凭证（个人访问令牌）
func doGet(r *gin.Engine, path string, bearer ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, b := range bearer {
		req.Header.Set("Authorization", "Bearer "+b)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func passed(w *httptest.ResponseRecorder) bool {
	return strings.Contains(w.Body.String(), `"passed"`)
}

func TestCaptchaCheckCap(t *testing.T) {
	srv, calls := fakeCapd(t)
	withCapConfig(t, srv.URL)
	r := newCaptchaRouter(TurnstileCheck())

	require.True(t, passed(doGet(r, "/protected?turnstile=good")))

	w := doGet(r, "/protected?turnstile=bad")
	require.False(t, passed(w))
	require.Contains(t, w.Body.String(), "Turnstile", "签到前端靠这个词判断要不要弹出验证")

	w = doGet(r, "/protected")
	require.False(t, passed(w))
	require.Contains(t, w.Body.String(), "Turnstile")
	require.Equal(t, 2, *calls, "空 token 不应去核验")

	w = doGet(r, "/protected?turnstile=down")
	require.False(t, passed(w), "默认核验服务不可用时拒绝")
	require.Contains(t, w.Body.String(), "暂时不可用")
}

func TestCaptchaCheckFailOpen(t *testing.T) {
	srv, _ := fakeCapd(t)
	withCapConfig(t, srv.URL)
	r := newCaptchaRouter(TurnstileCheckFailOpen())

	require.True(t, passed(doGet(r, "/protected?turnstile=down")), "登录：核验服务不可用时放行")
	require.False(t, passed(doGet(r, "/protected?turnstile=bad")), "登录：token 不对仍然拒绝")
	require.False(t, passed(doGet(r, "/protected")), "登录：没有 token 仍然拒绝")

	srv.Close()
	require.True(t, passed(doGet(r, "/protected?turnstile=good")), "登录：连不上核验服务时放行")
}

func TestCaptchaCheckLoggedInStillNeedsToken(t *testing.T) {
	srv, _ := fakeCapd(t)
	withCapConfig(t, srv.URL)
	setupDashboardAuthMiddlewareTest(t)
	createMiddlewarePATUser(t, "captcha-user", "captcha-user-pat")
	r := newCaptchaRouter(TurnstileCheck())

	// 已登录也不能跳过（登录、注册、重置密码、签到），token 用过一次后同一个请求方不带 token 也过不了
	require.True(t, passed(doGet(r, "/protected?turnstile=good", "captcha-user-pat")))
	require.False(t, passed(doGet(r, "/protected", "captcha-user-pat")))
}

func TestCaptchaCheckSkipLoggedIn(t *testing.T) {
	srv, calls := fakeCapd(t)
	withCapConfig(t, srv.URL)
	setupDashboardAuthMiddlewareTest(t)
	createMiddlewarePATUser(t, "captcha-binder", "captcha-binder-pat")
	banned := createMiddlewarePATUser(t, "captcha-banned", "captcha-banned-pat")
	require.NoError(t, model.DB.Model(banned).Update("status", common.UserStatusDisabled).Error)
	r := newCaptchaRouter(TurnstileCheckSkipLoggedIn())

	require.False(t, passed(doGet(r, "/protected")), "未登录发邮箱验证码要 token")
	require.False(t, passed(doGet(r, "/protected", "not-a-real-token")), "无效凭证不能免验")
	require.False(t, passed(doGet(r, "/protected", "captcha-banned-pat")), "停用账号不能免验")
	require.True(t, passed(doGet(r, "/protected", "captcha-binder-pat")), "已登录绑定邮箱免验")
	require.Equal(t, 0, *calls)
}

func TestCaptchaCheckDisabled(t *testing.T) {
	srv, calls := fakeCapd(t)
	withCapConfig(t, srv.URL)
	common.TurnstileCheckEnabled = false
	r := newCaptchaRouter(TurnstileCheck())
	require.True(t, passed(doGet(r, "/protected")))
	require.Equal(t, 0, *calls)
}

func TestCaptchaPublicFields(t *testing.T) {
	withCapConfig(t, "https://example.com/cap")
	require.Equal(t, "site123", CaptchaPublicSiteKey())
	require.Equal(t, "https://example.com/cap/site123/", CaptchaPublicCapEndpoint())
	require.Equal(t, "https://example.com/cap/site123/siteverify", CapSiteverifyURL())

	common.CaptchaProvider = CaptchaProviderTurnstile
	prev := common.TurnstileSiteKey
	common.TurnstileSiteKey = "0xTURN"
	t.Cleanup(func() { common.TurnstileSiteKey = prev })
	require.Equal(t, "0xTURN", CaptchaPublicSiteKey())
	require.Equal(t, "", CaptchaPublicCapEndpoint())
}
