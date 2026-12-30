package controller

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	sidecarService "github.com/QuantumNous/new-api/sidecar/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	GuestTrialCookieName     = "xinghai_guest_vid"
	GuestTrialLimit          = 3
	GuestIPDailyLimit        = 15
	GuestSiteDailyLimit      = 200
	GuestImageTrialLimit     = 3
	GuestImageIPDailyLimit   = 20
	GuestImageSiteDailyLimit = 400
	guestCookieMaxAge        = 180 * 24 * 3600
	guestMaxImageDataLen     = 14 * 1024 * 1024 // ~10MB 原图 base64 上限
	guestSubmittingExpire    = 3 * 60           // submitting 占位超时 3 分钟自动回收
)

var (
	guestIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
	// 严控仅允许自有 4090 开源视频模型，绝不开放外部高价商业模型（如 Seedance / GPT）
	guestAllowedVideoModels = []string{
		"minimax-h3-1080p",
		"wan-2.2-1080p",
		"minimax-h3-ref",
		"ltx-2.5",
		"minimax-h3-max",
	}
	guestAllowedModelSet = map[string]bool{
		"minimax-h3-1080p": true,
		"wan-2.2-1080p":    true,
		"minimax-h3-ref":   true,
		"ltx-2.5":          true,
		"minimax-h3-max":   true,
	}
	// 严控仅允许自有 4090 开源图像模型（文生图 + 参考图编辑）
	guestAllowedImageModels = []string{
		"qwen-image-2.1-turbo",
		"minimax-h3-image",
	}
	guestAllowedImageModelSet = map[string]bool{
		"qwen-image-2.1-turbo": true,
		"minimax-h3-image":     true,
	}
	guestAspectRatioSizeMap = map[string]string{
		"16:9": "1280x720",
		"9:16": "720x1280",
		"4:3":  "1152x864",
		"3:4":  "864x1152",
		"1:1":  "1024x1024",
	}
	guestImageAspectRatioSizeMap = map[string]string{
		"16:9": "1344x768",
		"9:16": "768x1344",
		"4:3":  "1152x864",
		"3:4":  "864x1152",
		"1:1":  "1024x1024",
	}
	guestSubmitLocks sync.Map // map[string]*sync.Mutex
	guestCSTZone     = time.FixedZone("CST", 8*3600)
)

func getGuestLock(guestID string) *sync.Mutex {
	val, _ := guestSubmitLocks.LoadOrStore(guestID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

func guestTodayStartUnix() int64 {
	now := time.Now().In(guestCSTZone)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, guestCSTZone).Unix()
}

func isHTTPSRequest(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	return strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

func readGuestID(c *gin.Context) string {
	val, err := c.Cookie(GuestTrialCookieName)
	if err != nil {
		return ""
	}
	val = strings.TrimSpace(val)
	if !guestIDPattern.MatchString(val) {
		return ""
	}
	return val
}

func ensureGuestID(c *gin.Context) string {
	if existing := readGuestID(c); existing != "" {
		return existing
	}
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	guestID := hex.EncodeToString(buf)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(GuestTrialCookieName, guestID, guestCookieMaxAge, "/", "", isHTTPSRequest(c), true)
	return guestID
}

func resolveSessionUser(c *gin.Context) (*model.UserBase, bool) {
	userID := c.GetInt("id")
	if userID <= 0 {
		return nil, false
	}
	userCache, err := model.GetUserCache(userID)
	if err != nil || userCache == nil || userCache.Status != common.UserStatusEnabled {
		return nil, false
	}
	return userCache, true
}

func canAccessGuestTrial(rec *model.GuestTrialTask, guestID string, userID int) bool {
	if rec == nil {
		return false
	}
	if userID > 0 && rec.UserID == userID {
		return true
	}
	if rec.UserID == 0 && guestID != "" && rec.GuestID == guestID {
		return true
	}
	return false
}

func parseTaskProgressNum(progress string) int {
	p := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(progress), "%"))
	if p == "" {
		return 0
	}
	if n, err := strconv.ParseFloat(p, 64); err == nil {
		if n < 0 {
			return 0
		}
		if n > 100 {
			return 100
		}
		return int(n)
	}
	return 0
}

type guestTaskItemDTO struct {
	TaskID         string `json:"task_id"`
	Status         string `json:"status"`
	Progress       int    `json:"progress"`
	Template       string `json:"template"`
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	VideoURL       string `json:"video_url,omitempty"`
	FailReason     string `json:"fail_reason,omitempty"`
	Feedback       string `json:"feedback,omitempty"`
	FeedbackReason string `json:"feedback_reason,omitempty"`
	CreatedAt      int64  `json:"created_at"`
}

