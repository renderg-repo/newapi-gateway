package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPhoneAuthOrRegisterAutoCreatesAndLogsIn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.VoucherCampaign{}, &model.Voucher{}, &model.VoucherSignup{}))
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })

	origSMS := common.SMSEnabled
	origReg := common.RegisterEnabled
	common.SMSEnabled = true
	common.RegisterEnabled = true
	t.Cleanup(func() {
		common.SMSEnabled = origSMS
		common.RegisterEnabled = origReg
	})

	// 启用一个新人赠券活动（覆盖 4090 自有视频模型）
	require.NoError(t, db.Create(&model.VoucherCampaign{
		ID:           1,
		Enabled:      true,
		StartsAt:     time.Now().Unix() - 3600,
		EndsAt:       0,
		NewYuan:      20,
		InviteYuan:   20,
		NewMonths:    1,
		InviteMonths: 3,
		MonthlyLimit: 10,
		BudgetYuan:   2000,
		Models:       "minimax-h3-1080p,wan-2.2-1080p",
	}).Error)

	r := gin.New()
	store := cookie.NewStore([]byte("test-secret"))
	r.Use(sessions.Sessions("session", store))
	r.POST("/api/user/auth/phone", PhoneAuthOrRegister)

	phone := "13900139001"
	postAuth := func(code string) map[string]any {
		body, _ := common.Marshal(map[string]string{"phone": phone, "code": code})
		req := httptest.NewRequest(http.MethodPost, "/api/user/auth/phone", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
		return resp
	}

	// 1. 新手机号直接一步注册登录并获赠 ¥20 代金券
	common.RegisterVerificationCodeWithKey(phone, "112233", common.SMSVerificationPurpose)
	resp1 := postAuth("112233")
	require.Equal(t, true, resp1["success"])
	data1 := resp1["data"].(map[string]any)
	require.Equal(t, true, data1["is_new_user"])

	var voucherCount int64
	require.NoError(t, db.Model(&model.Voucher{}).Count(&voucherCount).Error)
	require.Equal(t, int64(1), voucherCount)

	// 2. 已存在手机号直接登录，不重复发券
	common.RegisterVerificationCodeWithKey(phone, "445566", common.SMSVerificationPurpose)
	resp2 := postAuth("445566")
	require.Equal(t, true, resp2["success"])
	data2 := resp2["data"].(map[string]any)
	require.Equal(t, false, data2["is_new_user"])
	require.Equal(t, data1["id"], data2["id"])

	require.NoError(t, db.Model(&model.Voucher{}).Count(&voucherCount).Error)
	require.Equal(t, int64(1), voucherCount)
}
