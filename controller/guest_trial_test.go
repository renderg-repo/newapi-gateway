package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupGuestTrialTestDB(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.GuestTrialTask{},
		&model.Task{},
		&model.User{},
		&model.VoucherCampaign{},
		&model.Voucher{},
		&model.VoucherSignup{},
	))
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
	})
}

func TestGuestTrialQuotaAndFailureRefund(t *testing.T) {
	setupGuestTrialTestDB(t)

	r := gin.New()
	r.GET("/api/guest/quota", GetGuestQuota)
	r.POST("/api/guest/videos", CreateGuestVideo)
	r.GET("/api/guest/videos/:task_id", GetGuestVideo)
	r.POST("/api/guest/feedback", SubmitGuestFeedback)

	// 1. 首次访问签发 guest_vid Cookie，初始 3/3 次
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/api/guest/quota", nil)
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code)

	var guestCookie *http.Cookie
	for _, ck := range w1.Result().Cookies() {
		if ck.Name == GuestTrialCookieName {
			guestCookie = ck
			break
		}
	}
	require.NotNil(t, guestCookie)
	require.True(t, guestCookie.HttpOnly)
	require.Regexp(t, `^[a-f0-9]{32}$`, guestCookie.Value)

	var quotaResp struct {
		Success bool `json:"success"`
		Data    struct {
			Limit     int `json:"limit"`
			Used      int `json:"used"`
			Remaining int `json:"remaining"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w1.Body.Bytes(), &quotaResp))
	require.True(t, quotaResp.Success)
	require.Equal(t, GuestTrialLimit, quotaResp.Data.Limit)
	require.Equal(t, 0, quotaResp.Data.Used)
	require.Equal(t, 3, quotaResp.Data.Remaining)

	// 2. 插入 3 条已完成/进行中记录，再尝试提交应被 402 guest_quota_exceeded 拦截
	now := time.Now().Unix()
	for i := 1; i <= 3; i++ {
		tid := "task_guest_done_" + string(rune('0'+i))
		require.NoError(t, model.DB.Create(&model.Task{
			TaskID: tid,
			UserId: 0,
			Status: model.TaskStatusSuccess,
		}).Error)
		rec := &model.GuestTrialTask{
			GuestID:   guestCookie.Value,
			UserID:    0,
			TaskID:    tid,
			ClientIP:  "127.0.0.1",
			Model:     "minimax-h3-1080p",
			Prompt:    "modern living room day to night",
			Status:    model.GuestTrialStatusCompleted,
			CreatedAt: now,
		}
		require.NoError(t, rec.Insert())
	}

	bodyOverLimit, _ := common.Marshal(map[string]any{
		"model":  "minimax-h3-1080p",
		"prompt": "test prompt 4th",
	})
	wOver := httptest.NewRecorder()
	reqOver := httptest.NewRequest(http.MethodPost, "/api/guest/videos", bytes.NewReader(bodyOverLimit))
	reqOver.Header.Set("Content-Type", "application/json")
	reqOver.AddCookie(guestCookie)
	r.ServeHTTP(wOver, reqOver)
	require.Equal(t, http.StatusPaymentRequired, wOver.Code)
	require.Contains(t, wOver.Body.String(), "guest_quota_exceeded")

	// 3. 当其中一条任务在 tasks 表中变为 FAILURE 时，查询 quota/task 自动同步为 failed 并退还 1 次机会
	require.NoError(t, model.DB.Model(&model.Task{}).
		Where("task_id = ?", "task_guest_done_3").
		Updates(map[string]any{"status": model.TaskStatusFailure, "fail_reason": "upstream timeout"}).Error)
	require.NoError(t, model.DB.Model(&model.GuestTrialTask{}).
		Where("task_id = ?", "task_guest_done_3").
		Update("status", model.GuestTrialStatusPending).Error)

	wRefund := httptest.NewRecorder()
	reqRefund := httptest.NewRequest(http.MethodGet, "/api/guest/videos/task_guest_done_3", nil)
	reqRefund.AddCookie(guestCookie)
	r.ServeHTTP(wRefund, reqRefund)
	require.Equal(t, http.StatusOK, wRefund.Code)

	var taskResp struct {
		Success bool `json:"success"`
		Data    struct {
			Used      int `json:"used"`
			Remaining int `json:"remaining"`
			Task      struct {
				Status     string `json:"status"`
				FailReason string `json:"fail_reason"`
			} `json:"task"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wRefund.Body.Bytes(), &taskResp))
	require.Equal(t, "failed", taskResp.Data.Task.Status)
	require.Equal(t, 2, taskResp.Data.Used)
	require.Equal(t, 1, taskResp.Data.Remaining)

	// 4. 非白名单商业模型（如 doubao-seedance-2-5）硬拒绝
	bodyForbiddenModel, _ := common.Marshal(map[string]any{
		"model":  "doubao-seedance-2-5",
		"prompt": "try paid model",
	})
	wForbidden := httptest.NewRecorder()
	reqForbidden := httptest.NewRequest(http.MethodPost, "/api/guest/videos", bytes.NewReader(bodyForbiddenModel))
	reqForbidden.Header.Set("Content-Type", "application/json")
	reqForbidden.AddCookie(guestCookie)
	r.ServeHTTP(wForbidden, reqForbidden)
	require.Equal(t, http.StatusBadRequest, wForbidden.Code)
	require.Contains(t, wForbidden.Body.String(), "model_not_allowed")

	// 5. 其他游客 Cookie 无法越权查看或反馈别人的任务
	otherCookie := &http.Cookie{Name: GuestTrialCookieName, Value: "ffffffffffffffffffffffffffffffff"}
	wOther := httptest.NewRecorder()
	reqOther := httptest.NewRequest(http.MethodGet, "/api/guest/videos/task_guest_done_1", nil)
	reqOther.AddCookie(otherCookie)
	r.ServeHTTP(wOther, reqOther)
	require.Equal(t, http.StatusNotFound, wOther.Code)

	// 6. 归属游客提交反馈成功
	fbBody, _ := common.Marshal(map[string]any{
		"task_id":  "task_guest_done_1",
		"feedback": "dislike",
		"reason":   "家具或结构变形",
	})
	wFb := httptest.NewRecorder()
	reqFb := httptest.NewRequest(http.MethodPost, "/api/guest/feedback", bytes.NewReader(fbBody))
	reqFb.Header.Set("Content-Type", "application/json")
	reqFb.AddCookie(guestCookie)
	r.ServeHTTP(wFb, reqFb)
	require.Equal(t, http.StatusOK, wFb.Code)

	updatedRec, ok, err := model.GetGuestTrialTaskByTaskID("task_guest_done_1")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "dislike", updatedRec.Feedback)
	require.Equal(t, "家具或结构变形", updatedRec.FeedbackReason)

	// 7. 登录后认领历史作品，同步 tasks.user_id 与 guest_trial_tasks.user_id
	claimed, err := model.ClaimGuestTrialTasks(guestCookie.Value, 88)
	require.NoError(t, err)
	require.Equal(t, int64(3), claimed)

	var claimedTask model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "task_guest_done_1").First(&claimedTask).Error)
	require.Equal(t, 88, claimedTask.UserId)
}