func syncGuestTrialStatuses(records []*model.GuestTrialTask) map[string]*model.Task {
	taskMap := make(map[string]*model.Task, len(records))
	if len(records) == 0 {
		return taskMap
	}
	taskIDs := make([]string, 0, len(records))
	for _, r := range records {
		if r.TaskID != "" {
			taskIDs = append(taskIDs, r.TaskID)
		}
	}
	if len(taskIDs) == 0 {
		return taskMap
	}
	var dbTasks []*model.Task
	if err := model.DB.Where("task_id IN ?", taskIDs).Find(&dbTasks).Error; err == nil {
		for _, t := range dbTasks {
			taskMap[t.TaskID] = t
		}
	}
	for _, r := range records {
		t, ok := taskMap[r.TaskID]
		if !ok || t == nil {
			continue
		}
		switch t.Status {
		case model.TaskStatusSuccess:
			if r.Status != model.GuestTrialStatusCompleted {
				completedAt := t.FinishTime
				if completedAt <= 0 {
					completedAt = time.Now().Unix()
				}
				var durationMs int64
				if t.FinishTime > 0 && t.SubmitTime > 0 && t.FinishTime >= t.SubmitTime {
					durationMs = (t.FinishTime - t.SubmitTime) * 1000
				} else if r.CreatedAt > 0 && completedAt >= r.CreatedAt {
					durationMs = (completedAt - r.CreatedAt) * 1000
				}
				r.Status = model.GuestTrialStatusCompleted
				r.CompletedAt = completedAt
				r.DurationMs = durationMs
				_ = model.UpdateGuestTrialTaskByID(r.ID, map[string]any{
					"status":       model.GuestTrialStatusCompleted,
					"fail_reason":  "",
					"completed_at": completedAt,
					"duration_ms":  durationMs,
				})
			}
		case model.TaskStatusFailure:
			if r.Status != model.GuestTrialStatusFailed {
				r.Status = model.GuestTrialStatusFailed
				r.FailReason = t.FailReason
				_ = model.UpdateGuestTrialTaskByID(r.ID, map[string]any{
					"status":      model.GuestTrialStatusFailed,
					"fail_reason": t.FailReason,
				})
			}
		}
	}
	return taskMap
}

func buildGuestTaskDTO(rec *model.GuestTrialTask, dbTask *model.Task) guestTaskItemDTO {
	status := rec.Status
	progress := 0
	failReason := rec.FailReason
	videoURL := ""
	if dbTask != nil {
		progress = parseTaskProgressNum(dbTask.Progress)
		switch dbTask.Status {
		case model.TaskStatusSuccess:
			status = "completed"
			progress = 100
			videoURL = fmt.Sprintf("/api/guest/videos/%s/content", rec.TaskID)
		case model.TaskStatusFailure:
			status = "failed"
			if dbTask.FailReason != "" {
				failReason = dbTask.FailReason
			}
		case model.TaskStatusInProgress:
			status = "in_progress"
		default:
			status = "queued"
		}
	} else {
		switch rec.Status {
		case model.GuestTrialStatusCompleted:
			status = "completed"
			progress = 100
			videoURL = fmt.Sprintf("/api/guest/videos/%s/content", rec.TaskID)
		case model.GuestTrialStatusFailed:
			status = "failed"
		default:
			status = "queued"
		}
	}
	return guestTaskItemDTO{
		TaskID:         rec.TaskID,
		Status:         status,
		Progress:       progress,
		Template:       rec.Template,
		Model:          rec.Model,
		Prompt:         rec.Prompt,
		VideoURL:       videoURL,
		FailReason:     failReason,
		Feedback:       rec.Feedback,
		FeedbackReason: rec.FeedbackReason,
		CreatedAt:      rec.CreatedAt,
	}
}

// GetGuestQuota 查询体验页剩余次数、登录态、营销赠券信息与历史作品列表。
func GetGuestQuota(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	_ = model.ExpireStaleSubmittingGuestTrials(time.Now().Unix() - guestSubmittingExpire)

	guestID := ensureGuestID(c)
	userCache, loggedIn := resolveSessionUser(c)
	userID := 0
	if loggedIn {
		userID = userCache.Id
	}

	records, _ := model.ListGuestTrialTasks(guestID, userID, 20)
	taskMap := syncGuestTrialStatuses(records)

	used, _ := model.CountGuestUsed(guestID)
	active, _ := model.CountGuestActive(guestID)
	dayStart := guestTodayStartUnix()
	ipUsed, _ := model.CountGuestIPUsedToday(c.ClientIP(), dayStart)
	siteUsed, _ := model.CountGuestSiteUsedToday(dayStart)

	imageUsed, _ := model.CountGuestUsedByKind(guestID, model.GuestTrialKindImage)
	imageRemaining := GuestImageTrialLimit - int(imageUsed)
	if imageRemaining < 0 {
		imageRemaining = 0
	}

	remaining := GuestTrialLimit - int(used)
	if remaining < 0 {
		remaining = 0
	}
	ipRemaining := GuestIPDailyLimit - int(ipUsed)
	if ipRemaining < 0 {
		ipRemaining = 0
	}
	siteRemaining := GuestSiteDailyLimit - int(siteUsed)
	if siteRemaining < 0 {
		siteRemaining = 0
	}

	tasks := make([]guestTaskItemDTO, 0, len(records))
	for _, r := range records {
		tasks = append(tasks, buildGuestTaskDTO(r, taskMap[r.TaskID]))
	}

	promoActive := false
	promoYuan := 0
	if rules, err := model.VoucherRules(time.Now().Unix()); err == nil {
		if activeVal, ok := rules["active"].(bool); ok {
			promoActive = activeVal
		}
		if yuanVal, ok := rules["new_yuan"].(int); ok {
			promoYuan = yuanVal
		}
	}

	walletYuan := 0.0
	voucherYuan := 0.0
	if loggedIn {
		if u, err := model.GetUserById(userID, false); err == nil && u != nil {
			walletYuan = float64(u.Quota) / float64(common.QuotaPerUnit)
		}
		if pv, err := model.PersonalVouchers(userID); err == nil {
			if bal, ok := pv["balance"].(int64); ok && bal > 0 {
				voucherYuan = float64(bal) / float64(model.VoucherUnit)
			}
		}
	}

	captchaEnabled := sidecarService.GetOption("CaptchaEnabled") == "true"

	common.ApiSuccess(c, gin.H{
		"logged_in":            loggedIn,
		"limit":                GuestTrialLimit,
		"used":                 used,
		"remaining":            remaining,
		"active_count":         active,
		"ip_daily_remaining":   ipRemaining,
		"site_daily_remaining": siteRemaining,
		"default_model":        guestAllowedVideoModels[0],
		"models":               guestAllowedVideoModels,
		"image_limit":          GuestImageTrialLimit,
		"image_used":           imageUsed,
		"image_remaining":      imageRemaining,
		"image_default_model":  guestAllowedImageModels[0],
		"image_edit_model":     "minimax-h3-image",
		"image_models":         guestAllowedImageModels,
		"captcha_enabled":      captchaEnabled,
		"sms_enabled":          common.SMSEnabled,
		"promo_active":         promoActive,
		"promo_yuan":           promoYuan,
		"wallet_balance_yuan":  walletYuan,
		"voucher_balance_yuan": voucherYuan,
		"tasks":                tasks,
	})
}

