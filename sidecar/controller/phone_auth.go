package controller

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	usernameRegex = regexp.MustCompile(`^[a-zA-Z0-9_]{3,20}$`)
	phoneRegex    = regexp.MustCompile(`^1[3-9]\d{9}$`)
)

func validateUsername(username string) bool {
	return usernameRegex.MatchString(username)
}

func validatePhone(phone string) bool {
	return phoneRegex.MatchString(phone)
}

type PhoneLoginRequest struct {
	Phone string `json:"phone" binding:"required"`
	Code  string `json:"code" binding:"required"`
}

type PhoneRegisterRequest struct {
	Phone    string `json:"phone" binding:"required"`
	Code     string `json:"code" binding:"required"`
	Username string `json:"username"`
	Password string `json:"password"`
	AffCode  string `json:"aff_code"`
}

type PhoneAuthRequest struct {
	Phone   string `json:"phone" binding:"required"`
	Code    string `json:"code" binding:"required"`
	AffCode string `json:"aff_code"`
}

type PhoneBindRequest struct {
	Phone string `json:"phone" binding:"required"`
	Code  string `json:"code" binding:"required"`
}

type PhoneResetPasswordRequest struct {
	Phone    string `json:"phone" binding:"required"`
	Code     string `json:"code" binding:"required"`
	Password string `json:"password" binding:"required,min=8"`
}

func setupLogin(user *model.User, c *gin.Context) {
	setupLoginWithExtra(user, c, nil)
}

func setupLoginWithExtra(user *model.User, c *gin.Context, extra map[string]any) {
	session := sessions.Default(c)
	session.Set("id", user.Id)
	session.Set("username", user.Username)
	session.Set("role", user.Role)
	session.Set("status", user.Status)
	session.Set("group", user.Group)
	err := session.Save()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserSessionSaveFailed)
		return
	}
	data := map[string]any{
		"id":           user.Id,
		"username":     user.Username,
		"display_name": user.DisplayName,
		"role":         user.Role,
		"status":       user.Status,
		"group":        user.Group,
	}
	for k, v := range extra {
		data[k] = v
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "",
		"success": true,
		"data":    data,
	})
}

func CheckUsername(c *gin.Context) {
	username := c.Query("username")
	if username == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if !validateUsername(username) {
		common.ApiErrorI18n(c, i18n.MsgUserInvalidUsernameFormat)
		return
	}
	exists, _ := model.CheckUserExistOrDeleted(username, "")
	common.ApiSuccess(c, gin.H{
		"exists": exists,
	})
}

func PhoneLogin(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req PhoneLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if !common.VerifyCodeWithKey(req.Phone, req.Code, common.SMSVerificationPurpose) {
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
		return
	}
	common.DeleteKey(req.Phone, common.SMSVerificationPurpose)

	user := model.User{Phone: req.Phone}
	if err := user.FillUserByPhone(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorI18n(c, i18n.MsgUserNotExists)
			return
		}
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}

	if user.Status != common.UserStatusEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserAccountDisabled)
		return
	}

	setupLogin(&user, c)
}

func PhoneRegister(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if !common.RegisterEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserRegisterDisabled)
		return
	}

	var req PhoneRegisterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if !common.VerifyCodeWithKey(req.Phone, req.Code, common.SMSVerificationPurpose) {
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
		return
	}
	common.DeleteKey(req.Phone, common.SMSVerificationPurpose)

	if model.IsPhoneAlreadyTaken(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgUserExists)
		return
	}

	username := req.Username
	if username == "" {
		username = req.Phone
	} else if !validateUsername(username) {
		common.ApiErrorI18n(c, i18n.MsgUserInvalidUsernameFormat)
		return
	}
	exist, _ := model.CheckUserExistOrDeleted(username, "")
	if exist {
		common.ApiErrorI18n(c, i18n.MsgUserExists)
		return
	}

	password := req.Password
	if password == "" {
		password = common.GetRandomString(16)
	}

	inviterId, _ := model.GetUserIdByAffCode(req.AffCode)

	user := model.User{
		Username:    username,
		Password:    password,
		DisplayName: username,
		Phone:       req.Phone,
		Role:        common.RoleCommonUser,
		InviterId:   inviterId,
	}

	if err := user.RegisterVerifiedPhone(); err != nil {
		common.ApiError(c, err)
		return
	}

	// re-fetch user to get generated fields
	if err := user.FillUserByPhone(); err != nil {
		common.ApiError(c, err)
		return
	}

	setupLogin(&user, c)
}

