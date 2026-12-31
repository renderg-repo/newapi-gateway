package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"strconv"
	"strings"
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

func TestRotateCaptchaGenerateAndVerify(t *testing.T) {
	origRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = origRedisEnabled
	})

	t.Run("generates valid 220x220 rotated jpeg and verifies within tolerance", func(t *testing.T) {
		resp, err := GenerateCaptchaByType(CaptchaTypeRotate)
		require.NoError(t, err)
		require.NotEmpty(t, resp.CaptchaId)
		require.Equal(t, CaptchaTypeRotate, resp.CaptchaType)
		require.True(t, strings.HasPrefix(resp.ImageData, "data:image/jpeg;base64,"))

		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(resp.ImageData, "data:image/jpeg;base64,"))
		require.NoError(t, err)
		img, err := jpeg.Decode(bytes.NewReader(raw))
		require.NoError(t, err)
		require.Equal(t, rotateOutputSize, img.Bounds().Dx())
		require.Equal(t, rotateOutputSize, img.Bounds().Dy())

		// 读取内存中的真实目标角度，验证在容差内可成功一次且不可重放
		stored := memStore.Get(resp.CaptchaId, false)
		require.True(t, strings.HasPrefix(stored, rotateAnswerPrefix))
		target, err := strconv.Atoi(strings.TrimPrefix(stored, rotateAnswerPrefix))
		require.NoError(t, err)
		require.GreaterOrEqual(t, target, rotateMinAngle)
		require.LessOrEqual(t, target, rotateMaxAngle)

		require.True(t, VerifyCaptcha(resp.CaptchaId, strconv.Itoa(target+rotateToleranceDeg)))
		require.False(t, VerifyCaptcha(resp.CaptchaId, strconv.Itoa(target)))
	})

	t.Run("rejects out-of-tolerance angle and consumes captcha on failure", func(t *testing.T) {
		id := "test-rotate-fail"
		require.NoError(t, memStore.Set(id, "rot:120"))

		require.False(t, VerifyCaptcha(id, "136"))
		require.False(t, VerifyCaptcha(id, "120"))
	})

	t.Run("handles circular 0/360 wrap-around boundary", func(t *testing.T) {
		id1 := "test-rotate-wrap-1"
		require.NoError(t, memStore.Set(id1, "rot:5"))
		require.True(t, VerifyCaptcha(id1, "355"))

		id2 := "test-rotate-wrap-2"
		require.NoError(t, memStore.Set(id2, "rot:352"))
		require.True(t, VerifyCaptcha(id2, "3"))

		id3 := "test-rotate-invalid"
		require.NoError(t, memStore.Set(id3, "rot:180"))
		require.False(t, VerifyCaptcha(id3, "NaN"))
	})

	t.Run("default empty type preserves legacy digit captcha", func(t *testing.T) {
		resp, err := GenerateCaptchaByType("")
		require.NoError(t, err)
		require.Equal(t, CaptchaTypeDigit, resp.CaptchaType)
		require.NotEmpty(t, resp.CaptchaId)
		require.NotEmpty(t, resp.ImageData)
	})

	t.Run("renderRotatedCaptcha rotates counter-clockwise so CSS clockwise targetAngle restores upright", func(t *testing.T) {
		// 构造上半部全白(240)、下半部全黑(20)的 320x320 测试图
		src := image.NewRGBA(image.Rect(0, 0, 320, 320))
		for y := 0; y < 320; y++ {
			val := uint8(20)
			if y < 160 {
				val = 240
			}
			for x := 0; x < 320; x++ {
				off := y*src.Stride + x*4
				src.Pix[off] = val
				src.Pix[off+1] = val
				src.Pix[off+2] = val
				src.Pix[off+3] = 255
			}
		}

		// targetAngle=90 时，输出图应逆时针旋转 90°：原图上方白色应出现在输出图左侧，原图下方黑色应出现在右侧
		dataURI, err := renderRotatedCaptcha(src, 90)
		require.NoError(t, err)
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURI, "data:image/jpeg;base64,"))
		require.NoError(t, err)
		img, err := jpeg.Decode(bytes.NewReader(raw))
		require.NoError(t, err)

		leftR, _, _, _ := img.At(30, 110).RGBA()
		rightR, _, _, _ := img.At(190, 110).RGBA()
		require.Greater(t, leftR>>8, uint32(180), "left side should be bright (rotated from top)")
		require.Less(t, rightR>>8, uint32(80), "right side should be dark (rotated from bottom)")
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
