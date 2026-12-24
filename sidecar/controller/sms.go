package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/sidecar/service"
	"github.com/gin-gonic/gin"
)

const smsPasswordResetPurpose = "sr"

type SendSMSRequest struct {
	Phone       string `json:"phone" binding:"required"`
	Type        string `json:"type" binding:"required,oneof=login register auth bind rebind reset"`
	CaptchaId   string `json:"captcha_id"`
	CaptchaCode string `json:"captcha_code"`
}

func SendSMSCode(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req SendSMSRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if captchaEnabled := service.GetOption("CaptchaEnabled"); captchaEnabled == "true" {
		if req.CaptchaId == "" || req.CaptchaCode == "" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		if !service.VerifyCaptchaAuto(req.CaptchaId, req.CaptchaCode) {
			common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
			return
		}
	}

	// check user existence based on type
	phoneExists := model.IsPhoneAlreadyTaken(req.Phone)
	switch req.Type {
	case "login", "reset":
		if !phoneExists {
			common.ApiErrorI18n(c, i18n.MsgUserNotExists)
			return
		}
	case "register":
		if phoneExists {
			common.ApiErrorI18n(c, i18n.MsgUserExists)
			return
		}
	case "bind", "rebind":
		if phoneExists {
			common.ApiErrorI18n(c, i18n.MsgPhoneAlreadyBound)
			return
		}
	case "auth":
		// 一步登录/自动注册模式：若未注册且系统关闭注册，提前拦截避免白发短信
		if !phoneExists && !common.RegisterEnabled {
			common.ApiErrorI18n(c, i18n.MsgUserRegisterDisabled)
			return
		}
	}

	if !service.CheckAndAcquireSMSRateLimit(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgTooManyRequests)
		return
	}

	// generate 6-digit numeric code with purpose isolation for password reset
	purpose := common.SMSVerificationPurpose
	if req.Type == "reset" {
		purpose = smsPasswordResetPurpose
	}
	code := common.GenerateNumericVerificationCode(6)
	common.RegisterVerificationCodeWithKey(req.Phone, code, purpose)

	if err := service.SendSMS(req.Phone, code); err != nil {
		service.ReleaseSMSRateLimit(req.Phone)
		common.DeleteKey(req.Phone, purpose)
		common.SysLog("sms send failed: " + err.Error())
		common.ApiErrorI18n(c, i18n.MsgSMSSendFailed)
		return
	}

	common.ApiSuccess(c, nil)
}