type studioH3PluginsReq struct {
	TurboMode      string   `json:"turbo_mode,omitempty"`
	Upscale2x      *bool    `json:"upscale_2x,omitempty"`
	FaceRefine     *bool    `json:"face_refine,omitempty"`
	SeamCorrection *bool    `json:"seam_correction,omitempty"`
	LoraID         string   `json:"lora_id,omitempty"`
	LoraWeight     *float64 `json:"lora_weight,omitempty"`
}

type guestCreateVideoReq struct {
	SessionUserID      *int                `json:"session_user_id,omitempty"`
	MaxExpectedQuota   *int                `json:"max_expected_quota,omitempty"`
	MaxWalletPrecharge *int                `json:"max_wallet_precharge,omitempty"`
	Mode               string              `json:"mode,omitempty"`
	Model              string              `json:"model"`
	Prompt             string              `json:"prompt"`
	Image              string              `json:"image"`
	LastFrame          string              `json:"last_frame,omitempty"`
	ReferenceImages    []string            `json:"reference_images,omitempty"`
	AspectRatio        string              `json:"aspect_ratio"`
	Duration           int                 `json:"duration"`
	CameraPreset       string              `json:"camera_preset,omitempty"`
	NegativePrompt     string              `json:"negative_prompt,omitempty"`
	Seed               *int                `json:"seed,omitempty"`
	H3Plugins          *studioH3PluginsReq `json:"h3_plugins,omitempty"`
	Template           string              `json:"template"`
	Source             string              `json:"source"`
	UsedSample         bool                `json:"used_sample"`
}

func guestTrialError(c *gin.Context, status int, code, msg string) {
	c.JSON(status, gin.H{
		"success": false,
		"code":    code,
		"message": msg,
		"error": gin.H{
			"code":    code,
			"message": msg,
		},
	})
}

