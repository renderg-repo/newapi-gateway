package controller

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

var (
	guestEventAllowedSet = map[string]bool{
		"page_view":       true,
		"tab_switch":      true,
		"upload_image":    true,
		"pick_sample":     true,
		"auth_modal_open": true,
		"auth_success":    true,
		"download_result": true,
		"image_to_video":  true,
		"click_billing":   true,
	}

	guestEventRateMu      sync.Mutex
	guestEventRateWindows = make(map[string]*guestEventRateWindow)
)

const (
	guestEventMaxPerMinPerIP = 120
	guestAnalyticsMaxRows    = 50000
)

type guestEventRateWindow struct {
	windowStart int64
	count       int
}

func allowGuestEventIP(clientIP string, nowUnix int64) bool {
	if clientIP == "" {
		return true
	}
	guestEventRateMu.Lock()
	defer guestEventRateMu.Unlock()

	if len(guestEventRateWindows) > 4096 {
		for k, v := range guestEventRateWindows {
			if nowUnix-v.windowStart >= 120 {
				delete(guestEventRateWindows, k)
			}
		}
	}
	w, ok := guestEventRateWindows[clientIP]
	if !ok || nowUnix-w.windowStart >= 60 {
		guestEventRateWindows[clientIP] = &guestEventRateWindow{
			windowStart: nowUnix,
			count:       1,
		}
		return true
	}
	if w.count >= guestEventMaxPerMinPerIP {
		return false
	}
	w.count++
	return true
}

type guestTrackEventReq struct {
	Event    string         `json:"event" binding:"required"`
	Source   string         `json:"source"`
	Tab      string         `json:"tab"`
	Template string         `json:"template"`
	TaskID   string         `json:"task_id"`
	Meta     map[string]any `json:"meta"`
}

// TrackGuestEvent 记录效果图工坊（/try & /dashboard/interior）的匿名与登录行为漏斗事件。
func TrackGuestEvent(c *gin.Context) {
	var req guestTrackEventReq
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "事件参数格式不正确")
		return
	}

	eventName := strings.TrimSpace(strings.ToLower(req.Event))
	if !guestEventAllowedSet[eventName] {
		guestTrialError(c, http.StatusBadRequest, "invalid_event", "不支持的事件类型")
		return
	}

	nowUnix := time.Now().Unix()
	if !allowGuestEventIP(c.ClientIP(), nowUnix) {
		common.ApiSuccess(c, gin.H{"accepted": false})
		return
	}

	guestID := ensureGuestID(c)
	userID := 0
	if userCache, loggedIn := resolveSessionUser(c); loggedIn {
		userID = userCache.Id
	}

	source := truncateString(req.Source, 64)
	if source == "" {
		source = "direct"
	}
	tab := truncateString(req.Tab, 20)
	template := truncateString(req.Template, 64)
	taskID := truncateString(req.TaskID, 191)

	metaStr := ""
	if len(req.Meta) > 0 {
		if b, err := common.Marshal(req.Meta); err == nil {
			metaStr = truncateString(string(b), 512)
		}
	}

	ev := &model.GuestTrialEvent{
		GuestID:   guestID,
		UserID:    userID,
		ClientIP:  c.ClientIP(),
		Source:    source,
		Event:     eventName,
		Tab:       tab,
		Template:  template,
		TaskID:    taskID,
		Meta:      metaStr,
		UserAgent: truncateString(c.GetHeader("User-Agent"), 255),
		Referer:   truncateString(c.GetHeader("Referer"), 512),
		CreatedAt: nowUnix,
	}
	_ = ev.Insert()

	common.ApiSuccess(c, gin.H{"accepted": true})
}

func parseAnalyticsRange(c *gin.Context) (int64, int64, string) {
	now := time.Now().Unix()
	defaultStart := now - 30*24*3600

	startUnix := defaultStart
	if raw := strings.TrimSpace(c.Query("start")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			startUnix = v
		}
	}
	endUnix := now
	if raw := strings.TrimSpace(c.Query("end")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			endUnix = v
		}
	}
	if endUnix < startUnix {
		endUnix = startUnix
	}
	source := truncateString(c.Query("source"), 64)
	return startUnix, endUnix, source
}

func actorKey(guestID string, userID int, clientIP string) string {
	if guestID != "" {
		return "g:" + guestID
	}
	if userID > 0 {
		return "u:" + strconv.Itoa(userID)
	}
	return "ip:" + clientIP
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

type interiorFunnelStep struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Count int     `json:"count"`
	Rate  float64 `json:"rate"`
}

