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

func TestGuestImageQuotaIndependentFromVideoAndRejectsPaidModels(t *testing.T) {
	setupGuestTrialTestDB(t)

	r := gin.New()
	r.GET("/api/guest/quota", GetGuestQuota)
	r.POST("/api/guest/images", CreateGuestImage)
	r.POST("/api/guest/feedback", SubmitGuestFeedback)

	guestCookie := &http.Cookie{Name: GuestTrialCookieName, Value: "11223344556677889900aabbccddeeff"}
	now := time.Now().Unix()

	// 先填满 3 条视频试用记录
	for i := 1; i <= 3; i++ {
		rec := &model.GuestTrialTask{
			GuestID:   guestCookie.Value,
			UserID:    0,
			Kind:      model.GuestTrialKindVideo,
			TaskID:    "task_vid_full_" + string(rune('0'+i)),
			ClientIP:  "127.0.0.1",
			Model:     "minimax-h3-1080p",
			Prompt:    "living room",
			Status:    model.GuestTrialStatusCompleted,
			CreatedAt: now,
		}
		require.NoError(t, rec.Insert())
	}

	// 1. 视频已满 3 次，但图片仍独立享有 3/3 次
	wQuota := httptest.NewRecorder()
	reqQuota := httptest.NewRequest(http.MethodGet, "/api/guest/quota", nil)
	reqQuota.AddCookie(guestCookie)
	r.ServeHTTP(wQuota, reqQuota)
	require.Equal(t, http.StatusOK, wQuota.Code)

	var qr struct {
		Success bool `json:"success"`
		Data    struct {
			Remaining      int `json:"remaining"`
			ImageLimit     int `json:"image_limit"`
			ImageUsed      int `json:"image_used"`
			ImageRemaining int `json:"image_remaining"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wQuota.Body.Bytes(), &qr))
	require.True(t, qr.Success)
	require.Equal(t, 0, qr.Data.Remaining)
	require.Equal(t, GuestImageTrialLimit, qr.Data.ImageLimit)
	require.Equal(t, 0, qr.Data.ImageUsed)
	require.Equal(t, 3, qr.Data.ImageRemaining)

	// 2. 拒绝非白名单图像模型（如 dall-e-3）
	badModelBody, _ := common.Marshal(map[string]any{
		"model":  "dall-e-3",
		"prompt": "modern living room",
	})
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/api/guest/images", bytes.NewReader(badModelBody))
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.AddCookie(guestCookie)
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)
	require.Contains(t, wBad.Body.String(), "model_not_allowed")

	// 3. 写入 3 条图片成功记录后，第 4 次请求返回 402 guest_image_quota_exceeded
	for i := 1; i <= 3; i++ {
		rec := &model.GuestTrialTask{
			GuestID:   guestCookie.Value,
			UserID:    0,
			Kind:      model.GuestTrialKindImage,
			TaskID:    "img_done_" + string(rune('0'+i)),
			ClientIP:  "127.0.0.1",
			Model:     "qwen-image-2.1-turbo",
			Prompt:    "现代极简客厅",
			Status:    model.GuestTrialStatusCompleted,
			CreatedAt: now,
		}
		require.NoError(t, rec.Insert())
	}

	overBody, _ := common.Marshal(map[string]any{
		"model":  "qwen-image-2.1-turbo",
		"prompt": "现代极简客厅第4次",
	})
	wOver := httptest.NewRecorder()
	reqOver := httptest.NewRequest(http.MethodPost, "/api/guest/images", bytes.NewReader(overBody))
	reqOver.Header.Set("Content-Type", "application/json")
	reqOver.AddCookie(guestCookie)
	r.ServeHTTP(wOver, reqOver)
	require.Equal(t, http.StatusPaymentRequired, wOver.Code)
	require.Contains(t, wOver.Body.String(), "guest_image_quota_exceeded")

	// 4. 图片记录可正常提交反馈
	fbBody, _ := common.Marshal(map[string]any{
		"task_id":  "img_done_1",
		"feedback": "like",
	})
	wFb := httptest.NewRecorder()
	reqFb := httptest.NewRequest(http.MethodPost, "/api/guest/feedback", bytes.NewReader(fbBody))
	reqFb.Header.Set("Content-Type", "application/json")
	reqFb.AddCookie(guestCookie)
	r.ServeHTTP(wFb, reqFb)
	require.Equal(t, http.StatusOK, wFb.Code)
}