// CreateGuestVideo 游客 3 次免登试用 + 已登录用户免 API 密钥直调统一视频提交入口。
func CreateGuestVideo(c *gin.Context) {
	_ = model.ExpireStaleSubmittingGuestTrials(time.Now().Unix() - guestSubmittingExpire)

	var req guestCreateVideoReq
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "请求参数格式不正确")
		return
	}

	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		guestTrialError(c, http.StatusBadRequest, "prompt_required", "请选择运镜效果或输入画面描述")
		return
	}
	if len(req.Prompt) > 2000 {
		req.Prompt = req.Prompt[:2000]
	}

	req.Image = strings.TrimSpace(req.Image)
	if len(req.Image) > guestMaxImageDataLen {
		guestTrialError(c, http.StatusRequestEntityTooLarge, "image_too_large", "上传图片过大，请控制在 10MB 以内")
		return
	}

	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		modelName = guestAllowedVideoModels[0]
	}
	isCommercialModel := false
	if !guestAllowedModelSet[modelName] {
		if c.GetBool("studio_submission") {
			if _, ok := service.FindEnabledCommercialModel(modelName); ok {
				isCommercialModel = true
			}
		}
		if !isCommercialModel {
			if c.GetBool("studio_submission") {
				guestTrialError(c, http.StatusUnprocessableEntity, "unsupported_spec", "该模型暂未开放或不可用")
			} else {
				guestTrialError(c, http.StatusBadRequest, "model_not_allowed", "体验通道仅支持自有开源视频模型")
			}
			return
		}
	}

	aspectRatio := strings.TrimSpace(req.AspectRatio)
	size, ok := guestAspectRatioSizeMap[aspectRatio]
	if !ok {
		aspectRatio = "16:9"
		size = guestAspectRatioSizeMap[aspectRatio]
	}

	duration := 5
	if c.GetBool("studio_submission") {
		if req.Duration > 0 {
			duration = req.Duration
		}
	} else if req.Duration == 6 {
		duration = 6
	}

	template := strings.TrimSpace(req.Template)
	if len(template) > 64 {
		template = template[:64]
	}
	source := strings.TrimSpace(req.Source)
	if len(source) > 64 {
		source = source[:64]
	}

	guestID := ensureGuestID(c)
	userCache, loggedIn := resolveSessionUser(c)
	userAgent := truncateString(c.GetHeader("User-Agent"), 255)
	videoMode := "i2v"
	if len(req.ReferenceImages) > 0 {
		videoMode = "multi_ref"
	} else if req.Image != "" && strings.TrimSpace(req.LastFrame) != "" {
		videoMode = "first_last"
	} else if req.Image == "" {
		videoMode = "t2v"
	}

	if !loggedIn && c.GetInt("id") > 0 {
		guestTrialError(c, 403, "account_unavailable", "账户暂不可用")
		return
	}
	if !loggedIn && (c.GetBool("studio_submission") || strings.EqualFold(source, "studio")) {
		guestTrialError(c, http.StatusUnauthorized, "auth_required", "请先登录后再生成视频")
		return
	}
	if c.GetBool("studio_submission") {
		req.Template = template
		work := reserveStudioVideo(c, req, guestID)
		if work == nil {
			return
		}
		defer finishStudioVideo(c, work)
		source = "studio"
	}
	var placeholder *model.GuestTrialTask
	usingGroup := "default"

	if !loggedIn {
		// 游客模式硬锁 5 秒，严防超长视频白嫖
		duration = 5

		lock := getGuestLock(guestID)
		lock.Lock()

		// 校验前先同步当前设备的未完成任务，确保失败任务立即退还次数
		if prevRecords, err := model.ListGuestTrialTasks(guestID, 0, 10); err == nil {
			syncGuestTrialStatuses(prevRecords)
		}

		active, err := model.CountGuestActive(guestID)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if active > 0 {
			lock.Unlock()
			guestTrialError(c, http.StatusTooManyRequests, "guest_concurrent_limit", "当前已有视频正在生成中，请等待完成后继续")
			return
		}

		used, err := model.CountGuestUsed(guestID)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if used >= GuestTrialLimit {
			lock.Unlock()
			guestTrialError(c, http.StatusPaymentRequired, "guest_quota_exceeded", "您的 3 次免费体验已用完，请手机号一键登录继续使用")
			return
		}

		dayStart := guestTodayStartUnix()
		ipUsed, err := model.CountGuestIPUsedToday(c.ClientIP(), dayStart)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if ipUsed >= GuestIPDailyLimit {
			lock.Unlock()
			guestTrialError(c, http.StatusPaymentRequired, "guest_ip_limit_exceeded", "当前网络今日免登体验次数已达上限，请手机号一键登录领体验券继续")
			return
		}

		siteUsed, err := model.CountGuestSiteUsedToday(dayStart)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if siteUsed >= GuestSiteDailyLimit {
			lock.Unlock()
			guestTrialError(c, http.StatusServiceUnavailable, "guest_site_limit_exceeded", "今日免登体验名额已满，登录后可使用专属算力通道")
			return
		}

		placeholder = &model.GuestTrialTask{
			GuestID:      guestID,
			UserID:       0,
			Kind:         model.GuestTrialKindVideo,
			Mode:         videoMode,
			ClientIP:     c.ClientIP(),
			Source:       source,
			Template:     template,
			Model:        modelName,
			AspectRatio:  aspectRatio,
			UsedSample:   req.UsedSample,
			IsGuestTrial: true,
			UserAgent:    userAgent,
			Prompt:       req.Prompt,
			Status:       model.GuestTrialStatusSubmitting,
		}
		if err := placeholder.Insert(); err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "创建体验记录失败，请稍后重试")
			return
		}
		lock.Unlock()
	} else {
		usingGroup = userCache.Group
		if usingGroup == "" {
			usingGroup = "default"
		}
		placeholder = &model.GuestTrialTask{
			GuestID:      guestID,
			UserID:       userCache.Id,
			Kind:         model.GuestTrialKindVideo,
			Mode:         videoMode,
			ClientIP:     c.ClientIP(),
			Source:       source,
			Template:     template,
			Model:        modelName,
			AspectRatio:  aspectRatio,
			UsedSample:   req.UsedSample,
			IsGuestTrial: false,
			UserAgent:    userAgent,
			Prompt:       req.Prompt,
			Status:       model.GuestTrialStatusSubmitting,
		}
		if err := placeholder.Insert(); err != nil {
			guestTrialError(c, 503, "storage_error", "创建任务记录失败")
			return
		}
	}
	failPlaceholder := func(reason string) {
		if placeholder != nil && placeholder.ID > 0 {
			_ = model.UpdateGuestTrialTaskByID(placeholder.ID, map[string]any{
				"status":      model.GuestTrialStatusFailed,
				"fail_reason": reason,
			})
		}
	}

	// 重建纯净的转发请求体
	effectivePrompt := req.Prompt
	if preset := strings.TrimSpace(req.CameraPreset); preset != "" {
		if cue, ok := studioCameraPresetPrompts[preset]; ok && !strings.Contains(effectivePrompt, cue) {
			effectivePrompt = effectivePrompt + "。" + cue
		}
	}
	forwardPayload := map[string]any{
		"model":        modelName,
		"prompt":       effectivePrompt,
		"duration":     duration,
		"seconds":      strconv.Itoa(duration),
		"aspect_ratio": aspectRatio,
		"size":         size,
	}
	if len(req.ReferenceImages) > 0 {
		refs := make([]string, 0, len(req.ReferenceImages))
		for _, img := range req.ReferenceImages {
			refs = append(refs, strings.TrimSpace(img))
		}
		forwardPayload["reference_images"] = refs
	} else {
		if req.Image != "" {
			forwardPayload["image"] = req.Image
		}
		if lf := strings.TrimSpace(req.LastFrame); lf != "" {
			forwardPayload["last_frame"] = lf
			if isCommercialModel && req.Image != "" {
				forwardPayload["images"] = []string{req.Image, lf}
				forwardPayload["image_tail"] = lf
			}
		}
	}
	if req.Seed != nil {
		forwardPayload["seed"] = req.Seed
	}
	meta := map[string]any{}
	if neg := strings.TrimSpace(req.NegativePrompt); neg != "" {
		meta["negative_prompt"] = neg
	}
	if preset := strings.TrimSpace(req.CameraPreset); preset != "" {
		meta["camera_preset"] = preset
	}
	if plugins, ok := c.Get("studio_h3_plugins"); ok && plugins != nil {
		meta["h3_plugins"] = plugins
	}
	if len(meta) > 0 {
		forwardPayload["metadata"] = meta
	}
	cleanBody, err := common.Marshal(forwardPayload)
	if err != nil {
		failPlaceholder("序列化请求失败")
		guestTrialError(c, http.StatusInternalServerError, "marshal_failed", "请求构建失败")
		return
	}

	// 写入 BodyStorage 供 RelayTask 与 sora adaptor 复用
	common.CleanupBodyStorage(c)
	c.Set(common.KeyRequestBody, cleanBody)
	c.Request.Header.Set("Content-Type", "application/json")

	// 设置网关中继上下文
	c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
	c.Set("is_playground", true)
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())

	if loggedIn {
		userCache.WriteContext(c)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
		tempToken := &model.Token{
			UserId:         userCache.Id,
			Name:           "try-studio",
			Group:          usingGroup,
			UnlimitedQuota: true,
		}
		if err := middleware.SetupContextForToken(c, tempToken); err != nil {
			failPlaceholder(err.Error())
			return
		}
	} else {
		c.Set("guest_trial", true)
		c.Set("id", 0)
		c.Set("token_id", 0)
		c.Set("token_name", "guest-trial")
		c.Set("token_unlimited_quota", true)
		common.SetContextKey(c, constant.ContextKeyUserGroup, usingGroup)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, usingGroup)
	}

	// 选择可用视频渠道（自有 4090 严控 Sora/OpenAI 兼容渠道；商业模型允许 Kling/Vidu/Doubao 等视频渠道）
	channel, _, chErr := service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
		Ctx:        c,
		ModelName:  modelName,
		TokenGroup: usingGroup,
		Retry:      common.GetPointer(0),
	})
	channelTypeAllowed := true
	if c.GetBool("studio_submission") && channel != nil {
		if isCommercialModel {
			channelTypeAllowed = service.IsCommercialVideoChannelType(channel.Type)
		} else {
			channelTypeAllowed = channel.Type == constant.ChannelTypeSora || channel.Type == constant.ChannelTypeOpenAI
		}
	}
	if chErr != nil || channel == nil || !channelTypeAllowed {
		reason := "当前视频算力节点暂不可用，请稍后再试"
		if chErr != nil {
			reason = chErr.Error()
		}
		failPlaceholder(reason)
		guestTrialError(c, http.StatusServiceUnavailable, "channel_unavailable", "当前视频算力节点暂未在线或繁忙，本次不扣除体验次数，请稍后再试")
		return
	}
	if setupErr := middleware.SetupContextForSelectedChannel(c, channel, modelName); setupErr != nil {
		failPlaceholder(setupErr.Error())
		guestTrialError(c, http.StatusServiceUnavailable, "channel_setup_failed", "视频算力通道初始化失败，本次不扣除体验次数")
		return
	}

	RelayTask(c)

	submittedTaskID := c.GetString("submitted_task_id")
	if submittedTaskID == "" {
		failPlaceholder("上游提交失败，已退还本次体验次数")
		return
	}

	if placeholder != nil && placeholder.ID > 0 {
		_ = model.UpdateGuestTrialTaskByID(placeholder.ID, map[string]any{
			"task_id": submittedTaskID,
			"status":  model.GuestTrialStatusPending,
		})
	}
}

