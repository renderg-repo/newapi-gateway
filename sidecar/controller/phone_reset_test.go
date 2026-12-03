package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPhoneResetTestDB(t *testing.T) {
	t.Helper()
	origDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	model.DB = db
	t.Cleanup(func() {
		model.DB = origDB
	})
}

func TestPhoneResetPassword(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupPhoneResetTestDB(t)

	origSMSEnabled := common.SMSEnabled
	common.SMSEnabled = true
	t.Cleanup(func() {
		common.SMSEnabled = origSMSEnabled
	})

	phone := "13800138000"
	oldHash, err := common.Password2Hash("oldpassword123")
	require.NoError(t, err)

	user := &model.User{
		Username:    phone,
		Password:    oldHash,
		DisplayName: phone,
		Phone:       phone,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
	}
	require.NoError(t, model.DB.Create(user).Error)

	r := gin.New()
	r.POST("/api/user/reset/phone", PhoneResetPassword)

	postReset := func(payload map[string]string) map[string]any {
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/user/reset/phone", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return resp
	}

	t.Run("rejects short password", func(t *testing.T) {
		common.RegisterVerificationCodeWithKey(phone, "123456", smsPasswordResetPurpose)
		defer common.DeleteKey(phone, smsPasswordResetPurpose)

		resp := postReset(map[string]string{
			"phone":    phone,
			"code":     "123456",
			"password": "short",
		})
		require.Equal(t, false, resp["success"])
	})

	t.Run("rejects login sms purpose code", func(t *testing.T) {
		common.RegisterVerificationCodeWithKey(phone, "654321", common.SMSVerificationPurpose)
		defer common.DeleteKey(phone, common.SMSVerificationPurpose)

		resp := postReset(map[string]string{
			"phone":    phone,
			"code":     "654321",
			"password": "newpassword123",
		})
		require.Equal(t, false, resp["success"])
	})

	t.Run("resets password and consumes reset code", func(t *testing.T) {
		common.RegisterVerificationCodeWithKey(phone, "888999", smsPasswordResetPurpose)

		resp := postReset(map[string]string{
			"phone":    phone,
			"code":     "888999",
			"password": "newpassword123",
		})
		require.Equal(t, true, resp["success"])

		// Verify password updated in DB
		var updated model.User
		require.NoError(t, model.DB.First(&updated, user.Id).Error)
		require.True(t, common.ValidatePasswordAndHash("newpassword123", updated.Password))
		require.False(t, common.ValidatePasswordAndHash("oldpassword123", updated.Password))

		// Verify code cannot be reused
		respAgain := postReset(map[string]string{
			"phone":    phone,
			"code":     "888999",
			"password": "anotherpassword123",
		})
		require.Equal(t, false, respAgain["success"])
	})
}
