package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestShouldRecordPerfMetricsFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newCtx := func(canceled bool) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		ctx := context.Background()
		if canceled {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			cancel()
		}
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
		return c
	}

	cases := []struct {
		name     string
		canceled bool
		err      *types.NewAPIError
		want     bool
	}{
		{"nil error", false, nil, false},
		{"client canceled context", true, types.NewErrorWithStatusCode(errors.New("boom"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway), false},
		{"wrapped context.Canceled", false, types.NewErrorWithStatusCode(context.Canceled, types.ErrorCodeDoRequestFailed, http.StatusBadGateway), false},
		{"400 invalid request", false, types.NewErrorWithStatusCode(errors.New("bad param"), types.ErrorCodeInvalidRequest, http.StatusBadRequest), false},
		{"403 access denied", false, types.NewErrorWithStatusCode(errors.New("blocked"), types.ErrorCodeAccessDenied, http.StatusForbidden), false},
		{"403 arbitrary non-channel 4xx", false, types.NewErrorWithStatusCode(errors.New("policy rejected"), types.ErrorCodeBadResponseStatusCode, http.StatusForbidden), false},
		{"404 model not found", false, types.NewErrorWithStatusCode(errors.New("missing"), types.ErrorCodeModelNotFound, http.StatusNotFound), false},
		{"413 body too large", false, types.NewErrorWithStatusCode(errors.New("too large"), types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge), false},
		{"422 unprocessable", false, types.NewErrorWithStatusCode(errors.New("unprocessable"), types.ErrorCodeBadResponseStatusCode, http.StatusUnprocessableEntity), false},
		{"429 non-channel rate limit", false, types.NewErrorWithStatusCode(errors.New("rate limited"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests), false},
		{"violation fee code", false, types.NewErrorWithStatusCode(errors.New("violation"), types.ErrorCodeViolationFeeGrokCSAM, http.StatusForbidden), false},
		{"prompt blocked", false, types.NewErrorWithStatusCode(errors.New("prompt blocked"), types.ErrorCodePromptBlocked, http.StatusBadRequest), false},
		{"sensitive words", false, types.NewErrorWithStatusCode(errors.New("sensitive"), types.ErrorCodeSensitiveWordsDetected, http.StatusBadRequest), false},
		{"insufficient quota", false, types.NewErrorWithStatusCode(errors.New("no quota"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden), false},
		{"500 internal error", false, types.NewErrorWithStatusCode(errors.New("server err"), types.ErrorCodeBadResponseStatusCode, http.StatusInternalServerError), true},
		{"502 empty completion", false, types.NewErrorWithStatusCode(errors.New("empty response"), types.ErrorCodeEmptyResponse, http.StatusBadGateway), true},
		{"503 unavailable", false, types.NewErrorWithStatusCode(errors.New("unavailable"), types.ErrorCodeBadResponseStatusCode, http.StatusServiceUnavailable), true},
		{"504 gateway timeout", false, types.NewErrorWithStatusCode(errors.New("timeout"), types.ErrorCodeDoRequestFailed, http.StatusGatewayTimeout), true},
		{"network do request failed", false, types.NewErrorWithStatusCode(errors.New("dial tcp timeout"), types.ErrorCodeDoRequestFailed, http.StatusInternalServerError), true},
		{"explicit channel fault 401", false, types.NewErrorWithStatusCode(errors.New("invalid key"), types.ErrorCodeChannelInvalidKey, http.StatusUnauthorized), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldRecordPerfMetricsFailure(newCtx(tc.canceled), tc.err)
			assert.Equal(t, tc.want, got)
		})
	}
}