// GetGuestVideo 查询单个体验任务进度，同时返回实时剩余体验次数（失败自动退次后即时刷新）。
func GetGuestVideo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	taskID := strings.TrimSpace(c.Param("task_id"))
	if taskID == "" {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "缺少任务 ID")
		return
	}

	guestID := readGuestID(c)
	userCache, loggedIn := resolveSessionUser(c)
	userID := 0
	if loggedIn {
		userID = userCache.Id
	}

	rec, exist, err := model.GetGuestTrialTaskByTaskID(taskID)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "查询任务失败")
		return
	}
	if !exist || !canAccessGuestTrial(rec, guestID, userID) {
		guestTrialError(c, http.StatusNotFound, "task_not_found", "未找到该任务或无权查看")
		return
	}

	taskMap := syncGuestTrialStatuses([]*model.GuestTrialTask{rec})
	dtoItem := buildGuestTaskDTO(rec, taskMap[rec.TaskID])

	used, _ := model.CountGuestUsed(guestID)
	remaining := GuestTrialLimit - int(used)
	if remaining < 0 {
		remaining = 0
	}

	common.ApiSuccess(c, gin.H{
		"task":      dtoItem,
		"used":      used,
		"remaining": remaining,
		"limit":     GuestTrialLimit,
	})
}

