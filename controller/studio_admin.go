package controller

import (
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/video_price_setting"
	"github.com/gin-gonic/gin"
)

// StudioShowcase returns published inspiration templates and homepage spotlight config
// for the public video studio homepage and explore square.
func StudioShowcase(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=30")
	kind := strings.TrimSpace(c.Query("kind"))
	category := strings.TrimSpace(c.Query("category"))

	templates, err := model.ListStudioTemplates(kind, category, model.StudioTemplateStatusPublished, false)
	if err != nil {
		guestTrialError(c, http.StatusServiceUnavailable, "storage_error", "灵感模板加载失败")
		return
	}
	spotlight, configured, _ := service.GetStudioSpotlightConfig()
	common.ApiSuccess(c, gin.H{
		"templates":            templates,
		"has_db_templates":     len(templates) > 0,
		"spotlight":            spotlight,
		"spotlight_configured": configured,
	})
}

// ==================== Admin Template CRUD ====================

func AdminListStudioTemplates(c *gin.Context) {
	kind := strings.TrimSpace(c.Query("kind"))
	category := strings.TrimSpace(c.Query("category"))
	status := strings.TrimSpace(c.Query("status"))
	rows, err := model.ListStudioTemplates(kind, category, status, true)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "查询模板列表失败")
		return
	}
	common.ApiSuccess(c, rows)
}

func isSafeStudioMediaURL(raw string) bool {
	u := strings.TrimSpace(raw)
	if u == "" {
		return true
	}
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return true
	}
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}

func isValidStudioTemplateKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func validateStudioTemplateInput(t *model.StudioTemplate) string {
	t.Normalize()
	if !isValidStudioTemplateKey(t.TemplateKey) {
		return "模板唯一标识（template_key）仅支持 1–64 位字母、数字、-、_ 或 ."
	}
	if t.Title == "" {
		return "模板标题不能为空"
	}
	if t.CoverURL == "" {
		return "封面图片 URL 不能为空"
	}
	if !isSafeStudioMediaURL(t.CoverURL) || !isSafeStudioMediaURL(t.PreviewVideoURL) || !isSafeStudioMediaURL(t.FullVideoURL) {
		return "媒体 URL 仅支持站内路径（/...）或 http/https 链接"
	}
	if t.Prompt == "" {
		return "提示词不能为空"
	}
	return ""
}

func AdminCreateStudioTemplate(c *gin.Context) {
	var req model.StudioTemplate
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "模板参数格式不正确")
		return
	}
	if msg := validateStudioTemplateInput(&req); msg != "" {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if existing, exists, err := model.GetStudioTemplateByKey(req.TemplateKey); err == nil && exists && existing != nil {
		guestTrialError(c, http.StatusConflict, "duplicate_key", "该 template_key 已存在，请更换标识")
		return
	}
	req.ID = 0
	if err := model.CreateStudioTemplate(&req); err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "创建模板失败")
		return
	}
	common.ApiSuccess(c, req)
}

func AdminUpdateStudioTemplate(c *gin.Context) {
	id, err := strconv.Atoi(strings.TrimSpace(c.Param("id")))
	if err != nil || id <= 0 {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "无效的模板 ID")
		return
	}
	existing, exists, err := model.GetStudioTemplateByID(id)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "查询模板失败")
		return
	}
	if !exists || existing == nil {
		guestTrialError(c, http.StatusNotFound, "not_found", "未找到该模板")
		return
	}

	var req model.StudioTemplate
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "模板参数格式不正确")
		return
	}
	req.ID = id
	if req.TemplateKey == "" {
		req.TemplateKey = existing.TemplateKey
	}
	if msg := validateStudioTemplateInput(&req); msg != "" {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if req.TemplateKey != existing.TemplateKey {
		if dup, dupExists, qErr := model.GetStudioTemplateByKey(req.TemplateKey); qErr == nil && dupExists && dup != nil && dup.ID != id {
			guestTrialError(c, http.StatusConflict, "duplicate_key", "该 template_key 已被其他模板占用")
			return
		}
	}
	if err := model.UpdateStudioTemplate(&req); err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "更新模板失败")
		return
	}
	updated, _, _ := model.GetStudioTemplateByID(id)
	common.ApiSuccess(c, updated)
}

