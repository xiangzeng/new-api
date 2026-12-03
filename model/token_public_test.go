package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
)

func TestTokenEffectiveStatus(t *testing.T) {
	today := tokenQuotaDay(time.Now())
	past := common.GetTimestamp() - 60
	cases := []struct {
		name  string
		token Token
		want  string
	}{
		{name: "usable", token: Token{Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 10}, want: TokenEffectiveEnabled},
		{name: "disabled", token: Token{Status: common.TokenStatusDisabled, ExpiredTime: -1, RemainQuota: 10}, want: TokenEffectiveDisabled},
		{name: "expired but status not written back", token: Token{Status: common.TokenStatusEnabled, ExpiredTime: past, RemainQuota: 10}, want: TokenEffectiveExpired},
		{name: "drained but status not written back", token: Token{Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 0}, want: TokenEffectiveExhausted},
		{name: "unlimited ignores remain", token: Token{Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}, want: TokenEffectiveEnabled},
		{name: "daily limit reached", token: Token{Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 10, DailyQuotaLimit: 5, DailyUsedQuota: 5, DailyQuotaDay: today}, want: TokenEffectiveDailyExhausted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.token.EffectiveStatus())
		})
	}
}