func TestGuestTrialIPLimitDoesNotBlockDifferentDevicesUntilCap(t *testing.T) {
	setupGuestTrialTestDB(t)

	r := gin.New()
	r.POST("/api/guest/videos", CreateGuestVideo)

	now := time.Now().Unix()
	// 同一公司出口 IP 已有 15 次不同设备试用
	for i := 0; i < GuestIPDailyLimit; i++ {
		rec := &model.GuestTrialTask{
			GuestID:   "0000000000000000000000000000000" + string(rune('a'+i%10)),
			UserID:    0,
			TaskID:    "task_ip_cap_" + string(rune('a'+i)),
			ClientIP:  "192.0.2.10",
			Model:     "minimax-h3-1080p",
			Prompt:    "living room",
			Status:    model.GuestTrialStatusCompleted,
			CreatedAt: now,
		}
		require.NoError(t, rec.Insert())
	}

	body, _ := common.Marshal(map[string]any{
		"model":  "minimax-h3-1080p",
		"prompt": "new colleague on same ip",
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/guest/videos", bytes.NewReader(body))
	req.RemoteAddr = "192.0.2.10:54321"
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: GuestTrialCookieName, Value: "abcdef0123456789abcdef0123456789"})
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusPaymentRequired, w.Code)
	require.Contains(t, w.Body.String(), "guest_ip_limit_exceeded")
}