func AdminDeleteStudioTemplate(c *gin.Context) {
	id, err := strconv.Atoi(strings.TrimSpace(c.Param("id")))
	if err != nil || id <= 0 {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "无效的模板 ID")
		return
	}
	deleted, err := model.DeleteStudioTemplate(id)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "删除模板失败")
		return
	}
	if !deleted {
		guestTrialError(c, http.StatusNotFound, "not_found", "模板不存在")
		return
	}
	common.ApiSuccess(c, gin.H{"id": id, "deleted": true})
}

type adminSeedTemplatesReq struct {
	Overwrite bool                   `json:"overwrite"`
	Templates []model.StudioTemplate `json:"templates"`
}

func defaultBackendSeedTemplates() []model.StudioTemplate {
	return []model.StudioTemplate{
		{
			TemplateKey:      "dy-hanfu-sakura",
			Kind:             "video",
			Category:         "美女人像",
			Title:            "樱雪国风回眸",
			Summary:          "新中式汉服少女古廊回眸浅笑，落樱飞雪与暖灯冷暮层次丰富",
			Badge:            "9:16 竖屏",
			CoverURL:         "/images/video-studio/dy-hanfu-sakura.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-hanfu-sakura.mp4",
			FullVideoURL:     "/videos/studio/dy-hanfu-sakura.mp4",
			Focal:            "center 22%",
			RecommendedModel: "minimax-h3-1080p",
			Mode:             "t2v",
			AspectRatio:      "9:16",
			Span:             6,
			Prompt:           "竖屏电影近景慢推，暮色庭院雕花木廊下，一位五官精致清冷的东方古装少女身着月白织金绣花汉服，微风轻拂长发与轻纱披帛，粉色樱花瓣与细雪缓缓飘过前景浅景深。",
			SortOrder:        100,
			Status:           model.StudioTemplateStatusPublished,
		},
		{
			TemplateKey:      "dy-cyber-taoist",
			Kind:             "video",
			Category:         "国风漫剧",
			Title:            "赛博道长符阵",
			Summary:          "中式赛博雨夜高楼与传统飞檐交织，金色全息符箓凌空旋转展开",
			Badge:            "中式赛博",
			CoverURL:         "/images/video-studio/dy-cyber-taoist.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-cyber-taoist.mp4",
			FullVideoURL:     "/videos/studio/dy-cyber-taoist.mp4",
			Focal:            "center 28%",
			RecommendedModel: "minimax-h3-1080p",
			Mode:             "t2v",
			AspectRatio:      "16:9",
			Span:             4,
			Prompt:           "横屏中式赛博朋克电影奇观，霓虹全息招牌与传统飞檐道观高楼交织的未来雨夜街头，年轻道长立于雨中石阶双手凌空结印，金色古代符箓化作全息数据流旋转展开。",
			SortOrder:        95,
			Status:           model.StudioTemplateStatusPublished,
		},
		{
			TemplateKey:      "dy-ceo-window",
			Kind:             "video",
			Category:         "AI 短剧",
			Title:            "高楼落地窗女主",
			Summary:          "女频豪门短剧黄金开场，黑西装大女主端酒转身直视镜头气场拉满",
			Badge:            "热门短剧",
			CoverURL:         "/images/video-studio/dy-ceo-window.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-ceo-window.mp4",
			FullVideoURL:     "/videos/studio/dy-ceo-window.mp4",
			Focal:            "center 18%",
			RecommendedModel: "minimax-h3-max",
			Mode:             "t2v",
			AspectRatio:      "9:16",
			Span:             5,
			Prompt:           "竖屏电影级写实都市短剧开场，摩天大楼顶层奢华办公室深夜，全景落地玻璃窗外是璀璨城市天际线，黑西装女总裁端红酒优雅转身凝视镜头。",
			SortOrder:        90,
			Status:           model.StudioTemplateStatusPublished,
		},
	}
}

func AdminSeedStudioTemplates(c *gin.Context) {
	var req adminSeedTemplatesReq
	_ = c.ShouldBindJSON(&req)
	items := req.Templates
	if len(items) == 0 {
		items = defaultBackendSeedTemplates()
	}
	created, updated, err := model.SeedStudioTemplates(items, req.Overwrite)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "批量导入模板失败")
		return
	}
	common.ApiSuccess(c, gin.H{
		"created": created,
		"updated": updated,
		"total":   len(items),
	})
}

