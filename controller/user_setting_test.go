package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUserSettingTestDB(t *testing.T) {
	t.Helper()
	origDB := model.DB
	origRedis := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	model.DB = db
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = origDB
		common.RedisEnabled = origRedis
	})
}

func TestUpdateUserSettingPreservesUnrelatedSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupUserSettingTestDB(t)

	initialSetting := dto.UserSetting{
		NotifyType:                       dto.NotifyTypeWebhook,
		QuotaWarningThreshold:            100,
		WebhookUrl:                       "https://example.com/old-hook",
		WebhookSecret:                    "old-secret",
		UpstreamModelUpdateNotifyEnabled: true,
		SidebarModules:                   `{"chat":true,"video":false}`,
		BillingPreference:                "subscription_first",
		Language:                         "zh",
	}

	user := &model.User{
		Username:    "setting_user",
		Password:    "hashed",
		DisplayName: "Setting User",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
	}
	user.SetSetting(initialSetting)
	require.NoError(t, model.DB.Create(user).Error)

	r := gin.New()
	r.PUT("/api/user/setting", func(c *gin.Context) {
		c.Set("id", user.Id)
		UpdateUserSetting(c)
	})

	putSetting := func(payload map[string]any) map[string]any {
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPut, "/api/user/setting", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return resp
	}

	resp := putSetting(map[string]any{
		"notify_type":                          dto.NotifyTypeEmail,
		"quota_warning_threshold":              250.5,
		"notification_email":                   "alerts@example.com",
		"upstream_model_update_notify_enabled": false, // non-admin cannot toggle this
		"accept_unset_model_ratio_model":       true,
		"record_ip_log":                        true,
	})
	require.Equal(t, true, resp["success"])

	updatedUser, err := model.GetUserById(user.Id, true)
	require.NoError(t, err)
	got := updatedUser.GetSetting()

	// Unrelated fields must be preserved
	require.Equal(t, initialSetting.SidebarModules, got.SidebarModules)
	require.Equal(t, initialSetting.BillingPreference, got.BillingPreference)
	require.Equal(t, initialSetting.Language, got.Language)

	// Notification fields updated & old channel fields cleared
	require.Equal(t, dto.NotifyTypeEmail, got.NotifyType)
	require.Equal(t, 250.5, got.QuotaWarningThreshold)
	require.Equal(t, "alerts@example.com", got.NotificationEmail)
	require.Empty(t, got.WebhookUrl)
	require.Empty(t, got.WebhookSecret)
	require.True(t, got.AcceptUnsetRatioModel)
	require.True(t, got.RecordIpLog)

	// Non-admin cannot change UpstreamModelUpdateNotifyEnabled
	require.True(t, got.UpstreamModelUpdateNotifyEnabled)
}
