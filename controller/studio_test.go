package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStudioGuestReferencePriceIsNotPayable(t *testing.T) {
	oldPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { _ = ratio_setting.UpdateModelPriceByJSONString(oldPrices) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"wan-2.2-1080p":0.225}`))
	offer, available, err := studioModelOffer(nil, 0, "", "wan-2.2-1080p")
	require.NoError(t, err)
	require.True(t, available)
	require.Equal(t, 0.225, offer.ReferenceYuanPerSecond)
	require.Zero(t, offer.QuotaPerSecond)
	require.Zero(t, offer.QuotaPerCall)
}

func TestStudioGuestVideoRoundTrip(t *testing.T) {
	setupGuestTrialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.Channel{}))
	redis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = redis })
	old := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = old })
	service.InitHttpClient()
	db, err := model.DB.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	var fail atomic.Bool
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload map[string]any
		if err := common.DecodeJson(r.Body, &payload); err != nil || payload["prompt"] != "garden" || payload["model"] != "minimax-h3-1080p" || payload["seconds"] != "5" || payload["session_user_id"] != nil {
			t.Errorf("unexpected forwarded payload %v", payload)
		}
		if fail.Load() {
			http.Error(w, "internal test rejection", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"upstream-test","status":"queued","seconds":"5"}`))
	}))
	defer upstream.Close()
	ch := model.Channel{Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled, Name: "test", BaseURL: &upstream.URL, Key: "test", Group: "default", Models: "minimax-h3-1080p"}
	require.NoError(t, model.DB.Create(&ch).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: ch.Models, ChannelId: ch.Id, Enabled: true, Priority: common.GetPointer(int64(1))}).Error)
	router := gin.New()
	uid := 0
	key := "98a70f9a-5478-46d1-8a24-69f826df24bf"
	router.Use(func(c *gin.Context) { c.Set("id", uid) }, StudioSession)
	router.POST("/api/studio/videos", CreateStudioVideo)
	router.POST("/api/studio/images", CreateStudioImage)
	router.POST("/api/guest/videos", CreateGuestVideo)
	router.POST("/api/guest/images", CreateGuestImage)
	router.GET("/api/studio/works", StudioWorks)
	router.GET("/api/studio/catalog", StudioCatalog)
	cookie := &http.Cookie{Name: GuestTrialCookieName, Value: "1234567890abcdef1234567890abcdef"}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/studio/"+path, bytes.NewBufferString(body))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		router.ServeHTTP(w, req)
		return w
	}
	callRaw := func(method, fullPath, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, fullPath, bytes.NewBufferString(body))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		return w
	}

	// Guests can browse public catalog reference prices, but cannot submit studio video/image generations.
	require.Contains(t, call("GET", "catalog", "").Body.String(), ch.Models)
	body := `{"model":"minimax-h3-1080p","duration":5,"aspect_ratio":"16:9","session_user_id":0,"max_expected_quota":0,"max_wallet_precharge":0,"prompt":"garden"}`
	guestStudioVideo := call("POST", "videos", body)
	require.Equal(t, 401, guestStudioVideo.Code, guestStudioVideo.Body.String())
	require.Contains(t, guestStudioVideo.Body.String(), "auth_required")
	guestStudioImg := call("POST", "images", `{"model":"qwen-image-2.1-turbo","aspect_ratio":"1:1","prompt":"garden"}`)
	require.Equal(t, 401, guestStudioImg.Code, guestStudioImg.Body.String())
	require.Contains(t, guestStudioImg.Body.String(), "auth_required")
	guestBypassImg := callRaw("POST", "/api/guest/images", `{"model":"qwen-image-2.1-turbo","aspect_ratio":"1:1","prompt":"garden","source":"studio"}`)
	require.Equal(t, 401, guestBypassImg.Code, guestBypassImg.Body.String())
	guestBypassVid := callRaw("POST", "/api/guest/videos", `{"model":"minimax-h3-1080p","aspect_ratio":"16:9","prompt":"garden","source":"studio"}`)
	require.Equal(t, 401, guestBypassVid.Code, guestBypassVid.Body.String())
	require.Equal(t, int32(0), calls.Load())

	require.NoError(t, model.DB.AutoMigrate(&model.VoucherCharge{}))
	oldPrices := ratio_setting.ModelPrice2JSONString()
	oldLogging := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() {
		common.LogConsumeEnabled = oldLogging
		_ = ratio_setting.UpdateModelPriceByJSONString(oldPrices)
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"minimax-h3-1080p":0.06}`))
	u := model.User{Username: "studio", AffCode: "studio", Quota: 1000000, Status: common.UserStatusEnabled, Group: "default"}
	u.SetSetting(dto.UserSetting{BillingPreference: "wallet_only"})
	require.NoError(t, model.DB.Create(&u).Error)
	uid = u.Id
	var catalog struct {
		Data struct {
			UserQuota int           `json:"user_quota"`
			Offers    []studioOffer `json:"offers"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(call("GET", "catalog", "").Body.Bytes(), &catalog))
	require.Equal(t, 1000000, catalog.Data.UserQuota)
	require.Len(t, catalog.Data.Offers, 1)
	cost := catalog.Data.Offers[0].QuotaPerSecond * 5
	require.Positive(t, cost)
	paid := func(limit int) *httptest.ResponseRecorder {
		return call("POST", "videos", fmt.Sprintf(`{"model":"minimax-h3-1080p","duration":5,"aspect_ratio":"16:9","session_user_id":%d,"max_expected_quota":%d,"max_wallet_precharge":%d,"prompt":"garden"}`, uid, cost, limit))
	}
	changed := paid(0)
	require.Equal(t, 409, changed.Code, changed.Body.String())
	require.Contains(t, changed.Body.String(), fmt.Sprintf(`"wallet_quota":%d`, cost))
	require.Equal(t, int32(0), calls.Load())

	// Insufficient balance and overdrawn balance must both be rejected with 402 without hitting upstream.
	require.NoError(t, model.DB.Model(&u).Update("quota", cost-1).Error)
	key = "a9d70f9a-5478-46d1-8a24-69f826df24bf"
	underfunded := paid(cost)
	require.Equal(t, 402, underfunded.Code, underfunded.Body.String())
	require.Equal(t, int32(0), calls.Load())

	require.NoError(t, model.DB.Model(&u).Update("quota", -500).Error)
	key = "a8d70f9a-5478-46d1-8a24-69f826df24bf"
	overdrawn := paid(cost)
	require.Equal(t, 402, overdrawn.Code, overdrawn.Body.String())
	require.Equal(t, int32(0), calls.Load())

	require.NoError(t, model.DB.Model(&u).Update("quota", 1000000).Error)
	key = "b9d70f9a-5478-46d1-8a24-69f826df24bf"
	ok := paid(cost)
	require.Equal(t, 200, ok.Code, ok.Body.String())
	require.Contains(t, ok.Body.String(), "task_")
	require.Contains(t, ok.Body.String(), "accepted")
	require.NotContains(t, ok.Body.String(), "upstream-test")
	require.Equal(t, 200, paid(cost).Code)
	conflict := call("POST", "videos", fmt.Sprintf(`{"model":"minimax-h3-1080p","duration":5,"aspect_ratio":"16:9","session_user_id":%d,"max_expected_quota":%d,"max_wallet_precharge":%d,"prompt":"ocean"}`, uid, cost, cost))
	require.Equal(t, 409, conflict.Code)
	require.Contains(t, conflict.Body.String(), "request_conflict")
	require.Equal(t, int32(1), calls.Load())
	require.Contains(t, call("GET", "works", "").Body.String(), "garden")
	require.NoError(t, model.DB.First(&u, uid).Error)
	require.Equal(t, 1000000-cost, u.Quota)

	// A self-hosted rejection must return both parts of a mixed payment.
	voucher := model.Voucher{UserID: uid, Models: ch.Models, Remaining: 20, Face: 20, GrantKey: "test", ExpiresAt: time.Now().Unix() + 3600}
	require.NoError(t, model.DB.Create(&voucher).Error)
	key = "c9d70f9a-5478-46d1-8a24-69f826df24bf"
	fail.Store(true)
	rejected := paid(cost - 20)
	require.Equal(t, 502, rejected.Code, rejected.Body.String())
	require.NotContains(t, rejected.Body.String(), "internal test rejection")
	require.Contains(t, call("GET", "works?request_id="+key, "").Body.String(), "rejected")
	require.Eventually(t, func() bool {
		var after model.User
		balance, err := model.VoucherBalanceFor(uid, ch.Models)
		return err == nil && balance == 20 && model.DB.First(&after, uid).Error == nil && after.Quota == u.Quota
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, model.DB.Model(&u).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, call("POST", "videos", body).Code)
	require.Equal(t, 403, call("GET", "works", "").Code)
	require.Equal(t, int32(2), calls.Load())
}