// ==================== Admin Spotlight Config ====================

func AdminGetStudioSpotlight(c *gin.Context) {
	cfg, configured, err := service.GetStudioSpotlightConfig()
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "读取推荐位配置失败")
		return
	}
	common.ApiSuccess(c, gin.H{
		"highlights": cfg.Highlights,
		"shortcuts":  cfg.Shortcuts,
		"configured": configured,
	})
}

func AdminUpdateStudioSpotlight(c *gin.Context) {
	var cfg service.StudioSpotlightConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "推荐位配置格式不正确")
		return
	}
	if err := service.SaveStudioSpotlightConfig(cfg); err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "保存推荐位配置失败")
		return
	}
	saved, _, _ := service.GetStudioSpotlightConfig()
	common.ApiSuccess(c, gin.H{
		"highlights": saved.Highlights,
		"shortcuts":  saved.Shortcuts,
		"configured": true,
	})
}

// ==================== Admin Commercial Models Admission ====================

type adminCommercialModelStatus struct {
	service.StudioCommercialModel
	ChannelReady       bool     `json:"channel_ready"`
	PriceReady         bool     `json:"price_ready"`
	EffectivePriceYuan *float64 `json:"effective_price_yuan,omitempty"`
	ReadyForUsers      bool     `json:"ready_for_users"`
}

func buildCommercialModelStatuses(list []service.StudioCommercialModel) []adminCommercialModelStatus {
	enabledDefault := model.GetGroupEnabledModels("default")
	out := make([]adminCommercialModelStatus, 0, len(list))
	for _, cm := range list {
		channelReady := slices.Contains(enabledDefault, cm.Model)
		price, hasFixedPrice := ratio_setting.GetModelPrice(cm.Model, false)
		modelRatio, hasRatio, _ := ratio_setting.GetModelRatio(cm.Model)
		hasVariable := video_price_setting.HasVariablePricing(cm.Model)
		priceReady := hasFixedPrice && price > 0
		if cm.PricingMode == service.StudioPricingPostUsage {
			priceReady = priceReady || (hasRatio && modelRatio > 0) || hasVariable
		}
		item := adminCommercialModelStatus{
			StudioCommercialModel: cm,
			ChannelReady:          channelReady,
			PriceReady:            priceReady,
			ReadyForUsers:         cm.Enabled && channelReady && priceReady,
		}
		if hasFixedPrice && price > 0 {
			p := math.Round(price*10000) / 10000
			item.EffectivePriceYuan = &p
		} else if cm.PricingMode == service.StudioPricingPostUsage && hasRatio && modelRatio > 0 {
			p := math.Round((modelRatio/2)*10000) / 10000
			item.EffectivePriceYuan = &p
		}
		out = append(out, item)
	}
	return out
}

func AdminGetStudioCommercialModels(c *gin.Context) {
	list, err := service.GetCommercialModelsConfig()
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "读取商业模型准入配置失败")
		return
	}
	common.ApiSuccess(c, gin.H{
		"self_hosted_models": guestAllowedVideoModels,
		"models":             buildCommercialModelStatuses(list),
	})
}

type adminUpdateCommercialReq struct {
	Models []service.StudioCommercialModel `json:"models"`
}

func AdminUpdateStudioCommercialModels(c *gin.Context) {
	var req adminUpdateCommercialReq
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "商业模型配置格式不正确")
		return
	}
	if err := service.SaveCommercialModelsConfig(req.Models, guestAllowedModelSet); err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "保存商业模型配置失败")
		return
	}
	saved, _ := service.GetCommercialModelsConfig()
	common.ApiSuccess(c, gin.H{
		"self_hosted_models": guestAllowedVideoModels,
		"models":             buildCommercialModelStatuses(saved),
	})
}

// ==================== Admin Studio Operational Analytics ====================

