package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestVerifyCaptchaOneTimeConsumption(t *testing.T) {
	origRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = origRedisEnabled
	})

	t.Run("wrong code consumes captcha and blocks subsequent brute force", func(t *testing.T) {
		id := "test-captcha-bruteforce"
		require.NoError(t, memStore.Set(id, "1234"))

		require.False(t, VerifyCaptcha(id, "0000"))
		require.False(t, VerifyCaptcha(id, "1234"))
	})

	t.Run("valid code succeeds once and rejects replay", func(t *testing.T) {
		id := "test-captcha-replay"
		require.NoError(t, memStore.Set(id, "5678"))

		require.True(t, VerifyCaptcha(id, "5678"))
		require.False(t, VerifyCaptcha(id, "5678"))
	})

	t.Run("empty input is rejected", func(t *testing.T) {
		require.False(t, VerifyCaptcha("", "1234"))
		require.False(t, VerifyCaptcha("some-id", ""))
	})
}

func TestSMSRateLimitMemory(t *testing.T) {
	smsLimitMu.Lock()
	smsLimitStore = make(map[string]*smsPhoneLimitState)
	smsLimitMu.Unlock()

	phone := "13900139000"
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

	t.Run("enforces 60s cooldown", func(t *testing.T) {
		require.True(t, checkAndAcquireSMSRateLimitMemory(phone, base))
		require.False(t, checkAndAcquireSMSRateLimitMemory(phone, base.Add(30*time.Second)))
		require.False(t, checkAndAcquireSMSRateLimitMemory(phone, base.Add(59*time.Second)))
		require.True(t, checkAndAcquireSMSRateLimitMemory(phone, base.Add(60*time.Second)))
	})

	t.Run("release rolls back cooldown and daily count on delivery failure", func(t *testing.T) {
		failPhone := "13900139001"
		require.True(t, checkAndAcquireSMSRateLimitMemory(failPhone, base))
		require.False(t, checkAndAcquireSMSRateLimitMemory(failPhone, base.Add(5*time.Second)))

		releaseSMSRateLimitMemory(failPhone)
		require.True(t, checkAndAcquireSMSRateLimitMemory(failPhone, base.Add(5*time.Second)))
	})

	t.Run("enforces daily cap and resets after 24h window", func(t *testing.T) {
		capPhone := "13900139002"
		for i := 0; i < smsDailyMaxPerPhone; i++ {
			ts := base.Add(time.Duration(i*2) * time.Minute)
			require.True(t, checkAndAcquireSMSRateLimitMemory(capPhone, ts), "attempt %d should succeed", i+1)
		}
		// 11th attempt within 24h should be blocked even after cooldown
		require.False(t, checkAndAcquireSMSRateLimitMemory(capPhone, base.Add(2*time.Hour)))
		// After 24h+1m since first attempt, window slides and allows again
		require.True(t, checkAndAcquireSMSRateLimitMemory(capPhone, base.Add(24*time.Hour+time.Minute)))
	})
}