// GetGuestVideoContent 按 guest_vid 或登录用户归属校验后流式代理 MP4 视频，不暴露上游地址。
func GetGuestVideoContent(c *gin.Context) {
	taskID := strings.TrimSpace(c.Param("task_id"))
	if taskID == "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "task_id is required")
		return
	}

	guestID := readGuestID(c)
	userCache, loggedIn := resolveSessionUser(c)
	userID := 0
	if loggedIn {
		userID = userCache.Id
	}

	rec, exist, err := model.GetGuestTrialTaskByTaskID(taskID)
	if err != nil {
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to query task")
		return
	}
	if !exist || !canAccessGuestTrial(rec, guestID, userID) {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}

	task, taskExist, err := model.GetByOnlyTaskId(taskID)
	if err != nil {
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to query task")
		return
	}
	if !taskExist || task == nil {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}
	if task.Status != model.TaskStatusSuccess {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Task is not completed yet, current status: %s", task.Status))
		return
	}

	// Prefer private archived copy when available so playback survives upstream 410 expiration.
	if service.StudioArchiveReadEnabled() {
		if work, found, wErr := model.GetStudioWorkByTaskID(taskID); wErr == nil && found && work != nil &&
			work.HiddenAt == 0 && work.ArchiveState == model.StudioArchiveReady && work.ObjectKey != "" &&
			(work.ExpiresAt == 0 || work.ExpiresAt > time.Now().Unix()) {
			if serveStudioArchivedObject(c, work.ObjectKey, "private, max-age=3600", true) {
				return
			}
		}
	}

	proxyVideoTask(c, task)
}

type guestFeedbackReq struct {
	TaskID   string `json:"task_id" binding:"required"`
	Feedback string `json:"feedback" binding:"required,oneof=like dislike"`
	Reason   string `json:"reason"`
}

// SubmitGuestFeedback 收集生成效果的 👍/👎 与原因标签，驱动后续模型与模板迭代。
func SubmitGuestFeedback(c *gin.Context) {
	var req guestFeedbackReq
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "反馈参数不正确")
		return
	}
	req.TaskID = strings.TrimSpace(req.TaskID)
	req.Reason = strings.TrimSpace(req.Reason)
	if len(req.Reason) > 128 {
		req.Reason = req.Reason[:128]
	}

	guestID := readGuestID(c)
	userCache, loggedIn := resolveSessionUser(c)
	userID := 0
	if loggedIn {
		userID = userCache.Id
	}

	rec, exist, err := model.GetGuestTrialTaskByTaskID(req.TaskID)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "保存反馈失败")
		return
	}
	if !exist || !canAccessGuestTrial(rec, guestID, userID) {
		guestTrialError(c, http.StatusNotFound, "task_not_found", "未找到对应作品")
		return
	}

	if err := model.UpdateGuestTrialTaskByID(rec.ID, map[string]any{
		"feedback":        req.Feedback,
		"feedback_reason": req.Reason,
	}); err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "保存反馈失败")
		return
	}

	common.ApiSuccess(c, gin.H{
		"task_id":         req.TaskID,
		"feedback":        req.Feedback,
		"feedback_reason": req.Reason,
	})
}

// ClaimGuestTasks 游客注册/登录后，将该浏览器此前生成的试用作品归属至登录账号。
func ClaimGuestTasks(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		guestTrialError(c, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	guestID := readGuestID(c)
	if guestID == "" {
		common.ApiSuccess(c, gin.H{"claimed": 0})
		return
	}
	claimed, err := model.ClaimGuestTrialTasks(guestID, userID)
	if err != nil {
		guestTrialError(c, http.StatusInternalServerError, "db_error", "同步历史作品失败")
		return
	}
	common.ApiSuccess(c, gin.H{"claimed": claimed})
}

type guestCreateImageReq struct {
	Model       string `json:"model"`
	Prompt      string `json:"prompt"`
	Image       string `json:"image"`
	AspectRatio string `json:"aspect_ratio"`
	Size        string `json:"size"`
	Template    string `json:"template"`
	Source      string `json:"source"`
	UsedSample  bool   `json:"used_sample"`
}

func truncateString(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func decodeGuestImageDataURL(dataURL string) ([]byte, string, string, error) {
	raw := strings.TrimSpace(dataURL)
	mimeType := "image/jpeg"
	ext := "jpg"
	payload := raw
	if strings.HasPrefix(raw, "data:") {
		parts := strings.SplitN(raw, ",", 2)
		if len(parts) != 2 {
			return nil, "", "", fmt.Errorf("参考图数据格式无效")
		}
		header := strings.ToLower(parts[0])
		payload = parts[1]
		switch {
		case strings.Contains(header, "image/png"):
			mimeType = "image/png"
			ext = "png"
		case strings.Contains(header, "image/webp"):
			mimeType = "image/webp"
			ext = "webp"
		default:
			mimeType = "image/jpeg"
			ext = "jpg"
		}
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return nil, "", "", fmt.Errorf("参考图编码无效，请重新上传")
		}
	}
	if len(data) == 0 {
		return nil, "", "", fmt.Errorf("参考图内容为空")
	}
	return data, mimeType, ext, nil
}

func generateGuestImageTaskID() string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return "img_" + hex.EncodeToString(buf)
}

