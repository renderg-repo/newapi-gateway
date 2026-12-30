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
			TemplateKey:      "dy-jiangnan-rain",
			Kind:             "video",
			Category:         "美女人像",
			Title:            "江南烟雨执伞",
			Summary:          "35mm 胶片阴雨青石古桥，黛青真丝古风美人执油纸伞自然回眸",
			Badge:            "9:16 竖屏",
			CoverURL:         "/images/video-studio/dy-jiangnan-rain.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-jiangnan-rain.mp4",
			FullVideoURL:     "/videos/studio/dy-jiangnan-rain.mp4",
			Focal:            "center 24%",
			RecommendedModel: "minimax-h3-max",
			Mode:             "t2v",
			AspectRatio:      "9:16",
			Span:             6,
			Prompt:           "竖屏35mm电影胶片实拍质感，阴雨朦胧的江南青石板古桥与黛瓦白墙河畔，细雨斜织打湿石面与碧绿河水。一位气质清冷高级的24岁东方古装女子身着素雅黛青色垂坠真丝宋制长衫，手持一把半旧桐油竹骨纸伞立于桥边缓缓回眸望向镜头。",
			SortOrder:        100,
			Status:           model.StudioTemplateStatusPublished,
		},
		{
			TemplateKey:      "dy-bamboo-blade",
			Kind:             "video",
			Category:         "国风漫剧",
			Title:            "暴雨竹林剑影",
			Summary:          "水墨暗调实拍武侠美学，玄衣斗笠侠客暴雨竹林慢动作拔剑出鞘",
			Badge:            "武侠大片",
			CoverURL:         "/images/video-studio/dy-bamboo-blade.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-bamboo-blade.mp4",
			FullVideoURL:     "/videos/studio/dy-bamboo-blade.mp4",
			Focal:            "center 32%",
			RecommendedModel: "minimax-h3-max",
			Mode:             "t2v",
			AspectRatio:      "16:9",
			Span:             4,
			Prompt:           "横屏水墨电影实拍武侠美学，幽暗深邃的暴雨苍翠竹林深处，身着湿透暗玄色布衣劲装的青年剑客戴竹编斗笠立于竹径中央，右手稳握古朴铁剑缓缓拔剑出鞘，剑气震落周身悬浮雨滴四散飞溅。",
			SortOrder:        98,
			Status:           model.StudioTemplateStatusPublished,
		},
		{
			TemplateKey:      "dy-sunlit-portrait",
			Kind:             "video",
			Category:         "美女人像",
			Title:            "午后窗光胶片",
			Summary:          "Kodak Portra 400 胶片实拍感，法式咖啡馆百叶窗斜阳暖光回眸浅笑",
			Badge:            "胶片人像",
			CoverURL:         "/images/video-studio/dy-sunlit-portrait.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-sunlit-portrait.mp4",
			FullVideoURL:     "/videos/studio/dy-sunlit-portrait.mp4",
			Focal:            "center 24%",
			RecommendedModel: "minimax-h3-max",
			Mode:             "t2v",
			AspectRatio:      "9:16",
			Span:             5,
			Prompt:           "竖屏Kodak Portra 400 35mm胶片电影实拍质感，慵懒安静的复古法式咖啡馆靠窗木桌角落，午后暖金色斜阳透过木质百叶窗投下明暗条纹光影，身穿米白色粗针织开衫的东方美女手扶咖啡杯抬眸自然浅笑。",
			SortOrder:        96,
			Status:           model.StudioTemplateStatusPublished,
		},
		{
			TemplateKey:      "dy-midnight-gt",
			Kind:             "video",
			Category:         "科幻特效",
			Title:            "雨夜暗影超跑",
			Summary:          "好莱坞商业车拍实拍质感，午夜暴雨高架碳纤维超跑疾驰破水",
			Badge:            "商业车拍",
			CoverURL:         "/images/video-studio/dy-midnight-gt.jpg",
			PreviewVideoURL:  "/videos/studio/thumb-dy-midnight-gt.mp4",
			FullVideoURL:     "/videos/studio/dy-midnight-gt.mp4",
			Focal:            "center 48%",
			RecommendedModel: "minimax-h3-max",
			Mode:             "t2v",
			AspectRatio:      "16:9",
			Span:             4,
			Prompt:           "横屏好莱坞顶级商业电影实拍车拍质感，午夜暴雨后的城市滨江高架湿滑路面，一台哑光暗银黑碳纤维流线型超跑低趴疾驰，炽红贯穿式尾灯撕开雨雾，宽胎高速碾压积水激起对称白色水幕。",
			SortOrder:        94,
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