func AdminStudioAnalytics(c *gin.Context) {
	days := 7
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 90 {
			days = n
		}
	}

	nowCST := time.Now().In(guestCSTZone)
	startDay := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, guestCSTZone).AddDate(0, 0, -(days - 1))
	startUnix := startDay.Unix()

	works, err := model.ListStudioWorksForAnalytics(startUnix, 20000)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "加载作品运营数据失败")
		return
	}

	taskIDs := make([]string, 0, len(works))
	for _, w := range works {
		if w.TaskID != nil && *w.TaskID != "" {
			taskIDs = append(taskIDs, *w.TaskID)
		}
	}
	taskList, err := model.StudioTasksByTaskIDs(taskIDs)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "加载任务结算数据失败")
		return
	}
	taskMap := make(map[string]model.Task, len(taskList))
	for _, t := range taskList {
		taskMap[t.TaskID] = t
	}

	templates, _ := model.ListStudioTemplates("", "", "", true)
	tplTitleMap := make(map[string]string, len(templates))
	tplTotalUseMap := make(map[string]int64, len(templates))
	for _, tpl := range templates {
		tplTitleMap[tpl.TemplateKey] = tpl.Title
		tplTotalUseMap[tpl.TemplateKey] = tpl.UseCount
	}

	quotaPerUnit := float64(common.QuotaPerUnit)
	if quotaPerUnit <= 0 {
		quotaPerUnit = 500000
	}

	type dailyBucket struct {
		Date        string
		Submissions int
		Succeeded   int
		Failed      int
		Quota       int64
		Creators    map[string]struct{}
	}
	dailyMap := make(map[string]*dailyBucket, days)
	dailyKeys := make([]string, 0, days)
	for i := 0; i < days; i++ {
		d := startDay.AddDate(0, 0, i).Format("2006-01-02")
		dailyKeys = append(dailyKeys, d)
		dailyMap[d] = &dailyBucket{Date: d, Creators: map[string]struct{}{}}
	}

	type modelBucket struct {
		Model       string  `json:"model"`
		Submissions int     `json:"submissions"`
		Succeeded   int     `json:"succeeded"`
		Failed      int     `json:"failed"`
		Quota       int64   `json:"quota"`
		Yuan        float64 `json:"yuan"`
	}
	modelStats := map[string]*modelBucket{}
	modeCounts := map[string]int{}
	ratioCounts := map[string]int{}
	tplPeriodCounts := map[string]int{}

	uniqueUsers := map[int]struct{}{}
	uniqueGuests := map[string]struct{}{}

	var (
		acceptedCount       int
		succeededCount      int
		failedCount         int
		runningCount        int
		archivedReadyCount  int
		archivedFailedCount int
		archiveStorageBytes int64
		totalQuota          int64
	)

	for _, w := range works {
		if w.UserID > 0 {
			uniqueUsers[w.UserID] = struct{}{}
		} else if w.GuestID != "" {
			uniqueGuests[w.GuestID] = struct{}{}
		}
		if w.SubmitStatus == "accepted" {
			acceptedCount++
		}

		mode := w.Mode
		if mode == "" {
			if w.HasImage {
				mode = "i2v"
			} else {
				mode = "t2v"
			}
		}
		modeCounts[mode]++
		if w.AspectRatio != "" {
			ratioCounts[w.AspectRatio]++
		}
		if w.TemplateKey != "" {
			tplPeriodCounts[w.TemplateKey]++
		}

		mb, ok := modelStats[w.Model]
		if !ok {
			mb = &modelBucket{Model: w.Model}
			modelStats[w.Model] = mb
		}
		mb.Submissions++

		dayKey := time.Unix(w.CreatedAt, 0).In(guestCSTZone).Format("2006-01-02")
		db := dailyMap[dayKey]
		if db != nil {
			db.Submissions++
			if w.UserID > 0 {
				db.Creators["u:"+strconv.Itoa(w.UserID)] = struct{}{}
			} else if w.GuestID != "" {
				db.Creators["g:"+w.GuestID] = struct{}{}
			}
		}

		if w.ArchiveState == model.StudioArchiveReady {
			archivedReadyCount++
			archiveStorageBytes += w.FileSizeBytes
		} else if w.ArchiveState == model.StudioArchiveFailed {
			archivedFailedCount++
		}

		if w.SubmitStatus == "rejected" {
			failedCount++
			mb.Failed++
			if db != nil {
				db.Failed++
			}
			continue
		}
		if w.TaskID == nil || *w.TaskID == "" {
			runningCount++
			continue
		}
		task, exists := taskMap[*w.TaskID]
		if !exists {
			runningCount++
			continue
		}
		switch task.Status {
		case model.TaskStatusSuccess:
			succeededCount++
			mb.Succeeded++
			totalQuota += int64(task.Quota)
			mb.Quota += int64(task.Quota)
			if db != nil {
				db.Succeeded++
				db.Quota += int64(task.Quota)
			}
		case model.TaskStatusFailure:
			failedCount++
			mb.Failed++
			if db != nil {
				db.Failed++
			}
		default:
			runningCount++
		}
	}

	finished := succeededCount + failedCount
	successRate := 0.0
	if finished > 0 {
		successRate = math.Round(float64(succeededCount)*1000/float64(finished)) / 10
	}

	dailyTrend := make([]gin.H, 0, len(dailyKeys))
	for _, k := range dailyKeys {
		b := dailyMap[k]
		dailyTrend = append(dailyTrend, gin.H{
			"date":            b.Date,
			"submissions":     b.Submissions,
			"succeeded":       b.Succeeded,
			"failed":          b.Failed,
			"unique_creators": len(b.Creators),
			"yuan":            math.Round(float64(b.Quota)/quotaPerUnit*100) / 100,
		})
	}

	byModel := make([]modelBucket, 0, len(modelStats))
	for _, b := range modelStats {
		b.Yuan = math.Round(float64(b.Quota)/quotaPerUnit*100) / 100
		byModel = append(byModel, *b)
	}
	sort.Slice(byModel, func(i, j int) bool {
		if byModel[i].Submissions != byModel[j].Submissions {
			return byModel[i].Submissions > byModel[j].Submissions
		}
		return byModel[i].Model < byModel[j].Model
	})

	type topTpl struct {
		TemplateKey string `json:"template_key"`
		Title       string `json:"title"`
		PeriodUses  int    `json:"period_uses"`
		TotalUses   int64  `json:"total_uses"`
	}
	tplKeys := map[string]struct{}{}
	for k := range tplPeriodCounts {
		tplKeys[k] = struct{}{}
	}
	for k, total := range tplTotalUseMap {
		if total > 0 {
			tplKeys[k] = struct{}{}
		}
	}
	topTemplates := make([]topTpl, 0, len(tplKeys))
	for k := range tplKeys {
		title := tplTitleMap[k]
		if title == "" {
			title = k
		}
		topTemplates = append(topTemplates, topTpl{
			TemplateKey: k,
			Title:       title,
			PeriodUses:  tplPeriodCounts[k],
			TotalUses:   tplTotalUseMap[k],
		})
	}
	sort.Slice(topTemplates, func(i, j int) bool {
		if topTemplates[i].PeriodUses != topTemplates[j].PeriodUses {
			return topTemplates[i].PeriodUses > topTemplates[j].PeriodUses
		}
		if topTemplates[i].TotalUses != topTemplates[j].TotalUses {
			return topTemplates[i].TotalUses > topTemplates[j].TotalUses
		}
		return topTemplates[i].TemplateKey < topTemplates[j].TemplateKey
	})
	if len(topTemplates) > 10 {
		topTemplates = topTemplates[:10]
	}

	common.ApiSuccess(c, gin.H{
		"days":           days,
		"quota_per_unit": common.QuotaPerUnit,
		"summary": gin.H{
			"total_submissions":     len(works),
			"accepted_count":        acceptedCount,
			"succeeded_count":       succeededCount,
			"failed_count":          failedCount,
			"running_count":         runningCount,
			"success_rate":          successRate,
			"unique_users":          len(uniqueUsers),
			"unique_guests":         len(uniqueGuests),
			"archived_ready_count":  archivedReadyCount,
			"archived_failed_count": archivedFailedCount,
			"archive_storage_bytes": archiveStorageBytes,
			"total_quota":           totalQuota,
			"total_yuan":            math.Round(float64(totalQuota)/quotaPerUnit*100) / 100,
			"published_templates": func() int {
				n := 0
				for _, t := range templates {
					if t.Status == model.StudioTemplateStatusPublished {
						n++
					}
				}
				return n
			}(),
		},
		"daily_trend":   dailyTrend,
		"by_model":      byModel,
		"by_mode":       modeCounts,
		"by_ratio":      ratioCounts,
		"top_templates": topTemplates,
	})
}