type interiorDailyPoint struct {
	Date        string `json:"date"`
	UV          int    `json:"uv"`
	PageViews   int    `json:"page_views"`
	VideoTotal  int    `json:"video_total"`
	ImageTotal  int    `json:"image_total"`
	Success     int    `json:"success"`
	Downloads   int    `json:"downloads"`
	Conversions int    `json:"conversions"`
}

type interiorTemplateStat struct {
	Kind           string  `json:"kind"`
	Template       string  `json:"template"`
	Total          int     `json:"total"`
	Success        int     `json:"success"`
	Failed         int     `json:"failed"`
	AvgDurationSec float64 `json:"avg_duration_sec"`
	Likes          int     `json:"likes"`
	Dislikes       int     `json:"dislikes"`
}

type interiorSourceStat struct {
	Source         string  `json:"source"`
	UV             int     `json:"uv"`
	PageViews      int     `json:"page_views"`
	TasksTotal     int     `json:"tasks_total"`
	TasksSuccess   int     `json:"tasks_success"`
	Conversions    int     `json:"conversions"`
	ConversionRate float64 `json:"conversion_rate"`
}

type interiorFeedbackReasonStat struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// GetInteriorAnalyticsSummary 返回效果图工坊在指定时段与来源下的聚合指标、转化漏斗与趋势。
func GetInteriorAnalyticsSummary(c *gin.Context) {
	startUnix, endUnix, source := parseAnalyticsRange(c)

	tasks, err := model.ListGuestTrialTasksForAnalytics(startUnix, endUnix, source, guestAnalyticsMaxRows)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	events, err := model.ListGuestTrialEventsForAnalytics(startUnix, endUnix, source, guestAnalyticsMaxRows)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	availableSources, _ := model.ListDistinctInteriorSources()
	sort.Strings(availableSources)

	// 同步近期 pending 视频任务最新状态，确保统计即时准确
	pendingVideos := make([]*model.GuestTrialTask, 0)
	for _, t := range tasks {
		if (t.Kind == "" || t.Kind == model.GuestTrialKindVideo) &&
			(t.Status == model.GuestTrialStatusPending || t.Status == model.GuestTrialStatusSubmitting) &&
			t.TaskID != "" {
			pendingVideos = append(pendingVideos, t)
		}
	}
	if len(pendingVideos) > 0 {
		syncGuestTrialStatuses(pendingVideos)
	}

	uvSet := make(map[string]struct{})
	genActorSet := make(map[string]struct{})
	successActorSet := make(map[string]struct{})
	downloadActorSet := make(map[string]struct{})
	convertActorSet := make(map[string]struct{})

	type dailyBucket struct {
		uvSet       map[string]struct{}
		convSet     map[string]struct{}
		pageViews   int
		videoTotal  int
		imageTotal  int
		success     int
		downloads   int
	}
	dailyMap := make(map[string]*dailyBucket)
	getDaily := func(ts int64) *dailyBucket {
		day := time.Unix(ts, 0).In(guestCSTZone).Format("2006-01-02")
		b, ok := dailyMap[day]
		if !ok {
			b = &dailyBucket{
				uvSet:   make(map[string]struct{}),
				convSet: make(map[string]struct{}),
			}
			dailyMap[day] = b
		}
		return b
	}

	type sourceBucket struct {
		uvSet      map[string]struct{}
		convSet    map[string]struct{}
		pageViews  int
		tasksTotal int
		tasksSucc  int
	}
	sourceMap := make(map[string]*sourceBucket)
	getSource := func(src string) *sourceBucket {
		if src == "" {
			src = "direct"
		}
		b, ok := sourceMap[src]
		if !ok {
			b = &sourceBucket{
				uvSet:   make(map[string]struct{}),
				convSet: make(map[string]struct{}),
			}
			sourceMap[src] = b
		}
		return b
	}

	type tmplBucket struct {
		kind        string
		template    string
		total       int
		success     int
		failed      int
		durSumMs    int64
		durCount    int
		likes       int
		dislikes    int
	}
	tmplMap := make(map[string]*tmplBucket)
	feedbackReasons := make(map[string]int)

	var (
		pageViews        int
		downloads        int
		imageToVideoCnt  int
		authModalOpens   int
		uploadImageEvs   int
		pickSampleEvs    int
		videoTotal       int
		videoSuccess     int
		imageTotal       int
		imageSuccess     int
		img2ImgTotal     int
		txt2ImgTotal     int
		realImageTasks   int
		sampleTasks      int
		guestTrialTasks  int
		loggedInTasks    int
		likesTotal       int
		dislikesTotal    int
		videoDurSumMs    int64
		videoDurCount    int
		imageDurSumMs    int64
		imageDurCount    int
	)

	for _, ev := range events {
		ak := actorKey(ev.GuestID, ev.UserID, ev.ClientIP)
		uvSet[ak] = struct{}{}
		db := getDaily(ev.CreatedAt)
		db.uvSet[ak] = struct{}{}
		sb := getSource(ev.Source)
		sb.uvSet[ak] = struct{}{}

		switch ev.Event {
		case "page_view":
			pageViews++
			db.pageViews++
			sb.pageViews++
		case "download_result":
			downloads++
			db.downloads++
			downloadActorSet[ak] = struct{}{}
		case "image_to_video":
			imageToVideoCnt++
		case "auth_modal_open":
			authModalOpens++
		case "auth_success":
			convertActorSet[ak] = struct{}{}
			db.convSet[ak] = struct{}{}
			sb.convSet[ak] = struct{}{}
		case "upload_image":
			uploadImageEvs++
		case "pick_sample":
			pickSampleEvs++
		}
	}

	for _, t := range tasks {
		ak := actorKey(t.GuestID, t.UserID, t.ClientIP)
		uvSet[ak] = struct{}{}
		genActorSet[ak] = struct{}{}

		db := getDaily(t.CreatedAt)
		db.uvSet[ak] = struct{}{}
		sb := getSource(t.Source)
		sb.uvSet[ak] = struct{}{}
		sb.tasksTotal++

		kind := t.Kind
		if kind == "" {
			kind = model.GuestTrialKindVideo
		}
		isSuccess := t.Status == model.GuestTrialStatusCompleted
		isFailed := t.Status == model.GuestTrialStatusFailed

		if kind == model.GuestTrialKindImage {
			imageTotal++
			db.imageTotal++
			if t.Mode == "img2img" || (t.Mode == "" && t.Model == "minimax-h3-image") {
				img2ImgTotal++
			} else {
				txt2ImgTotal++
			}
			if isSuccess {
				imageSuccess++
				if t.DurationMs > 0 {
					imageDurSumMs += t.DurationMs
					imageDurCount++
				}
			}
		} else {
			videoTotal++
			db.videoTotal++
			if isSuccess {
				videoSuccess++
				if t.DurationMs > 0 {
					videoDurSumMs += t.DurationMs
					videoDurCount++
				}
			}
		}

		if isSuccess {
			db.success++
			sb.tasksSucc++
			successActorSet[ak] = struct{}{}
		}
		if t.UsedSample {
			sampleTasks++
		} else {
			realImageTasks++
		}
		if t.IsGuestTrial || t.UserID == 0 {
			guestTrialTasks++
		} else {
			loggedInTasks++
		}
		if t.ClaimedAt > 0 {
			convertActorSet[ak] = struct{}{}
			db.convSet[ak] = struct{}{}
			sb.convSet[ak] = struct{}{}
		}

		tmplName := t.Template
		if tmplName == "" {
			tmplName = "default"
		}
		tk := kind + ":" + tmplName
		tb, ok := tmplMap[tk]
		if !ok {
			tb = &tmplBucket{kind: kind, template: tmplName}
			tmplMap[tk] = tb
		}
		tb.total++
		if isSuccess {
			tb.success++
			if t.DurationMs > 0 {
				tb.durSumMs += t.DurationMs
				tb.durCount++
			}
		} else if isFailed {
			tb.failed++
		}
		switch t.Feedback {
		case "like":
			likesTotal++
			tb.likes++
		case "dislike":
			dislikesTotal++
			tb.dislikes++
			if t.FeedbackReason != "" {
				feedbackReasons[t.FeedbackReason]++
			}
		}
	}

	totalTasks := videoTotal + imageTotal
	totalSuccess := videoSuccess + imageSuccess
	successRate := 0.0
	if totalTasks > 0 {
		successRate = round1(float64(totalSuccess) * 100 / float64(totalTasks))
	}
	realImageRate := 0.0
	if totalTasks > 0 {
		realImageRate = round1(float64(realImageTasks) * 100 / float64(totalTasks))
	}
	satisfactionRate := 0.0
	if likesTotal+dislikesTotal > 0 {
		satisfactionRate = round1(float64(likesTotal) * 100 / float64(likesTotal+dislikesTotal))
	}
	avgVideoSec := 0.0
	if videoDurCount > 0 {
		avgVideoSec = round1(float64(videoDurSumMs) / 1000 / float64(videoDurCount))
	}
	avgImageSec := 0.0
	if imageDurCount > 0 {
		avgImageSec = round1(float64(imageDurSumMs) / 1000 / float64(imageDurCount))
	}

	uvCount := len(uvSet)
	pctOfUV := func(n int) float64 {
		if uvCount == 0 {
			return 0
		}
		return round1(float64(n) * 100 / float64(uvCount))
	}

	funnel := []interiorFunnelStep{
		{Key: "visit", Label: "访问工坊（UV）", Count: uvCount, Rate: 100},
		{Key: "generate", Label: "发起生成人数", Count: len(genActorSet), Rate: pctOfUV(len(genActorSet))},
		{Key: "success", Label: "成功出片人数", Count: len(successActorSet), Rate: pctOfUV(len(successActorSet))},
		{Key: "download", Label: "下载成品人数", Count: len(downloadActorSet), Rate: pctOfUV(len(downloadActorSet))},
		{Key: "convert", Label: "登录/注册转化人数", Count: len(convertActorSet), Rate: pctOfUV(len(convertActorSet))},
	}

	dailyDays := make([]string, 0, len(dailyMap))
	for d := range dailyMap {
		dailyDays = append(dailyDays, d)
	}
	sort.Strings(dailyDays)
	dailyTrend := make([]interiorDailyPoint, 0, len(dailyDays))
	for _, d := range dailyDays {
		b := dailyMap[d]
		dailyTrend = append(dailyTrend, interiorDailyPoint{
			Date:        d,
			UV:          len(b.uvSet),
			PageViews:   b.pageViews,
			VideoTotal:  b.videoTotal,
			ImageTotal:  b.imageTotal,
			Success:     b.success,
			Downloads:   b.downloads,
			Conversions: len(b.convSet),
		})
	}

	templateStats := make([]interiorTemplateStat, 0, len(tmplMap))
	for _, tb := range tmplMap {
		avgSec := 0.0
		if tb.durCount > 0 {
			avgSec = round1(float64(tb.durSumMs) / 1000 / float64(tb.durCount))
		}
		templateStats = append(templateStats, interiorTemplateStat{
			Kind:           tb.kind,
			Template:       tb.template,
			Total:          tb.total,
			Success:        tb.success,
			Failed:         tb.failed,
			AvgDurationSec: avgSec,
			Likes:          tb.likes,
			Dislikes:       tb.dislikes,
		})
	}
	sort.Slice(templateStats, func(i, j int) bool {
		if templateStats[i].Total != templateStats[j].Total {
			return templateStats[i].Total > templateStats[j].Total
		}
		return templateStats[i].Template < templateStats[j].Template
	})

	sourceStats := make([]interiorSourceStat, 0, len(sourceMap))
	for src, sb := range sourceMap {
		uv := len(sb.uvSet)
		conv := len(sb.convSet)
		convRate := 0.0
		if uv > 0 {
			convRate = round1(float64(conv) * 100 / float64(uv))
		}
		sourceStats = append(sourceStats, interiorSourceStat{
			Source:         src,
			UV:             uv,
			PageViews:      sb.pageViews,
			TasksTotal:     sb.tasksTotal,
			TasksSuccess:   sb.tasksSucc,
			Conversions:    conv,
			ConversionRate: convRate,
		})
	}
	sort.Slice(sourceStats, func(i, j int) bool {
		if sourceStats[i].UV != sourceStats[j].UV {
			return sourceStats[i].UV > sourceStats[j].UV
		}
		return sourceStats[i].Source < sourceStats[j].Source
	})

	reasonStats := make([]interiorFeedbackReasonStat, 0, len(feedbackReasons))
	for r, cnt := range feedbackReasons {
		reasonStats = append(reasonStats, interiorFeedbackReasonStat{Reason: r, Count: cnt})
	}
	sort.Slice(reasonStats, func(i, j int) bool {
		if reasonStats[i].Count != reasonStats[j].Count {
			return reasonStats[i].Count > reasonStats[j].Count
		}
		return reasonStats[i].Reason < reasonStats[j].Reason
	})

	recentLimit := 50
	if len(tasks) < recentLimit {
		recentLimit = len(tasks)
	}
	recentTasks := tasks[:recentLimit]

	common.ApiSuccess(c, gin.H{
		"range": gin.H{
			"start":  startUnix,
			"end":    endUnix,
			"source": source,
		},
		"overview": gin.H{
			"uv":                     uvCount,
			"page_views":             pageViews,
			"tasks_total":            totalTasks,
			"tasks_success":          totalSuccess,
			"success_rate":           successRate,
			"video_total":            videoTotal,
			"video_success":          videoSuccess,
			"image_total":            imageTotal,
			"image_success":          imageSuccess,
			"img2img_total":          img2ImgTotal,
			"txt2img_total":          txt2ImgTotal,
			"real_image_tasks":       realImageTasks,
			"sample_tasks":           sampleTasks,
			"real_image_rate":        realImageRate,
			"guest_trial_tasks":      guestTrialTasks,
			"logged_in_tasks":        loggedInTasks,
			"downloads":              downloads,
			"download_users":         len(downloadActorSet),
			"image_to_video_clicks":  imageToVideoCnt,
			"auth_modal_opens":       authModalOpens,
			"upload_image_events":    uploadImageEvs,
			"pick_sample_events":     pickSampleEvs,
			"converted_users":        len(convertActorSet),
			"avg_video_duration_sec": avgVideoSec,
			"avg_image_duration_sec": avgImageSec,
			"likes":                  likesTotal,
			"dislikes":               dislikesTotal,
			"satisfaction_rate":      satisfactionRate,
		},
		"funnel":            funnel,
		"daily_trend":       dailyTrend,
		"template_stats":    templateStats,
		"source_stats":      sourceStats,
		"feedback_reasons":  reasonStats,
		"recent_tasks":      recentTasks,
		"available_sources": availableSources,
	})
}

