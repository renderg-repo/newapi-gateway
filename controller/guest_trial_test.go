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
		&model.StudioWork{},
		&model.GuestTrialTask{},
		&model.GuestTrialEvent{},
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
	work := model.StudioWork{GuestID: guestCookie.Value, SubmitterScope: "g:" + guestCookie.Value, RequestID: "request"}
	require.NoError(t, model.DB.Create(&work).Error)
	claimed, err := model.ClaimGuestTrialTasks(guestCookie.Value, 88)
	require.NoError(t, err)
	require.Equal(t, int64(3), claimed)
	rows, err := model.ListStudioWorks(88, "", "request")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, work.SubmitterScope, rows[0].SubmitterScope)
	rows, err = model.ListStudioWorks(0, guestCookie.Value, "")
	require.NoError(t, err)
	require.Empty(t, rows)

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

func TestInteriorAnalyticsTrackSummaryAndCSVExport(t *testing.T) {
	setupGuestTrialTestDB(t)

	r := gin.New()
	r.POST("/api/guest/event", TrackGuestEvent)
	r.GET("/api/admin/interior-analytics/summary", GetInteriorAnalyticsSummary)
	r.GET("/api/admin/interior-analytics/export", ExportInteriorAnalyticsCSV)

	guestCookie := &http.Cookie{Name: GuestTrialCookieName, Value: "11112222333344445555666677778888"}

	// 1. 非法事件名应返回 400
	badBody, _ := common.Marshal(map[string]any{"event": "unknown_evt"})
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/api/guest/event", bytes.NewReader(badBody))
	reqBad.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// 2. 上报 page_view、download_result 与 auth_success 事件
	for _, evPayload := range []map[string]any{
		{"event": "page_view", "source": "render", "tab": "video"},
		{"event": "download_result", "source": "render", "tab": "video", "task_id": "t_vid_1"},
		{"event": "auth_success", "source": "render", "tab": "video", "meta": map[string]any{"is_new_user": true}},
	} {
		b, _ := common.Marshal(evPayload)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/guest/event", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "TestClient/1.0")
		req.AddCookie(guestCookie)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
	}

	// 3. 写入视频与图片留底任务（包含真实图/示例图、耗时、认领与差评原因）
	now := time.Now().Unix()
	require.NoError(t, (&model.GuestTrialTask{
		GuestID:      guestCookie.Value,
		UserID:       99,
		Kind:         model.GuestTrialKindVideo,
		Mode:         "i2v",
		TaskID:       "t_vid_1",
		ClientIP:     "10.0.0.1",
		Source:       "render",
		Template:     "day_to_night",
		Model:        "minimax-h3-1080p",
		AspectRatio:  "16:9",
		UsedSample:   false,
		IsGuestTrial: true,
		ClaimedAt:    now,
		DurationMs:   68500,
		CompletedAt:  now,
		Prompt:       "=SUM(A1:A2) modern living room",
		Status:       model.GuestTrialStatusCompleted,
		Feedback:     "like",
		CreatedAt:    now - 100,
	}).Insert())
	require.NoError(t, (&model.GuestTrialTask{
		GuestID:        "99998888777766665555444433332222",
		UserID:         0,
		Kind:           model.GuestTrialKindImage,
		Mode:           "img2img",
		TaskID:         "img_1",
		ClientIP:       "10.0.0.2",
		Source:         "render",
		Template:       "warm_night",
		Model:          "minimax-h3-image",
		AspectRatio:    "16:9",
		UsedSample:     true,
		IsGuestTrial:   true,
		DurationMs:     42000,
		CompletedAt:    now,
		Prompt:         "day to night bedroom",
		Status:         model.GuestTrialStatusCompleted,
		Feedback:       "dislike",
		FeedbackReason: "灯光/色调不自然",
		CreatedAt:      now - 50,
	}).Insert())

	// 4. 校验聚合汇总接口
	wSum := httptest.NewRecorder()
	reqSum := httptest.NewRequest(http.MethodGet, "/api/admin/interior-analytics/summary?source=render", nil)
	r.ServeHTTP(wSum, reqSum)
	require.Equal(t, http.StatusOK, wSum.Code)

	var sumResp struct {
		Success bool `json:"success"`
		Data    struct {
			Overview struct {
				UV             int     `json:"uv"`
				PageViews      int     `json:"page_views"`
				TasksTotal     int     `json:"tasks_total"`
				VideoTotal     int     `json:"video_total"`
				ImageTotal     int     `json:"image_total"`
				RealImageTasks int     `json:"real_image_tasks"`
				SampleTasks    int     `json:"sample_tasks"`
				Downloads      int     `json:"downloads"`
				ConvertedUsers int     `json:"converted_users"`
				Likes          int     `json:"likes"`
				Dislikes       int     `json:"dislikes"`
				AvgVideoSec    float64 `json:"avg_video_duration_sec"`
			} `json:"overview"`
			TemplateStats   []interiorTemplateStat       `json:"template_stats"`
			FeedbackReasons []interiorFeedbackReasonStat `json:"feedback_reasons"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(wSum.Body.Bytes(), &sumResp))
	require.True(t, sumResp.Success)
	require.Equal(t, 2, sumResp.Data.Overview.UV)
	require.Equal(t, 1, sumResp.Data.Overview.PageViews)
	require.Equal(t, 2, sumResp.Data.Overview.TasksTotal)
	require.Equal(t, 1, sumResp.Data.Overview.VideoTotal)
	require.Equal(t, 1, sumResp.Data.Overview.ImageTotal)
	require.Equal(t, 1, sumResp.Data.Overview.RealImageTasks)
	require.Equal(t, 1, sumResp.Data.Overview.SampleTasks)
	require.Equal(t, 1, sumResp.Data.Overview.Downloads)
	require.Equal(t, 1, sumResp.Data.Overview.ConvertedUsers)
	require.Equal(t, 1, sumResp.Data.Overview.Likes)
	require.Equal(t, 1, sumResp.Data.Overview.Dislikes)
	require.InDelta(t, 68.5, sumResp.Data.Overview.AvgVideoSec, 0.1)
	require.Len(t, sumResp.Data.TemplateStats, 2)
	require.Len(t, sumResp.Data.FeedbackReasons, 1)
	require.Equal(t, "灯光/色调不自然", sumResp.Data.FeedbackReasons[0].Reason)

	// 5. 校验任务 CSV 导出（含 UTF-8 BOM 且防止 CSV 公式注入）
	wCsvTasks := httptest.NewRecorder()
	reqCsvTasks := httptest.NewRequest(http.MethodGet, "/api/admin/interior-analytics/export?type=tasks&source=render", nil)
	r.ServeHTTP(wCsvTasks, reqCsvTasks)
	require.Equal(t, http.StatusOK, wCsvTasks.Code)
	csvBytes := wCsvTasks.Body.Bytes()
	require.True(t, bytes.HasPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}))
	csvText := string(csvBytes[3:])
	require.Contains(t, csvText, "day_to_night")
	require.Contains(t, csvText, "'=SUM(A1:A2) modern living room")

	// 6. 校验事件 CSV 导出
	wCsvEvents := httptest.NewRecorder()
	reqCsvEvents := httptest.NewRequest(http.MethodGet, "/api/admin/interior-analytics/export?type=events&source=render", nil)
	r.ServeHTTP(wCsvEvents, reqCsvEvents)
	require.Equal(t, http.StatusOK, wCsvEvents.Code)
	require.Contains(t, string(wCsvEvents.Body.Bytes()), "download_result")
}
