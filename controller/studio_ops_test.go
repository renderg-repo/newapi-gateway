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

func TestStudioOpsTemplatesSpotlightAnalyticsAndCommercialAdmission(t *testing.T) {
	setupGuestTrialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.Ability{},
		&model.Channel{},
		&model.Option{},
		&model.StudioWork{},
		&model.StudioTemplate{},
		&model.VoucherCharge{},
	))

	redisOld := common.RedisEnabled
	memOld := common.MemoryCacheEnabled
	logOld := common.LogConsumeEnabled
	oldPrices := ratio_setting.ModelPrice2JSONString()
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.LogConsumeEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = redisOld
		common.MemoryCacheEnabled = memOld
		common.LogConsumeEnabled = logOld
		_ = ratio_setting.UpdateModelPriceByJSONString(oldPrices)
	})
	service.InitHttpClient()

	// 1. Setup self-hosted Sora-compatible channel + mock Kling commercial channel
	var klingCalls atomic.Int32
	klingUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		klingCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"task_id":"kling_up_001","task_status":"submitted"}}`))
	}))
	defer klingUpstream.Close()

	soraUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"sora_up_001","status":"queued","seconds":"5"}`))
	}))
	defer soraUpstream.Close()

	chSelf := model.Channel{
		Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled,
		Name: "self-4090", BaseURL: &soraUpstream.URL, Key: "sk-self", Group: "default", Models: "minimax-h3-1080p",
	}
	chKling := model.Channel{
		Type: constant.ChannelTypeKling, Status: common.ChannelStatusEnabled,
		Name: "kling-commercial", BaseURL: &klingUpstream.URL, Key: "ak|sk", Group: "default", Models: "kling-v2-master",
	}
	require.NoError(t, model.DB.Create(&chSelf).Error)
	require.NoError(t, model.DB.Create(&chKling).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "minimax-h3-1080p", ChannelId: chSelf.Id, Enabled: true, Priority: common.GetPointer(int64(10))}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "kling-v2-master", ChannelId: chKling.Id, Enabled: true, Priority: common.GetPointer(int64(5))}).Error)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"minimax-h3-1080p":0.06,"kling-v2-master":2.5}`))

	user := model.User{Username: "ops_creator", AffCode: "opsc", Quota: 5000000, Status: common.UserStatusEnabled, Group: "default", Role: common.RoleCommonUser}
	user.SetSetting(dto.UserSetting{BillingPreference: "wallet_only"})
	require.NoError(t, model.DB.Create(&user).Error)

	router := gin.New()
	currentUID := 0
	currentRole := 0
	router.Use(func(c *gin.Context) {
		c.Set("id", currentUID)
		c.Set("role", currentRole)
	})
	studio := router.Group("/api/studio", StudioSession)
	studio.GET("/catalog", StudioCatalog)
	studio.GET("/showcase", StudioShowcase)
	studio.POST("/videos", CreateStudioVideo)

	admin := router.Group("/api/admin/studio", func(c *gin.Context) {
		if c.GetInt("role") < common.RoleAdminUser {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "无权访问管理接口"})
			c.Abort()
			return
		}
		c.Next()
	})
	admin.GET("/templates", AdminListStudioTemplates)
	admin.POST("/templates", AdminCreateStudioTemplate)
	admin.PUT("/templates/:id", AdminUpdateStudioTemplate)
	admin.DELETE("/templates/:id", AdminDeleteStudioTemplate)
	admin.POST("/templates/seed", AdminSeedStudioTemplates)
	admin.GET("/spotlight", AdminGetStudioSpotlight)
	admin.PUT("/spotlight", AdminUpdateStudioSpotlight)
	admin.GET("/commercial-models", AdminGetStudioCommercialModels)
	admin.PUT("/commercial-models", AdminUpdateStudioCommercialModels)
	admin.GET("/analytics", AdminStudioAnalytics)

	cookie := &http.Cookie{Name: GuestTrialCookieName, Value: "11223344556677889900aabbccddeeff"}
	reqDo := func(method, path, body, idemKey string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.AddCookie(cookie)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		router.ServeHTTP(w, req)
		return w
	}

	// 2. Non-admin denied on admin studio routes
	currentUID = user.Id
	currentRole = common.RoleCommonUser
	require.Equal(t, http.StatusForbidden, reqDo("GET", "/api/admin/studio/templates", "", "").Code)
	require.Equal(t, http.StatusForbidden, reqDo("GET", "/api/admin/studio/analytics", "", "").Code)

	// 3. Admin template seed, CRUD, duplicate key check, hide/show visibility in showcase
	currentRole = common.RoleAdminUser
	seedResp := reqDo("POST", "/api/admin/studio/templates/seed", `{}`, "")
	require.Equal(t, http.StatusOK, seedResp.Code, seedResp.Body.String())
	require.Contains(t, seedResp.Body.String(), fmt.Sprintf(`"created":%d`, len(defaultBackendSeedTemplates())))

	// Second seed without overwrite skips existing
	seedAgain := reqDo("POST", "/api/admin/studio/templates/seed", `{}`, "")
	require.Equal(t, http.StatusOK, seedAgain.Code)
	require.Contains(t, seedAgain.Body.String(), `"created":0`)

	// Create custom template
	createResp := reqDo("POST", "/api/admin/studio/templates", `{
		"template_key":"custom-kling-hero",
		"kind":"video",
		"category":"科幻特效",
		"title":"星际轨道跃迁",
		"summary":"商业模型高阶科幻镜头",
		"badge":"商业推荐",
		"cover_url":"/images/video-studio/h3-mecha-orbit.jpg",
		"preview_video_url":"/videos/studio/thumb-h3-mecha-orbit.mp4",
		"full_video_url":"/videos/studio/h3-mecha-orbit.mp4",
		"recommended_model":"minimax-h3-1080p",
		"aspect_ratio":"16:9",
		"span":4,
		"prompt":"深空星舰跃迁镜头",
		"sort_order":200,
		"status":"published"
	}`, "")
	require.Equal(t, http.StatusOK, createResp.Code, createResp.Body.String())

	var createdWrap struct {
		Data model.StudioTemplate `json:"data"`
	}
	require.NoError(t, common.Unmarshal(createResp.Body.Bytes(), &createdWrap))
	tplID := createdWrap.Data.ID
	require.Positive(t, tplID)

	// Duplicate key -> 409
	dupResp := reqDo("POST", "/api/admin/studio/templates", `{"template_key":"custom-kling-hero","title":"dup","cover_url":"/a.jpg","prompt":"x"}`, "")
	require.Equal(t, http.StatusConflict, dupResp.Code)

	// Unsafe media URL protocol & invalid template_key rejected -> 400
	badURLResp := reqDo("POST", "/api/admin/studio/templates", `{"template_key":"xss-test","title":"bad","cover_url":"javascript:alert(1)","prompt":"x"}`, "")
	require.Equal(t, http.StatusBadRequest, badURLResp.Code)
	badKeyResp := reqDo("POST", "/api/admin/studio/templates", `{"template_key":"bad key/1","title":"bad","cover_url":"/a.jpg","prompt":"x"}`, "")
	require.Equal(t, http.StatusBadRequest, badKeyResp.Code)

	// Showcase shows published template
	show1 := reqDo("GET", "/api/studio/showcase", "", "")
	require.Equal(t, http.StatusOK, show1.Code)
	require.Contains(t, show1.Body.String(), "custom-kling-hero")
	require.Contains(t, show1.Body.String(), `"has_db_templates":true`)

	// Hide template -> hidden from public showcase, still in admin list
	hideResp := reqDo("PUT", fmt.Sprintf("/api/admin/studio/templates/%d", tplID), `{
		"template_key":"custom-kling-hero",
		"kind":"video",
		"category":"科幻特效",
		"title":"星际轨道跃迁",
		"cover_url":"/images/video-studio/h3-mecha-orbit.jpg",
		"prompt":"深空星舰跃迁镜头",
		"status":"hidden"
	}`, "")
	require.Equal(t, http.StatusOK, hideResp.Code)
	require.NotContains(t, reqDo("GET", "/api/studio/showcase", "", "").Body.String(), "custom-kling-hero")
	require.Contains(t, reqDo("GET", "/api/admin/studio/templates", "", "").Body.String(), "custom-kling-hero")

	// 4. Spotlight config update reflected in showcase
	spotResp := reqDo("PUT", "/api/admin/studio/spotlight", `{
		"highlights":[{"template_key":"dy-jiangnan-rain","tag":"运营置顶","title":"春季国风特辑","caption":"实时动态推荐位测试"}],
		"shortcuts":[{"template_key":"dy-ceo-window","title":"爆款短剧","subtitle":"落地窗女主开场","badge":"热推"}]
	}`, "")
	require.Equal(t, http.StatusOK, spotResp.Code, spotResp.Body.String())
	show2 := reqDo("GET", "/api/studio/showcase", "", "")
	require.Contains(t, show2.Body.String(), "春季国风特辑")
	require.Contains(t, show2.Body.String(), `"spotlight_configured":true`)

	// 5. Commercial model admission: disabled by default, cannot be submitted until enabled
	catBefore := reqDo("GET", "/api/studio/catalog", "", "")
	require.Equal(t, http.StatusOK, catBefore.Code)
	require.NotContains(t, catBefore.Body.String(), "kling-v2-master")

	blockedBefore := reqDo("POST", "/api/studio/videos", fmt.Sprintf(`{
		"model":"kling-v2-master","duration":5,"aspect_ratio":"16:9",
		"session_user_id":%d,"max_expected_quota":2000000,"max_wallet_precharge":2000000,"prompt":"space test"
	}`, user.Id), "11111111-1111-4111-8111-111111111111")
	require.Equal(t, http.StatusUnprocessableEntity, blockedBefore.Code)

	// Enable kling-v2-master via admin API & verify readiness detection
	enableResp := reqDo("PUT", "/api/admin/studio/commercial-models", `{
		"models":[
			{"model":"kling-v2-master","label":"可灵 Kling 2.0 Master","provider":"kling","badge":"商业旗舰","pricing_mode":"fixed_per_call","durations":[5,10],"modes":["t2v","i2v","first_last"],"enabled":true,"sort_order":30},
			{"model":"minimax-h3-1080p","label":"attempt override","enabled":true}
		]
	}`, "")
	require.Equal(t, http.StatusOK, enableResp.Code, enableResp.Body.String())
	require.Contains(t, enableResp.Body.String(), `"ready_for_users":true`)
	require.NotContains(t, enableResp.Body.String(), "attempt override")

	// Guest still NEVER sees or submits commercial model
	currentUID = 0
	currentRole = 0
	guestCat := reqDo("GET", "/api/studio/catalog", "", "")
	require.Equal(t, http.StatusOK, guestCat.Code)
	require.NotContains(t, guestCat.Body.String(), "kling-v2-master")

	guestCommercial := reqDo("POST", "/api/studio/videos", `{
		"model":"kling-v2-master","duration":5,"aspect_ratio":"16:9",
		"session_user_id":0,"max_expected_quota":0,"max_wallet_precharge":0,"prompt":"guest try commercial"
	}`, "22222222-2222-4222-8222-222222222222")
	require.Equal(t, http.StatusUnauthorized, guestCommercial.Code)

	// Logged-in user sees self-hosted 4090 FIRST and kling-v2-master SECOND
	currentUID = user.Id
	currentRole = common.RoleAdminUser
	var catAfter struct {
		Data struct {
			Offers []studioOffer `json:"offers"`
		} `json:"data"`
	}
	catAfterResp := reqDo("GET", "/api/studio/catalog", "", "")
	require.Equal(t, http.StatusOK, catAfterResp.Code, catAfterResp.Body.String())
	require.NoError(t, common.Unmarshal(catAfterResp.Body.Bytes(), &catAfter))
	require.Len(t, catAfter.Data.Offers, 2)
	require.Equal(t, "minimax-h3-1080p", catAfter.Data.Offers[0].Model)
	require.Equal(t, "self_hosted", catAfter.Data.Offers[0].Tier)
	require.Equal(t, "kling-v2-master", catAfter.Data.Offers[1].Model)
	require.Equal(t, "commercial", catAfter.Data.Offers[1].Tier)
	require.Equal(t, service.StudioPricingFixedPerCall, catAfter.Data.Offers[1].PricingMode)
	klingQuota := catAfter.Data.Offers[1].QuotaPerCall
	require.Positive(t, klingQuota)

	// Price guard blocks under-quoted commercial call with 409 and 0 upstream calls
	underQuoted := reqDo("POST", "/api/studio/videos", fmt.Sprintf(`{
		"model":"kling-v2-master","duration":5,"aspect_ratio":"16:9","template":"dy-jiangnan-rain",
		"session_user_id":%d,"max_expected_quota":%d,"max_wallet_precharge":%d,"prompt":"kling test"
	}`, user.Id, klingQuota-1, klingQuota-1), "33333333-3333-4333-8333-333333333333")
	require.Equal(t, http.StatusConflict, underQuoted.Code, underQuoted.Body.String())
	require.Equal(t, int32(0), klingCalls.Load())

	// Confirmed commercial submission succeeds and increments template use_count
	okCommercial := reqDo("POST", "/api/studio/videos", fmt.Sprintf(`{
		"model":"kling-v2-master","duration":5,"aspect_ratio":"16:9","template":"dy-jiangnan-rain",
		"session_user_id":%d,"max_expected_quota":%d,"max_wallet_precharge":%d,"prompt":"kling test"
	}`, user.Id, klingQuota, klingQuota), "44444444-4444-4444-8444-444444444444")
	require.Equal(t, http.StatusOK, okCommercial.Code, okCommercial.Body.String())
	require.Equal(t, int32(1), klingCalls.Load())

	tplRow, ok, err := model.GetStudioTemplateByKey("dy-jiangnan-rain")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(1), tplRow.UseCount)

	// 6. Operational analytics aggregation
	// Mark created task as succeeded & archived to verify summary metrics
	require.NoError(t, model.DB.Model(&model.Task{}).Where("user_id = ?", user.Id).Updates(map[string]any{
		"status": model.TaskStatusSuccess, "quota": klingQuota, "finish_time": time.Now().Unix(),
	}).Error)
	require.NoError(t, model.DB.Model(&model.StudioWork{}).Where("request_id = ?", "44444444-4444-4444-8444-444444444444").Updates(map[string]any{
		"archive_state": model.StudioArchiveReady, "file_size_bytes": 4200000,
	}).Error)

	analyticsResp := reqDo("GET", "/api/admin/studio/analytics?days=7", "", "")
	require.Equal(t, http.StatusOK, analyticsResp.Code, analyticsResp.Body.String())
	var analytics struct {
		Data struct {
			Days    int `json:"days"`
			Summary struct {
				TotalSubmissions    int     `json:"total_submissions"`
				SucceededCount      int     `json:"succeeded_count"`
				UniqueUsers         int     `json:"unique_users"`
				ArchivedReadyCount  int     `json:"archived_ready_count"`
				ArchiveStorageBytes int64   `json:"archive_storage_bytes"`
				TotalYuan           float64 `json:"total_yuan"`
				PublishedTemplates  int     `json:"published_templates"`
			} `json:"summary"`
			ByModel      []map[string]any `json:"by_model"`
			TopTemplates []map[string]any `json:"top_templates"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(analyticsResp.Body.Bytes(), &analytics))
	require.Equal(t, 7, analytics.Data.Days)
	require.Equal(t, 2, analytics.Data.Summary.TotalSubmissions)
	require.Equal(t, 1, analytics.Data.Summary.SucceededCount)
	require.Equal(t, 1, analytics.Data.Summary.UniqueUsers)
	require.Equal(t, 1, analytics.Data.Summary.ArchivedReadyCount)
	require.Equal(t, int64(4200000), analytics.Data.Summary.ArchiveStorageBytes)
	require.Equal(t, len(defaultBackendSeedTemplates()), analytics.Data.Summary.PublishedTemplates)
	require.NotEmpty(t, analytics.Data.TopTemplates)

	// Delete custom template
	delResp := reqDo("DELETE", fmt.Sprintf("/api/admin/studio/templates/%d", tplID), "", "")
	require.Equal(t, http.StatusOK, delResp.Code)
}