// PhoneAuthOrRegister 手机号验证码一步登录或自动免密注册（新用户自动触发营销代金券发放）。
func PhoneAuthOrRegister(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req PhoneAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if !common.VerifyCodeWithKey(req.Phone, req.Code, common.SMSVerificationPurpose) {
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
		return
	}
	common.DeleteKey(req.Phone, common.SMSVerificationPurpose)

	existing := model.User{Phone: req.Phone}
	err := existing.FillUserByPhone()
	if err == nil {
		if existing.Status != common.UserStatusEnabled {
			common.ApiErrorI18n(c, i18n.MsgUserAccountDisabled)
			return
		}
		setupLoginWithExtra(&existing, c, map[string]any{"is_new_user": false})
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}

	if !common.RegisterEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserRegisterDisabled)
		return
	}

	username := req.Phone
	if exist, _ := model.CheckUserExistOrDeleted(username, ""); exist {
		username = "u" + req.Phone[len(req.Phone)-6:] + "_" + common.GetRandomString(4)
	}
	inviterId, _ := model.GetUserIdByAffCode(req.AffCode)
	newUser := model.User{
		Username:    username,
		Password:    common.GetRandomString(16),
		DisplayName: req.Phone,
		Phone:       req.Phone,
		Role:        common.RoleCommonUser,
		InviterId:   inviterId,
	}
	if err := newUser.RegisterVerifiedPhone(); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := newUser.FillUserByPhone(); err != nil {
		common.ApiError(c, err)
		return
	}
	setupLoginWithExtra(&newUser, c, map[string]any{"is_new_user": true})
}

func PhoneBind(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req PhoneBindRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if !common.VerifyCodeWithKey(req.Phone, req.Code, common.SMSVerificationPurpose) {
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
		return
	}
	common.DeleteKey(req.Phone, common.SMSVerificationPurpose)

	if model.IsPhoneAlreadyTaken(req.Phone) {
		common.SysLog(fmt.Sprintf("phone bind failed: phone %s already taken by another user", req.Phone))
		common.ApiErrorI18n(c, i18n.MsgPhoneAlreadyBound)
		return
	}

	userId := c.GetInt("id")
	if err := model.DB.Model(&model.User{}).Where("id = ?", userId).Update("phone", req.Phone).Error; err != nil {
		common.SysLog(fmt.Sprintf("phone bind db error for user %d: %v", userId, err))
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}

	common.ApiSuccess(c, nil)
}

func PhoneRebind(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req PhoneBindRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if !common.VerifyCodeWithKey(req.Phone, req.Code, common.SMSVerificationPurpose) {
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
		return
	}
	common.DeleteKey(req.Phone, common.SMSVerificationPurpose)

	if model.IsPhoneAlreadyTaken(req.Phone) {
		common.SysLog(fmt.Sprintf("phone rebind failed: phone %s already taken by another user", req.Phone))
		common.ApiErrorI18n(c, i18n.MsgPhoneAlreadyBound)
		return
	}

	userId := c.GetInt("id")
	if err := model.DB.Model(&model.User{}).Where("id = ?", userId).Update("phone", req.Phone).Error; err != nil {
		common.SysLog(fmt.Sprintf("phone rebind db error for user %d: %v", userId, err))
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}

	common.ApiSuccess(c, nil)
}

func PhoneResetPassword(c *gin.Context) {
	if !common.SMSEnabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req PhoneResetPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !validatePhone(req.Phone) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if !common.VerifyCodeWithKey(req.Phone, req.Code, smsPasswordResetPurpose) {
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
		return
	}
	common.DeleteKey(req.Phone, smsPasswordResetPurpose)

	user := model.User{Phone: req.Phone}
	if err := user.FillUserByPhone(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorI18n(c, i18n.MsgUserNotExists)
			return
		}
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}

	if user.Status != common.UserStatusEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserAccountDisabled)
		return
	}

	hashedPassword, err := common.Password2Hash(req.Password)
	if err != nil {
		common.SysLog(fmt.Sprintf("phone reset password hash error for user %d: %v", user.Id, err))
		common.ApiErrorI18n(c, i18n.MsgOperationFailed)
		return
	}

	if err := model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("password", hashedPassword).Error; err != nil {
		common.SysLog(fmt.Sprintf("phone reset password db error for user %d: %v", user.Id, err))
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}

	common.ApiSuccess(c, nil)
}
