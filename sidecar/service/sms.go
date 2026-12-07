package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/aliyun/alibaba-cloud-sdk-go/services/dysmsapi"
	"github.com/go-redis/redis/v8"
)

const (
	smsCooldownDuration = 60 * time.Second
	smsDailyWindow      = 24 * time.Hour
	smsDailyMaxPerPhone = 10
	smsCooldownPrefix   = "sms:cooldown:"
	smsDailyPrefix      = "sms:daily:"
)

type smsPhoneLimitState struct {
	cooldownUntil   time.Time
	dailyTimestamps []time.Time
}

var (
	smsLimitMu    sync.Mutex
	smsLimitStore = make(map[string]*smsPhoneLimitState)

	smsAcquireRateLimitScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 1 then
	return 0
end
local count = tonumber(redis.call("GET", KEYS[2]) or "0")
if count >= tonumber(ARGV[2]) then
	return 0
end
redis.call("SET", KEYS[1], "1", "EX", tonumber(ARGV[1]))
local newCount = redis.call("INCR", KEYS[2])
if newCount == 1 then
	redis.call("EXPIRE", KEYS[2], tonumber(ARGV[3]))
end
return 1
`)

	smsReleaseRateLimitScript = redis.NewScript(`
redis.call("DEL", KEYS[1])
local count = tonumber(redis.call("GET", KEYS[2]) or "0")
if count > 1 then
	redis.call("DECR", KEYS[2])
elseif count == 1 then
	redis.call("DEL", KEYS[2])
end
return 1
`)
)

// CheckAndAcquireSMSRateLimit enforces per-phone cooldown (60s) and daily cap (10/24h).
func CheckAndAcquireSMSRateLimit(phone string) bool {
	if phone == "" {
		return false
	}

	if common.RedisEnabled && common.RDB != nil {
		res, err := smsAcquireRateLimitScript.Run(
			context.Background(),
			common.RDB,
			[]string{smsCooldownPrefix + phone, smsDailyPrefix + phone},
			int(smsCooldownDuration.Seconds()),
			smsDailyMaxPerPhone,
			int(smsDailyWindow.Seconds()),
		).Int()
		if err == nil {
			return res == 1
		}
		common.SysLog("sms rate limit redis error, fallback to memory: " + err.Error())
	}

	return checkAndAcquireSMSRateLimitMemory(phone, time.Now())
}

// ReleaseSMSRateLimit rolls back the cooldown and daily counter when SMS delivery fails.
func ReleaseSMSRateLimit(phone string) {
	if phone == "" {
		return
	}

	if common.RedisEnabled && common.RDB != nil {
		if err := smsReleaseRateLimitScript.Run(
			context.Background(),
			common.RDB,
			[]string{smsCooldownPrefix + phone, smsDailyPrefix + phone},
		).Err(); err != nil {
			common.SysLog("sms rate limit release redis error: " + err.Error())
		}
		return
	}

	releaseSMSRateLimitMemory(phone)
}

func checkAndAcquireSMSRateLimitMemory(phone string, now time.Time) bool {
	smsLimitMu.Lock()
	defer smsLimitMu.Unlock()

	state, ok := smsLimitStore[phone]
	if !ok {
		state = &smsPhoneLimitState{}
		smsLimitStore[phone] = state
	}

	if now.Before(state.cooldownUntil) {
		return false
	}

	cutoff := now.Add(-smsDailyWindow)
	valid := state.dailyTimestamps[:0]
	for _, ts := range state.dailyTimestamps {
		if ts.After(cutoff) {
			valid = append(valid, ts)
		}
	}
	state.dailyTimestamps = valid

	if len(state.dailyTimestamps) >= smsDailyMaxPerPhone {
		return false
	}

	state.cooldownUntil = now.Add(smsCooldownDuration)
	state.dailyTimestamps = append(state.dailyTimestamps, now)
	return true
}

func releaseSMSRateLimitMemory(phone string) {
	smsLimitMu.Lock()
	defer smsLimitMu.Unlock()

	state, ok := smsLimitStore[phone]
	if !ok {
		return
	}
	state.cooldownUntil = time.Time{}
	if len(state.dailyTimestamps) > 0 {
		state.dailyTimestamps = state.dailyTimestamps[:len(state.dailyTimestamps)-1]
	}
}

type SMSProvider interface {
	Send(phone string, code string) error
}

func getProvider() SMSProvider {
	if !common.SMSEnabled {
		return nil
	}
	switch common.SMSProvider {
	case "aliyun":
		return &AliyunSMSProvider{}
	case "tencent":
		return &TencentSMSProvider{}
	case "twilio":
		return &TwilioSMSProvider{}
	default:
		return nil
	}
}

func SendSMS(phone string, code string) error {
	p := getProvider()
	if p == nil {
		return errors.New("sms provider not configured")
	}
	return p.Send(phone, code)
}

type smsOptionSnapshot struct {
	accessKeyId  string
	accessSecret string
	signName     string
	templateCode string
	templateVar  string
}

// GetOption safely reads a single key from common.OptionMap under RLock.
func GetOption(key string) string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	if common.OptionMap == nil {
		return ""
	}
	return common.OptionMap[key]
}

// getSMSOptionSnapshot atomically reads all SMS provider options under a single RLock.
func getSMSOptionSnapshot() smsOptionSnapshot {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	if common.OptionMap == nil {
		return smsOptionSnapshot{}
	}
	return smsOptionSnapshot{
		accessKeyId:  common.OptionMap["SmsAccessKeyId"],
		accessSecret: common.OptionMap["SmsAccessKeySecret"],
		signName:     common.OptionMap["SmsSignName"],
		templateCode: common.OptionMap["SmsTemplateCode"],
		templateVar:  common.OptionMap["SmsTemplateVar"],
	}
}

// AliyunSMSProvider implements SMSProvider for Alibaba Cloud SMS.
type AliyunSMSProvider struct{}

func (a *AliyunSMSProvider) Send(phone string, code string) error {
	cfg := getSMSOptionSnapshot()
	if cfg.accessKeyId == "" || cfg.accessSecret == "" || cfg.signName == "" || cfg.templateCode == "" {
		return errors.New("aliyun sms config incomplete")
	}

	client, err := dysmsapi.NewClientWithAccessKey("cn-hangzhou", cfg.accessKeyId, cfg.accessSecret)
	if err != nil {
		return fmt.Errorf("aliyun sms client init failed: %w", err)
	}

	request := dysmsapi.CreateSendSmsRequest()
	request.Scheme = "https"
	request.PhoneNumbers = phone
	request.SignName = cfg.signName
	request.TemplateCode = cfg.templateCode

	templateVar := cfg.templateVar
	if templateVar == "" {
		templateVar = "code"
	}
	request.TemplateParam = fmt.Sprintf(`{"%s":"%s"}`, templateVar, code)

	response, err := client.SendSms(request)
	if err != nil {
		return fmt.Errorf("aliyun sms send failed: %w", err)
	}
	if response.Code != "OK" {
		return fmt.Errorf("aliyun sms send error: %s - %s", response.Code, response.Message)
	}

	common.SysLog(fmt.Sprintf("[AliyunSMS] send code %s to %s success, requestId=%s", code, phone, response.RequestId))
	return nil
}

// TencentSMSProvider implements SMSProvider for Tencent Cloud SMS.
type TencentSMSProvider struct{}

func (t *TencentSMSProvider) Send(phone string, code string) error {
	cfg := getSMSOptionSnapshot()
	if cfg.accessKeyId == "" || cfg.accessSecret == "" || cfg.signName == "" || cfg.templateCode == "" {
		return errors.New("tencent sms config incomplete")
	}

	// TODO: integrate Tencent Cloud SMS SDK (github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/sms)
	common.SysLog(fmt.Sprintf("[TencentSMS] send code %s to %s (sign=%s, template=%s)", code, phone, cfg.signName, cfg.templateCode))
	return nil
}

// TwilioSMSProvider implements SMSProvider for Twilio.
type TwilioSMSProvider struct{}

func (t *TwilioSMSProvider) Send(phone string, code string) error {
	cfg := getSMSOptionSnapshot()
	if cfg.accessKeyId == "" || cfg.accessSecret == "" {
		return errors.New("twilio config incomplete")
	}

	// TODO: integrate Twilio SDK (github.com/twilio/twilio-go)
	common.SysLog(fmt.Sprintf("[TwilioSMS] send code %s to %s", code, phone))
	return nil
}
