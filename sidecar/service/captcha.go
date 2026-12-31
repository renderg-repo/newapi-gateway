package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/mojocn/base64Captcha"
)

const (
	// CaptchaRedisPrefix Redis 中验证码 key 的前缀
	CaptchaRedisPrefix = "captcha:"
	// CaptchaExpiration 验证码有效期
	CaptchaExpiration = 5 * time.Minute
)

var (
	memStore             = base64Captcha.DefaultMemStore
	redisGetAndDelScript = redis.NewScript(`
local v = redis.call("GET", KEYS[1])
if v then
	redis.call("DEL", KEYS[1])
end
return v
`)
)

type CaptchaResponse struct {
	CaptchaId   string `json:"captcha_id"`
	CaptchaType string `json:"captcha_type,omitempty"`
	ImageData   string `json:"image_data"`
}

func captchaAnswerEqual(expected, actual string) bool {
	if strings.HasPrefix(expected, rotateAnswerPrefix) {
		return verifyRotateAnswer(expected, actual)
	}
	if len(expected) == 0 || len(expected) != len(actual) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

func GenerateCaptcha() (*CaptchaResponse, error) {
	// 创建数字验证码驱动
	driver := base64Captcha.NewDriverDigit(80, 240, 4, 0.7, 80)
	c := base64Captcha.NewCaptcha(driver, memStore)

	id, b64s, answer, err := c.Generate()
	if err != nil {
		return nil, err
	}

	// 如果 Redis 启用，也在 Redis 中存一份
	if common.RedisEnabled && common.RDB != nil {
		key := CaptchaRedisPrefix + id
		_ = common.RedisSet(key, answer, CaptchaExpiration)
	}

	return &CaptchaResponse{
		CaptchaId:   id,
		CaptchaType: CaptchaTypeDigit,
		ImageData:   b64s,
	}, nil
}

func VerifyCaptcha(captchaId, captchaCode string) bool {
	if captchaId == "" || captchaCode == "" {
		return false
	}

	// 无论命中与否都消费本地内存中的副本，避免重复校验或跨介质重放
	memAnswer := memStore.Get(captchaId, true)

	// Redis 模式下通过 Lua 原子读取并立即删除，确保无论对错每个 captchaId 仅允许校验一次
	if common.RedisEnabled && common.RDB != nil {
		key := CaptchaRedisPrefix + captchaId
		storedAnswer, err := redisGetAndDelScript.Run(context.Background(), common.RDB, []string{key}).Result()
		if err == nil {
			if answerStr, ok := storedAnswer.(string); ok {
				return captchaAnswerEqual(answerStr, captchaCode)
			}
			return false
		}
		if errors.Is(err, redis.Nil) {
			return false
		}
		// 仅在 Redis 发生连接/执行异常时降级到本机内存副本
		return captchaAnswerEqual(memAnswer, captchaCode)
	}

	return captchaAnswerEqual(memAnswer, captchaCode)
}

func GenerateCaptchaAuto() (*CaptchaResponse, error) {
	return GenerateCaptcha()
}

// GenerateCaptchaByType 根据类型生成验证码，支持 "rotate"（旋转对齐）与默认数字验证码
func GenerateCaptchaByType(captchaType string) (*CaptchaResponse, error) {
	switch strings.ToLower(strings.TrimSpace(captchaType)) {
	case CaptchaTypeRotate:
		return GenerateRotateCaptcha()
	default:
		return GenerateCaptcha()
	}
}

func VerifyCaptchaAuto(captchaId, captchaCode string) bool {
	return VerifyCaptcha(captchaId, captchaCode)
}