func TestStudioProWorkbenchParamsAndMultiRef(t *testing.T) {
	setupGuestTrialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.VoucherCharge{}))
	redis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = redis })
	oldMem := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = oldMem })
	oldPrices := ratio_setting.ModelPrice2JSONString()
	oldLogging := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() {
		common.LogConsumeEnabled = oldLogging
		_ = ratio_setting.UpdateModelPriceByJSONString(oldPrices)
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"minimax-h3-1080p":0.06,"minimax-h3-ref":0.08}`))
	service.InitHttpClient()
	db, err := model.DB.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	var lastPayload map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &payload))
		lastPayload = payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"up-%v","status":"queued","seconds":"%v"}`, payload["model"], payload["seconds"])))
	}))
	defer upstream.Close()

	ch := model.Channel{
		Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled, Name: "pro-4090",
		BaseURL: &upstream.URL, Key: "test", Group: "default", Models: "minimax-h3-1080p,minimax-h3-ref",
	}
	require.NoError(t, model.DB.Create(&ch).Error)
	for _, m := range []string{"minimax-h3-1080p", "minimax-h3-ref"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: m, ChannelId: ch.Id, Enabled: true, Priority: common.GetPointer(int64(1))}).Error)
	}

	u := model.User{Username: "prouser", AffCode: "prouser", Quota: 1000000, Status: common.UserStatusEnabled, Group: "default"}
	u.SetSetting(dto.UserSetting{BillingPreference: "wallet_only"})
	require.NoError(t, model.DB.Create(&u).Error)

	router := gin.New()
	uid := 0
	router.Use(func(c *gin.Context) { c.Set("id", uid) }, StudioSession)
	router.POST("/api/studio/videos", CreateStudioVideo)
	router.GET("/api/studio/works", StudioWorks)
	router.GET("/api/studio/catalog", StudioCatalog)

	cookie := &http.Cookie{Name: GuestTrialCookieName, Value: "1234567890abcdef1234567890abcdef"}
	tinyPNG := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8/5+hHgAHggJ/PchI7wAAAABJRU5ErkJggg=="
	call := func(method, path, key, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/studio/"+path, bytes.NewBufferString(body))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		router.ServeHTTP(w, req)
		return w
	}

	// Guest cannot see minimax-h3-ref or submit multi-ref/first-last
	guestCat := call("GET", "catalog", "", "").Body.String()
	require.Contains(t, guestCat, "minimax-h3-1080p")
	require.NotContains(t, guestCat, "minimax-h3-ref")
	guestRef := call("POST", "videos", "11111111-1111-4111-8111-111111111111", fmt.Sprintf(
		`{"model":"minimax-h3-ref","duration":5,"aspect_ratio":"16:9","session_user_id":0,"max_expected_quota":0,"max_wallet_precharge":0,"prompt":"hero","reference_images":["%s"]}`, tinyPNG))
	require.Equal(t, 401, guestRef.Code)

	// Logged-in user sees minimax-h3-ref + extended durations
	uid = u.Id
	var catResp struct {
		Data struct {
			Offers []studioOffer `json:"offers"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(call("GET", "catalog", "", "").Body.Bytes(), &catResp))
	offerMap := map[string]studioOffer{}
	for _, o := range catResp.Data.Offers {
		offerMap[o.Model] = o
	}
	require.Contains(t, offerMap, "minimax-h3-ref")
	require.Equal(t, []int{5, 6, 8, 10}, offerMap["minimax-h3-ref"].Durations)

	// 1) First-last frame + 8s + camera preset + explicit seed=0 & upscale_2x=false
	h3Cost8 := offerMap["minimax-h3-1080p"].QuotaPerSecond * 8
	flKey := "22222222-2222-4222-8222-222222222222"
	flBody := fmt.Sprintf(
		`{"model":"minimax-h3-1080p","duration":8,"aspect_ratio":"9:16","session_user_id":%d,"max_expected_quota":%d,"max_wallet_precharge":%d,"prompt":"night street","image":"%s","last_frame":"%s","camera_preset":"dolly_in","negative_prompt":"blurry","seed":0,"h3_plugins":{"turbo_mode":"4step","upscale_2x":false,"face_refine":true}}`,
		uid, h3Cost8, h3Cost8, tinyPNG, tinyPNG,
	)
	flRes := call("POST", "videos", flKey, flBody)
	require.Equal(t, 200, flRes.Code, flRes.Body.String())
	require.Equal(t, "8", lastPayload["seconds"])
	require.Equal(t, tinyPNG, lastPayload["image"])
	require.Equal(t, tinyPNG, lastPayload["last_frame"])
	require.Equal(t, float64(0), lastPayload["seed"])
	require.Contains(t, lastPayload["prompt"], "镜头平稳缓慢向前推进")
	meta, ok := lastPayload["metadata"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "blurry", meta["negative_prompt"])
	require.Equal(t, "dolly_in", meta["camera_preset"])
	plugins, ok := meta["h3_plugins"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, plugins["upscale_2x"])
	require.Equal(t, true, plugins["face_refine"])

	// 2) Multi-ref 2 images on minimax-h3-ref
	refCost5 := offerMap["minimax-h3-ref"].QuotaPerSecond * 5
	refKey := "33333333-3333-4333-8333-333333333333"
	refBody := fmt.Sprintf(
		`{"model":"minimax-h3-ref","duration":5,"aspect_ratio":"16:9","session_user_id":%d,"max_expected_quota":%d,"max_wallet_precharge":%d,"prompt":"<Picture 1> meets <Picture 2>","reference_images":["%s","%s"]}`,
		uid, refCost5, refCost5, tinyPNG, tinyPNG,
	)
	refRes := call("POST", "videos", refKey, refBody)
	require.Equal(t, 200, refRes.Code, refRes.Body.String())
	forwardedRefs, ok := lastPayload["reference_images"].([]any)
	require.True(t, ok)
	require.Len(t, forwardedRefs, 2)

	// 3) GET /api/studio/works returns mode & non-sensitive params without leaking base64
	worksRaw := call("GET", "works?request_id="+flKey, "", "").Body.String()
	require.Contains(t, worksRaw, `"mode":"first_last"`)
	require.Contains(t, worksRaw, `"camera_preset":"dolly_in"`)
	require.Contains(t, worksRaw, `"seed":0`)
	require.Contains(t, worksRaw, `"has_last_frame":true`)
	require.NotContains(t, worksRaw, "data:image/png;base64")
}