func safeCSVCell(val string) string {
	val = strings.ReplaceAll(val, "\r\n", " ")
	val = strings.ReplaceAll(val, "\n", " ")
	if val != "" {
		switch val[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + val
		}
	}
	return val
}

func formatCSTTime(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).In(guestCSTZone).Format("2006-01-02 15:04:05")
}

// ExportInteriorAnalyticsCSV 导出效果图工坊任务明细或行为事件日志 CSV（UTF-8 BOM，Excel 直开无乱码）。
func ExportInteriorAnalyticsCSV(c *gin.Context) {
	startUnix, endUnix, source := parseAnalyticsRange(c)
	exportType := strings.TrimSpace(strings.ToLower(c.DefaultQuery("type", "tasks")))
	if exportType != "events" {
		exportType = "tasks"
	}

	var buf bytes.Buffer
	// 写入 UTF-8 BOM 防止 Windows Excel 打开中文乱码
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)

	if exportType == "events" {
		events, err := model.ListGuestTrialEventsForAnalytics(startUnix, endUnix, source, guestAnalyticsMaxRows)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		_ = w.Write([]string{
			"ID", "时间", "事件类型", "模式Tab", "模板", "来源", "游客ID", "用户ID", "任务ID", "IP", "附加信息", "Referer", "UserAgent",
		})
		for _, e := range events {
			_ = w.Write([]string{
				strconv.FormatUint(uint64(e.ID), 10),
				formatCSTTime(e.CreatedAt),
				e.Event,
				e.Tab,
				e.Template,
				e.Source,
				e.GuestID,
				strconv.Itoa(e.UserID),
				e.TaskID,
				e.ClientIP,
				safeCSVCell(e.Meta),
				safeCSVCell(e.Referer),
				safeCSVCell(e.UserAgent),
			})
		}
	} else {
		tasks, err := model.ListGuestTrialTasksForAnalytics(startUnix, endUnix, source, guestAnalyticsMaxRows)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		_ = w.Write([]string{
			"ID", "创建时间", "完成时间", "耗时(秒)", "类型", "模式", "模板", "模型", "画幅",
			"是否示例图", "是否游客试用", "认领时间", "来源", "状态", "失败原因",
			"用户评价", "不满意原因", "游客ID", "用户ID", "任务ID", "IP", "提示词", "UserAgent",
		})
		for _, t := range tasks {
			durSec := ""
			if t.DurationMs > 0 {
				durSec = fmt.Sprintf("%.1f", float64(t.DurationMs)/1000)
			}
			_ = w.Write([]string{
				strconv.FormatUint(uint64(t.ID), 10),
				formatCSTTime(t.CreatedAt),
				formatCSTTime(t.CompletedAt),
				durSec,
				t.Kind,
				t.Mode,
				t.Template,
				t.Model,
				t.AspectRatio,
				strconv.FormatBool(t.UsedSample),
				strconv.FormatBool(t.IsGuestTrial),
				formatCSTTime(t.ClaimedAt),
				t.Source,
				t.Status,
				safeCSVCell(t.FailReason),
				t.Feedback,
				safeCSVCell(t.FeedbackReason),
				t.GuestID,
				strconv.Itoa(t.UserID),
				t.TaskID,
				t.ClientIP,
				safeCSVCell(t.Prompt),
				safeCSVCell(t.UserAgent),
			})
		}
	}

	w.Flush()
	filename := fmt.Sprintf("interior-%s-%s.csv", exportType, time.Now().In(guestCSTZone).Format("20060102-150405"))
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}