// CreateGuestImage 游客 3 次免登图片生成 + 已登录用户免 API 密钥生图直调（支持纯提示词文生图与参考图图生图）。
func CreateGuestImage(c *gin.Context) {
	_ = model.ExpireStaleSubmittingGuestTrials(time.Now().Unix() - guestSubmittingExpire)

	var req guestCreateImageReq
	if err := c.ShouldBindJSON(&req); err != nil {
		guestTrialError(c, http.StatusBadRequest, "invalid_request", "请求参数格式不正确")
		return
	}

	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		guestTrialError(c, http.StatusBadRequest, "prompt_required", "请输入提示词或选择一个室内风格模板")
		return
	}
	if len(req.Prompt) > 2000 {
		req.Prompt = req.Prompt[:2000]
	}

	req.Image = strings.TrimSpace(req.Image)
	if len(req.Image) > guestMaxImageDataLen {
		guestTrialError(c, http.StatusRequestEntityTooLarge, "image_too_large", "上传参考图过大，请控制在 10MB 以内")
		return
	}
	isImageEdit := req.Image != ""

	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		if isImageEdit {
			modelName = "minimax-h3-image"
		} else {
			modelName = guestAllowedImageModels[0]
		}
	}
	if !guestAllowedImageModelSet[modelName] {
		guestTrialError(c, http.StatusBadRequest, "model_not_allowed", "体验通道仅支持自有开源图像模型")
		return
	}
	// 图生图参考编辑强制引导到支持参考图编辑的 minimax-h3-image
	if isImageEdit && modelName == "qwen-image-2.1-turbo" {
		modelName = "minimax-h3-image"
	}

	aspectRatio := strings.TrimSpace(req.AspectRatio)
	size, ok := guestImageAspectRatioSizeMap[aspectRatio]
	if !ok {
		aspectRatio = "16:9"
		size = guestImageAspectRatioSizeMap[aspectRatio]
	}

	template := strings.TrimSpace(req.Template)
	if len(template) > 64 {
		template = template[:64]
	}
	source := strings.TrimSpace(req.Source)
	if len(source) > 64 {
		source = source[:64]
	}

	guestID := ensureGuestID(c)
	userCache, loggedIn := resolveSessionUser(c)
	userAgent := truncateString(c.GetHeader("User-Agent"), 255)
	if !loggedIn && c.GetInt("id") > 0 {
		guestTrialError(c, 403, "account_unavailable", "账户暂不可用")
		return
	}
	if !loggedIn && (c.GetBool("studio_image_submission") || strings.EqualFold(source, "studio")) {
		guestTrialError(c, http.StatusUnauthorized, "auth_required", "请先登录后再生成图片")
		return
	}
	if c.GetBool("studio_image_submission") {
		source = "studio"
	}
	imageMode := "txt2img"
	if isImageEdit {
		imageMode = "img2img"
	}
	reqStartedAt := time.Now()

	imgTaskID := generateGuestImageTaskID()
	var placeholder *model.GuestTrialTask
	usingGroup := "default"

	if !loggedIn {
		lock := getGuestLock(guestID + ":image")
		lock.Lock()

		active, err := model.CountGuestActiveByKind(guestID, model.GuestTrialKindImage)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if active > 0 {
			lock.Unlock()
			guestTrialError(c, http.StatusTooManyRequests, "guest_concurrent_limit", "当前已有图片正在生成中，请等待完成")
			return
		}

		used, err := model.CountGuestUsedByKind(guestID, model.GuestTrialKindImage)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if used >= GuestImageTrialLimit {
			lock.Unlock()
			guestTrialError(c, http.StatusPaymentRequired, "guest_image_quota_exceeded", "您的 3 次免费生图体验已用完，请手机号一键登录领券继续")
			return
		}

		dayStart := guestTodayStartUnix()
		ipUsed, err := model.CountGuestIPUsedTodayByKind(c.ClientIP(), dayStart, model.GuestTrialKindImage)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if ipUsed >= GuestImageIPDailyLimit {
			lock.Unlock()
			guestTrialError(c, http.StatusPaymentRequired, "guest_ip_limit_exceeded", "当前网络今日免登生图次数已达上限，请手机号一键登录继续")
			return
		}

		siteUsed, err := model.CountGuestSiteUsedTodayByKind(dayStart, model.GuestTrialKindImage)
		if err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "系统繁忙，请稍后再试")
			return
		}
		if siteUsed >= GuestImageSiteDailyLimit {
			lock.Unlock()
			guestTrialError(c, http.StatusServiceUnavailable, "guest_site_limit_exceeded", "今日免登生图名额已满，登录后可使用专属算力通道")
			return
		}

		placeholder = &model.GuestTrialTask{
			GuestID:      guestID,
			UserID:       0,
			Kind:         model.GuestTrialKindImage,
			Mode:         imageMode,
			TaskID:       imgTaskID,
			ClientIP:     c.ClientIP(),
			Source:       source,
			Template:     template,
			Model:        modelName,
			AspectRatio:  aspectRatio,
			UsedSample:   req.UsedSample,
			IsGuestTrial: true,
			UserAgent:    userAgent,
			Prompt:       req.Prompt,
			Status:       model.GuestTrialStatusSubmitting,
		}
		if err := placeholder.Insert(); err != nil {
			lock.Unlock()
			guestTrialError(c, http.StatusInternalServerError, "db_error", "创建体验记录失败，请稍后重试")
			return
		}
		lock.Unlock()
	} else {
		usingGroup = userCache.Group
		if usingGroup == "" {
			usingGroup = "default"
		}
		placeholder = &model.GuestTrialTask{
			GuestID:      guestID,
			UserID:       userCache.Id,
			Kind:         model.GuestTrialKindImage,
			Mode:         imageMode,
			TaskID:       imgTaskID,
			ClientIP:     c.ClientIP(),
			Source:       source,
			Template:     template,
			Model:        modelName,
			AspectRatio:  aspectRatio,
			UsedSample:   req.UsedSample,
			IsGuestTrial: false,
			UserAgent:    userAgent,
			Prompt:       req.Prompt,
			Status:       model.GuestTrialStatusSubmitting,
		}
		_ = placeholder.Insert()
	}

	failPlaceholder := func(reason string) {
		if placeholder != nil && placeholder.ID > 0 {
			_ = model.UpdateGuestTrialTaskByID(placeholder.ID, map[string]any{
				"status":      model.GuestTrialStatusFailed,
				"fail_reason": reason,
			})
		}
	}

	// 按文生图 / 图生图构造转发给 Relay(RelayFormatOpenAIImage) 的标准请求
	common.CleanupBodyStorage(c)
	if isImageEdit {
		imgBytes, mimeType, ext, err := decodeGuestImageDataURL(req.Image)
		if err != nil {
			failPlaceholder(err.Error())
			guestTrialError(c, http.StatusBadRequest, "invalid_image", err.Error())
			return
		}
		var mpBuf bytes.Buffer
		writer := multipart.NewWriter(&mpBuf)
		_ = writer.WriteField("model", modelName)
		_ = writer.WriteField("prompt", req.Prompt)
		_ = writer.WriteField("size", size)
		_ = writer.WriteField("n", "1")
		_ = writer.WriteField("response_format", "b64_json")

		partHeader := make(textproto.MIMEHeader)
		partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image"; filename="reference.%s"`, ext))
		partHeader.Set("Content-Type", mimeType)
		part, err := writer.CreatePart(partHeader)
		if err != nil {
			failPlaceholder("构建图片表单失败")
			guestTrialError(c, http.StatusInternalServerError, "build_form_failed", "图片请求构建失败")
			return
		}
		if _, err := part.Write(imgBytes); err != nil {
			failPlaceholder("写入图片表单失败")
			guestTrialError(c, http.StatusInternalServerError, "build_form_failed", "图片请求构建失败")
			return
		}
		_ = writer.Close()

		mpBytes := mpBuf.Bytes()
		c.Request.URL.Path = "/v1/images/edits"
		c.Request.URL.RawQuery = ""
		c.Request.Body = io.NopCloser(bytes.NewReader(mpBytes))
		c.Request.ContentLength = int64(len(mpBytes))
		c.Request.MultipartForm = nil
		c.Request.PostForm = nil
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		c.Set("relay_mode", relayconstant.RelayModeImagesEdits)
	} else {
		genPayload := map[string]any{
			"model":           modelName,
			"prompt":          req.Prompt,
			"size":            size,
			"aspect_ratio":    aspectRatio,
			"n":               1,
			"response_format": "b64_json",
		}
		cleanBody, err := common.Marshal(genPayload)
		if err != nil {
			failPlaceholder("序列化请求失败")
			guestTrialError(c, http.StatusInternalServerError, "marshal_failed", "请求构建失败")
			return
		}
		c.Request.URL.Path = "/v1/images/generations"
		c.Request.URL.RawQuery = ""
		c.Set(common.KeyRequestBody, cleanBody)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("relay_mode", relayconstant.RelayModeImagesGenerations)
	}

	c.Set("is_playground", true)
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())

	if loggedIn {
		userCache.WriteContext(c)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
		tempToken := &model.Token{
			UserId:         userCache.Id,
			Name:           "try-image-studio",
			Group:          usingGroup,
			UnlimitedQuota: true,
		}
		if err := middleware.SetupContextForToken(c, tempToken); err != nil {
			failPlaceholder(err.Error())
			return
		}
	} else {
		c.Set("guest_trial", true)
		c.Set("id", 0)
		c.Set("token_id", 0)
		c.Set("token_name", "guest-image-trial")
		c.Set("token_unlimited_quota", true)
		common.SetContextKey(c, constant.ContextKeyUserGroup, usingGroup)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, usingGroup)
	}

	channel, _, chErr := service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
		Ctx:        c,
		ModelName:  modelName,
		TokenGroup: usingGroup,
		Retry:      common.GetPointer(0),
	})
	if chErr != nil || channel == nil {
		reason := "当前图像算力节点暂不可用，请稍后再试"
		if chErr != nil {
			reason = chErr.Error()
		}
		failPlaceholder(reason)
		guestTrialError(c, http.StatusServiceUnavailable, "channel_unavailable", "当前图像算力节点暂未在线或繁忙，本次不扣除体验次数，请稍后再试")
		return
	}
	if setupErr := middleware.SetupContextForSelectedChannel(c, channel, modelName); setupErr != nil {
		failPlaceholder(setupErr.Error())
		guestTrialError(c, http.StatusServiceUnavailable, "channel_setup_failed", "图像算力通道初始化失败，本次不扣除体验次数")
		return
	}

	// 将本次记录 ID 附在响应头，便于前端对生成结果提交 👍/👎 反馈
	c.Header("X-Guest-Task-Id", imgTaskID)
	c.Header("X-Guest-Model", modelName)
	c.Header("Access-Control-Expose-Headers", "X-Guest-Task-Id, X-Guest-Model")

	Relay(c, types.RelayFormatOpenAIImage)

	if c.Writer.Status() >= http.StatusBadRequest {
		failPlaceholder(fmt.Sprintf("图像生成失败（HTTP %d），已退还本次体验次数", c.Writer.Status()))
		return
	}

	if placeholder != nil && placeholder.ID > 0 {
		completedAt := time.Now().Unix()
		durationMs := time.Since(reqStartedAt).Milliseconds()
		_ = model.UpdateGuestTrialTaskByID(placeholder.ID, map[string]any{
			"status":       model.GuestTrialStatusCompleted,
			"completed_at": completedAt,
			"duration_ms":  durationMs,
		})
	}
}
