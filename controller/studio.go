package controller

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/storage"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	studioMaxRefImages      = 9
	studioMaxTotalImageData = 48 * 1024 * 1024
)

var studioLoggedDurations = []int{5, 6, 8, 10}

var studioCameraPresetPrompts = map[string]string{
	"static":    "固定机位，画面结构与垂直线条保持稳定",
	"dolly_in":  "镜头平稳缓慢向前推进",
	"dolly_out": "镜头平稳缓慢向后拉远",
	"pan_left":  "镜头沿水平方向平稳向左横移",
	"pan_right": "镜头沿水平方向平稳向右横移",
	"orbit_360": "镜头围绕主体平稳 360 度环绕运镜",
	"low_angle": "低机位仰拍缓慢推进，增强主体气场",
	"aerial_up": "高空航拍长镜头平稳向上拉升展现宏大视野",
}

// Session authentication is optional only for actual guests. Never convert a
// disabled user or failed account lookup into a free submission.
func StudioSession(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if c.GetInt("id") > 0 {
		if _, ok := resolveSessionUser(c); !ok {
			guestTrialError(c, 403, "account_unavailable", "当前账户不可用，请重新登录")
			c.Abort()
			return
		}
	}
	c.Next()
}

type studioOffer struct {
	Model                  string   `json:"model"`
	QuotaPerSecond         int      `json:"quota_per_second"`
	ReferenceYuanPerSecond float64  `json:"reference_yuan_per_second,omitempty"`
	QuotaPerCall           int      `json:"quota_per_call,omitempty"`
	PricingMode            string   `json:"pricing_mode,omitempty"`
	VoucherQuota           int      `json:"voucher_quota"`
	Durations              []int    `json:"durations"`
	Modes                  []string `json:"modes"`
	Tier                   string   `json:"tier,omitempty"`
	Provider               string   `json:"provider,omitempty"`
	Label                  string   `json:"label,omitempty"`
	Badge                  string   `json:"badge,omitempty"`
	Desc                   string   `json:"desc,omitempty"`
	Specs                  []string `json:"specs,omitempty"`
}

type studioWorkParams struct {
	CameraPreset   string              `json:"camera_preset,omitempty"`
	NegativePrompt string              `json:"negative_prompt,omitempty"`
	Seed           *int                `json:"seed,omitempty"`
	H3Plugins      *studioH3PluginsReq `json:"h3_plugins,omitempty"`
	HasLastFrame   bool                `json:"has_last_frame,omitempty"`
	RefImageCount  int                 `json:"ref_image_count,omitempty"`
}

func studioModelModes(name string) []string {
	if name == "minimax-h3-ref" {
		return []string{"t2v", "multi_ref"}
	}
	return []string{"t2v", "i2v", "first_last"}
}

func studioAllowedDuration(uid, duration int) bool {
	if uid == 0 {
		return duration == 5
	}
	return slices.Contains(studioLoggedDurations, duration)
}

func isStudioH3Model(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "minimax-h3") || strings.Contains(lower, "hailuo-h3")
}

func studioModelOffer(c *gin.Context, uid int, group, name string) (studioOffer, bool, error) {
	durations := []int{5}
	if uid > 0 {
		durations = studioLoggedDurations
	}
	offer := studioOffer{
		Model:       name,
		PricingMode: service.StudioPricingFixedPerSecond,
		Durations:   durations,
		Modes:       studioModelModes(name),
		Tier:        "self_hosted",
	}
	if uid == 0 {
		// Public list price only. Guest trials still consume no wallet quota.
		if rate, ok := ratio_setting.GetModelPrice(name, false); ok && rate > 0 {
			offer.ReferenceYuanPerSecond = rate
		}
		return offer, true, nil
	}
	price, err := helper.ModelPriceHelperPerCall(c, &relaycommon.RelayInfo{OriginModelName: name, UserId: uid, UserGroup: group, UsingGroup: group})
	if err != nil || !price.UsePrice || price.Quota < 0 || common.StringsContains(constant.TaskPricePatches, name) {
		return offer, false, nil
	}
	offer.QuotaPerSecond = price.Quota
	offer.VoucherQuota, err = model.VoucherBalanceFor(uid, name)
	return offer, true, err
}

func studioCommercialOffer(c *gin.Context, uid int, group string, cm service.StudioCommercialModel) (studioOffer, bool, error) {
	offer := studioOffer{
		Model:       cm.Model,
		PricingMode: cm.PricingMode,
		Durations:   cm.Durations,
		Modes:       cm.Modes,
		Tier:        "commercial",
		Provider:    cm.Provider,
		Label:       cm.Label,
		Badge:       cm.Badge,
		Desc:        cm.Desc,
		Specs:       cm.Specs,
	}
	if uid == 0 {
		return offer, false, nil
	}
	price, err := helper.ModelPriceHelperPerCall(c, &relaycommon.RelayInfo{OriginModelName: cm.Model, UserId: uid, UserGroup: group, UsingGroup: group})
	if err != nil || price.Quota < 0 || common.StringsContains(constant.TaskPricePatches, cm.Model) {
		return offer, false, nil
	}
	if cm.PricingMode == service.StudioPricingPostUsage {
		if !price.UsePrice && price.ModelRatio <= 0 {
			return offer, false, nil
		}
		offer.QuotaPerCall = price.Quota
	} else {
		if !price.UsePrice {
			return offer, false, nil
		}
		if cm.PricingMode == service.StudioPricingFixedPerSecond {
			offer.QuotaPerSecond = price.Quota
		} else {
			offer.QuotaPerCall = price.Quota
		}
	}
	offer.VoucherQuota, err = model.VoucherBalanceFor(uid, cm.Model)
	return offer, true, err
}

func studioPriceChanged(c *gin.Context) {
	res := gin.H{"success": false, "code": "PRICE_CHANGED", "message": model.ErrStudioPriceChanged.Error()}
	if work, ok := c.Get("studio_work"); ok {
		w := work.(*model.StudioWork)
		group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		var offer studioOffer
		var valid bool
		var err error
		if guestAllowedModelSet[w.Model] {
			offer, valid, err = studioModelOffer(c, w.UserID, group, w.Model)
		} else if cm, ok := service.FindEnabledCommercialModel(w.Model); ok {
			offer, valid, err = studioCommercialOffer(c, w.UserID, group, cm)
		}
		if valid && err == nil {
			total := offer.QuotaPerSecond * w.Duration
			if offer.PricingMode != service.StudioPricingFixedPerSecond && offer.QuotaPerCall > 0 {
				total = offer.QuotaPerCall
			}
			voucher := min(total, offer.VoucherQuota)
			res["data"] = gin.H{"total_quota": total, "voucher_quota": voucher, "wallet_quota": total - voucher}
		}
	}
	c.JSON(http.StatusConflict, res)
}

func StudioCatalog(c *gin.Context) {
	user, logged := resolveSessionUser(c)
	if !logged && c.GetInt("id") > 0 {
		guestTrialError(c, 403, "account_unavailable", "账户暂不可用")
		return
	}
	group := "default"
	if logged && user.Group != "" {
		group = user.Group
	}
	ensureGuestID(c)
	uid := c.GetInt("id")
	enabled := model.GetGroupEnabledModels(group)
	offers := make([]studioOffer, 0, len(guestAllowedVideoModels)+6)
	// Always keep self-hosted 4090 models first so commercial models never become the default choice.
	for _, name := range guestAllowedVideoModels {
		if (name == "minimax-h3-ref" && uid == 0) || !slices.Contains(enabled, name) {
			continue
		}
		offer, valid, err := studioModelOffer(c, uid, group, name)
		if err != nil {
			guestTrialError(c, 503, "balance_unavailable", "暂时无法核对抵扣金额")
			return
		}
		if valid {
			offers = append(offers, offer)
		}
	}
	if uid > 0 {
		for _, cm := range service.GetEnabledCommercialModels() {
			if guestAllowedModelSet[cm.Model] || !slices.Contains(enabled, cm.Model) {
				continue
			}
			offer, valid, err := studioCommercialOffer(c, uid, group, cm)
			if err != nil {
				guestTrialError(c, 503, "balance_unavailable", "暂时无法核对抵扣金额")
				return
			}
			if valid {
				offers = append(offers, offer)
			}
		}
	}
	userQuota := 0
	if uid > 0 {
		if q, err := model.GetUserQuota(uid, false); err == nil {
			userQuota = q
		}
	}
	common.ApiSuccess(c, gin.H{"user_id": uid, "user_quota": userQuota, "quota_per_unit": common.QuotaPerUnit, "offers": offers})
}

func CreateStudioVideo(c *gin.Context) {
	if c.ContentType() != "application/json" || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		guestTrialError(c, 403, "invalid_request", "请从本站发起创作")
		return
	}
	if _, logged := resolveSessionUser(c); !logged {
		guestTrialError(c, http.StatusUnauthorized, "auth_required", "请先登录后再生成视频")
		return
	}
	c.Set("studio_submission", true)
	CreateGuestVideo(c)
}

func CreateStudioImage(c *gin.Context) {
	if c.ContentType() != "application/json" || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		guestTrialError(c, 403, "invalid_request", "请从本站发起创作")
		return
	}
	if _, logged := resolveSessionUser(c); !logged {
		guestTrialError(c, http.StatusUnauthorized, "auth_required", "请先登录后再生成图片")
		return
	}
	c.Set("studio_image_submission", true)
	CreateGuestImage(c)
}

func validateStudioImageDataURL(raw string) bool {
	if len(raw) > guestMaxImageDataLen {
		return false
	}
	data, mime, _, err := decodeGuestImageDataURL(raw)
	return err == nil && http.DetectContentType(data) == mime
}

func normalizeStudioH3Plugins(modelName string, raw *studioH3PluginsReq) (*studioH3PluginsReq, bool) {
	if raw == nil {
		return nil, true
	}
	if !isStudioH3Model(modelName) {
		return nil, false
	}
	clean := &studioH3PluginsReq{
		TurboMode:      strings.TrimSpace(raw.TurboMode),
		Upscale2x:      raw.Upscale2x,
		FaceRefine:     raw.FaceRefine,
		SeamCorrection: raw.SeamCorrection,
		LoraID:         strings.TrimSpace(raw.LoraID),
		LoraWeight:     raw.LoraWeight,
	}
	if clean.TurboMode != "" && clean.TurboMode != "off" && clean.TurboMode != "4step" && clean.TurboMode != "8step" {
		return nil, false
	}
	if len(clean.LoraID) > 64 {
		return nil, false
	}
	if clean.LoraWeight != nil && (*clean.LoraWeight < 0.1 || *clean.LoraWeight > 1.5) {
		return nil, false
	}
	if clean.TurboMode == "" && clean.Upscale2x == nil && clean.FaceRefine == nil && clean.SeamCorrection == nil && clean.LoraID == "" && clean.LoraWeight == nil {
		return nil, true
	}
	return clean, true
}

func reserveStudioVideo(c *gin.Context, req guestCreateVideoReq, guestID string) *model.StudioWork {
	uid := c.GetInt("id")
	if uid <= 0 {
		guestTrialError(c, http.StatusUnauthorized, "auth_required", "请先登录后再生成视频")
		return nil
	}
	key, err := uuid.Parse(c.GetHeader("Idempotency-Key"))
	if err != nil || key == uuid.Nil || req.SessionUserID == nil || *req.SessionUserID != uid {
		guestTrialError(c, 409, "session_changed", "创作会话已变化，请刷新后确认")
		return nil
	}
	if req.MaxExpectedQuota == nil || req.MaxWalletPrecharge == nil || *req.MaxExpectedQuota < 0 || *req.MaxWalletPrecharge < 0 || *req.MaxWalletPrecharge > *req.MaxExpectedQuota {
		guestTrialError(c, 422, "missing_price", "请重新确认价格")
		return nil
	}
	isSelfHosted := guestAllowedModelSet[req.Model]
	commercialCfg, isCommercial := service.FindEnabledCommercialModel(req.Model)
	if !isSelfHosted && !isCommercial {
		guestTrialError(c, 422, "unsupported_spec", "该模型暂未开放或不可用")
		return nil
	}
	if isCommercial && uid == 0 {
		guestTrialError(c, 401, "auth_required", "商业视频模型需登录后使用")
		return nil
	}
	durationOK := studioAllowedDuration(uid, req.Duration)
	if isCommercial {
		durationOK = slices.Contains(commercialCfg.Durations, req.Duration)
	}
	if _, ok := guestAspectRatioSizeMap[req.AspectRatio]; !ok || !durationOK {
		guestTrialError(c, 422, "unsupported_spec", "该模型、画幅或时长暂不可用")
		return nil
	}
	if req.Model == "minimax-h3-ref" && uid == 0 {
		guestTrialError(c, 401, "auth_required", "多图参考模型需登录后使用")
		return nil
	}

	req.LastFrame = strings.TrimSpace(req.LastFrame)
	req.CameraPreset = strings.TrimSpace(req.CameraPreset)
	req.NegativePrompt = strings.TrimSpace(req.NegativePrompt)
	if len(req.NegativePrompt) > 500 {
		req.NegativePrompt = req.NegativePrompt[:500]
	}
	if req.CameraPreset != "" {
		if _, ok := studioCameraPresetPrompts[req.CameraPreset]; !ok {
			guestTrialError(c, 422, "unsupported_camera", "暂不支持该运镜预设")
			return nil
		}
	}
	if req.Seed != nil && (*req.Seed < 0 || *req.Seed > 2147483647) {
		guestTrialError(c, 422, "invalid_seed", "随机种子需为 0 到 2147483647 的整数")
		return nil
	}

	h3Plugins, ok := normalizeStudioH3Plugins(req.Model, req.H3Plugins)
	if !ok {
		guestTrialError(c, 422, "unsupported_plugins", "当前模型暂不支持该插件配置")
		return nil
	}

	if uid == 0 && (req.LastFrame != "" || len(req.ReferenceImages) > 0 || h3Plugins != nil) {
		guestTrialError(c, 401, "auth_required", "首尾帧、多图参考及高级插件需登录后使用")
		return nil
	}

	if len(req.ReferenceImages) > 0 {
		if req.Model != "minimax-h3-ref" {
			guestTrialError(c, 422, "unsupported_spec", "仅 MiniMax H3 Ref 模型支持多图参考")
			return nil
		}
		if len(req.ReferenceImages) > studioMaxRefImages {
			guestTrialError(c, 422, "too_many_images", "最多上传 9 张参考图")
			return nil
		}
		totalBytes := 0
		for _, rawImg := range req.ReferenceImages {
			img := strings.TrimSpace(rawImg)
			totalBytes += len(img)
			if totalBytes > studioMaxTotalImageData || !validateStudioImageDataURL(img) {
				guestTrialError(c, 422, "invalid_image", "请上传有效的参考图片，且总大小不超过限制")
				return nil
			}
		}
	} else {
		if req.Image != "" && !validateStudioImageDataURL(req.Image) {
			guestTrialError(c, 422, "invalid_image", "请上传有效的首帧参考图片")
			return nil
		}
		if req.LastFrame != "" {
			if req.Model == "minimax-h3-ref" || req.Image == "" {
				guestTrialError(c, 422, "unsupported_spec", "首尾帧生成需先上传首帧且使用常规视频模型")
				return nil
			}
			if !validateStudioImageDataURL(req.LastFrame) {
				guestTrialError(c, 422, "invalid_image", "请上传有效的尾帧参考图片")
				return nil
			}
		}
	}

	mode := "t2v"
	if len(req.ReferenceImages) > 0 {
		mode = "multi_ref"
	} else if req.Image != "" && req.LastFrame != "" {
		mode = "first_last"
	} else if req.Image != "" {
		mode = "i2v"
	}
	if isCommercial && !slices.Contains(commercialCfg.Modes, mode) {
		guestTrialError(c, 422, "unsupported_spec", "该商业模型暂不支持当前创作模式")
		return nil
	}

	params := studioWorkParams{
		CameraPreset:   req.CameraPreset,
		NegativePrompt: req.NegativePrompt,
		Seed:           req.Seed,
		H3Plugins:      h3Plugins,
		HasLastFrame:   req.LastFrame != "",
		RefImageCount:  len(req.ReferenceImages),
	}
	paramsJSON := ""
	if params.CameraPreset != "" || params.NegativePrompt != "" || params.Seed != nil || params.H3Plugins != nil || params.HasLastFrame || params.RefImageCount > 0 {
		encoded, mErr := common.Marshal(params)
		if mErr != nil {
			guestTrialError(c, 400, "invalid_request", "无法序列化创作参数")
			return nil
		}
		paramsJSON = string(encoded)
	}

	scope := "g:" + guestID
	if uid > 0 {
		scope = fmt.Sprintf("u:%d", uid)
		guestID = ""
	}
	raw, err := common.Marshal(req)
	if err != nil {
		guestTrialError(c, 400, "invalid_request", "无法解析创作参数")
		return nil
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	w := &model.StudioWork{
		SubmitterScope: scope, GuestID: guestID, UserID: uid,
		RequestID: key.String(), RequestHash: digest, TemplateKey: req.Template,
		Mode: mode, Model: req.Model, Duration: req.Duration, AspectRatio: req.AspectRatio,
		Prompt: req.Prompt, HasImage: req.Image != "" || len(req.ReferenceImages) > 0,
		ParamsJSON: paramsJSON,
	}
	fresh, err := w.Reserve()
	if err != nil {
		guestTrialError(c, 503, "storage_error", "无法登记创作任务")
		return nil
	}
	if !fresh {
		if w.UserID != uid || w.RequestHash != digest {
			guestTrialError(c, 409, "request_conflict", "该请求已被使用")
			return nil
		}
		if w.SubmitStatus == "rejected" {
			guestTrialError(c, 409, "rejected", "原提交已被拒绝，请重新创建")
			return nil
		}
		c.JSON(http.StatusOK, gin.H{"request_id": w.RequestID, "submit_status": w.SubmitStatus, "task_id": w.TaskID})
		return nil
	}
	c.Set("studio_work", w)
	c.Set("studio_cash_limit", *req.MaxWalletPrecharge)
	c.Set("studio_total_limit", *req.MaxExpectedQuota)
	if isCommercial && commercialCfg.PricingMode == service.StudioPricingPostUsage {
		c.Set("studio_allow_post_usage", true)
	}
	if h3Plugins != nil {
		c.Set("studio_h3_plugins", h3Plugins)
	}
	return w
}

func finishStudioVideo(c *gin.Context, w *model.StudioWork) {
	id := c.GetString("submitted_task_id")
	state := "rejected"
	if id != "" {
		state = "accepted"
	} else if c.GetBool("studio_persistence_failed") {
		state = "uncertain"
	}
	if err := w.Finish(state, id); err != nil {
		common.SysError(fmt.Sprintf("studio request %s reconciliation required: %v", w.RequestID, err))
		state = "uncertain"
	} else if state == "accepted" && w.TemplateKey != "" {
		model.IncrementStudioTemplateUseCount(w.TemplateKey)
	}
	if c.Writer.Written() {
		return
	}
	if state == "accepted" {
		c.JSON(http.StatusOK, gin.H{"request_id": w.RequestID, "submit_status": state, "task_id": id})
	} else {
		guestTrialError(c, http.StatusServiceUnavailable, state, "暂时无法确认任务状态，请查看创作记录")
	}
}

func StudioWorks(c *gin.Context) {
	uid := c.GetInt("id")
	requestID := strings.TrimSpace(c.Query("request_id"))
	if requestID != "" {
		key, err := uuid.Parse(requestID)
		if err != nil {
			guestTrialError(c, 400, "invalid_request", "无效的请求编号")
			return
		}
		requestID = key.String()
	}
	limit := 50
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			limit = n
		}
	}
	offset := 0
	if rawOffset := strings.TrimSpace(c.Query("offset")); rawOffset != "" {
		if n, err := strconv.Atoi(rawOffset); err == nil && n >= 0 {
			offset = n
		}
	}
	rows, err := model.QueryStudioWorks(model.StudioWorkQuery{
		UserID:       uid,
		GuestID:      readGuestID(c),
		RequestID:    requestID,
		Query:        strings.TrimSpace(c.Query("q")),
		ArchiveState: strings.TrimSpace(c.Query("archive_state")),
		Limit:        limit,
		Offset:       offset,
	})
	if err != nil {
		guestTrialError(c, 503, "storage_error", "任务列表加载失败")
		return
	}
	ids := make([]any, 0, len(rows))
	for _, w := range rows {
		if w.TaskID != nil {
			ids = append(ids, *w.TaskID)
		}
	}
	tasks := map[string]*model.Task{}
	if len(ids) > 0 {
		list, err := model.StudioTaskProgress(uid, ids)
		if err != nil {
			guestTrialError(c, 503, "storage_error", "任务进度加载失败")
			return
		}
		for i := range list {
			tasks[list[i].TaskID] = &list[i]
		}
	}
	archiveReadEnabled := service.StudioArchiveReadEnabled()
	archiveWriteEnabled := service.StudioArchiveWriteEnabled()
	now := time.Now().Unix()

	results := make([]gin.H, 0, len(rows))
	for _, w := range rows {
		state := w.SubmitStatus
		if state == "submitting" && w.UpdatedAt < now-guestSubmittingExpire {
			state = "uncertain"
		}
		mode := w.Mode
		if mode == "" {
			if w.HasImage {
				mode = "i2v"
			} else {
				mode = "t2v"
			}
		}
		archiveState := w.ArchiveState
		if archiveState == model.StudioArchiveReady && w.ExpiresAt > 0 && w.ExpiresAt <= now {
			archiveState = model.StudioArchiveExpired
		}
		item := gin.H{
			"request_id":      w.RequestID,
			"submit_status":   state,
			"mode":            mode,
			"model":           w.Model,
			"prompt":          w.Prompt,
			"duration":        w.Duration,
			"aspect_ratio":    w.AspectRatio,
			"has_image":       w.HasImage,
			"created_at":      w.CreatedAt,
			"status":          state,
			"archive_enabled": archiveWriteEnabled || archiveReadEnabled,
		}
		if w.ParamsJSON != "" {
			var params studioWorkParams
			if err := common.UnmarshalJsonStr(w.ParamsJSON, &params); err == nil {
				item["params"] = params
			}
		}
		if w.TaskID != nil {
			id := *w.TaskID
			item["task_id"] = id
			task := tasks[id]
			if task != nil {
				item["status"] = task.Status.ToVideoStatus()
				item["progress"] = parseTaskProgressNum(task.Progress)
				if task.Status == model.TaskStatusSuccess {
					if archiveState == "" && archiveWriteEnabled {
						archiveState = model.StudioArchivePending
						service.EnqueueStudioArchiveByWorkID(w.ID)
					}
					if archiveState != model.StudioArchiveExpired {
						item["video_url"] = "/api/studio/works/" + w.RequestID + "/content"
					}
					item["quota"] = task.Quota
				}
			} else if archiveState == model.StudioArchiveReady {
				item["status"] = "completed"
				item["video_url"] = "/api/studio/works/" + w.RequestID + "/content"
			} else {
				item["status"] = "uncertain"
			}
		}
		if archiveState != "" {
			item["archive_state"] = archiveState
		}
		if w.FileSizeBytes > 0 {
			item["file_size_bytes"] = w.FileSizeBytes
		}
		if archiveState == model.StudioArchiveReady && w.ExpiresAt > 0 {
			item["expires_at"] = w.ExpiresAt
		}
		if archiveState == model.StudioArchiveReady && archiveReadEnabled && w.CoverObjectKey != "" {
			item["cover_url"] = "/api/studio/works/" + w.RequestID + "/cover"
		}
		if w.RetryCount > 0 {
			item["retry_count"] = w.RetryCount
		}
		if w.ArchiveError != "" && (archiveState == model.StudioArchiveFailed || (archiveState == model.StudioArchiveReady && w.CoverObjectKey == "")) {
			item["archive_error"] = w.ArchiveError
		}
		results = append(results, item)
	}
	common.ApiSuccess(c, results)
}

func resolveOwnedStudioWork(c *gin.Context, rawID string) (*model.StudioWork, bool) {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return nil, false
	}
	uid := c.GetInt("id")
	guestID := readGuestID(c)
	work, ok, err := model.GetStudioWorkByRequestID(id, uid, guestID)
	if err != nil || !ok || !model.CanAccessStudioWork(work, uid, guestID) {
		return nil, false
	}
	return work, true
}

// StudioWorkContent serves an archived video from private storage with HTTP 206 Range support,
// falling back seamlessly to upstream proxy streaming while archiving is pending or disabled.
func StudioWorkContent(c *gin.Context) {
	work, ok := resolveOwnedStudioWork(c, c.Param("id"))
	if !ok {
		videoProxyError(c, http.StatusNotFound, "not_found", "作品不存在或无权访问")
		return
	}

	now := time.Now().Unix()
	if work.ArchiveState == model.StudioArchiveExpired ||
		(work.ArchiveState == model.StudioArchiveReady && work.ExpiresAt > 0 && work.ExpiresAt <= now) {
		videoProxyError(c, http.StatusGone, "video_expired", "作品已超过保存期限并清理")
		return
	}

	wantDownload := c.Query("download") == "1" || c.Query("download") == "true"
	if wantDownload {
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, buildStudioDownloadFilename(work)))
	}

	if service.StudioArchiveReadEnabled() && work.ObjectKey != "" && work.ArchiveState != model.StudioArchiveExpired {
		if serveStudioArchivedObject(c, work.ObjectKey, "private, max-age=3600", true) {
			return
		}
		// Archived object unexpectedly missing; attempt fallback to upstream only if task still exists.
	}

	if work.TaskID == nil || *work.TaskID == "" {
		videoProxyError(c, http.StatusNotFound, "not_found", "作品尚未生成完成")
		return
	}
	task, exists, err := model.GetByOnlyTaskId(*work.TaskID)
	if err != nil || !exists || task == nil {
		videoProxyError(c, http.StatusNotFound, "not_found", "未找到关联任务")
		return
	}
	if task.Status != model.TaskStatusSuccess {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "作品尚未生成完成")
		return
	}
	proxyVideoTaskPrivate(c, task)
}

// StudioWorkCover serves the extracted private cover JPEG for an owned archived work.
func StudioWorkCover(c *gin.Context) {
	work, ok := resolveOwnedStudioWork(c, c.Param("id"))
	if !ok {
		videoProxyError(c, http.StatusNotFound, "not_found", "作品不存在或无权访问")
		return
	}
	now := time.Now().Unix()
	if work.ArchiveState == model.StudioArchiveExpired ||
		(work.ArchiveState == model.StudioArchiveReady && work.ExpiresAt > 0 && work.ExpiresAt <= now) {
		videoProxyError(c, http.StatusGone, "video_expired", "作品封面已过期清理")
		return
	}
	if !service.StudioArchiveReadEnabled() || work.ArchiveState != model.StudioArchiveReady || work.CoverObjectKey == "" {
		videoProxyError(c, http.StatusNotFound, "not_found", "暂无可用封面")
		return
	}
	if !serveStudioArchivedObject(c, work.CoverObjectKey, "private, max-age=86400", false) {
		videoProxyError(c, http.StatusNotFound, "not_found", "暂无可用封面")
	}
}

// DeleteStudioWork soft-hides a work for its owner and schedules async deletion of archived files,
// preserving tasks, billing records, and idempotency keys intact.
func DeleteStudioWork(c *gin.Context) {
	if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		guestTrialError(c, 403, "invalid_request", "请从本站发起操作")
		return
	}
	work, ok := resolveOwnedStudioWork(c, c.Param("id"))
	if !ok {
		guestTrialError(c, 404, "not_found", "作品不存在或无权删除")
		return
	}
	hidden, err := model.SoftHideStudioWork(work.ID, time.Now().Unix())
	if err != nil {
		guestTrialError(c, 503, "storage_error", "删除作品失败，请稍后重试")
		return
	}
	if !hidden {
		guestTrialError(c, 404, "not_found", "作品已被删除")
		return
	}
	service.DeleteStudioArchiveObjectsAsync(work.ObjectKey, work.CoverObjectKey)
	common.ApiSuccess(c, gin.H{"request_id": work.RequestID, "deleted": true})
}

// RetryStudioWorkArchive resets a failed or cover-missing archived work and re-enqueues archiving.
func RetryStudioWorkArchive(c *gin.Context) {
	if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		guestTrialError(c, 403, "invalid_request", "请从本站发起操作")
		return
	}
	if !service.StudioArchiveWriteEnabled() {
		guestTrialError(c, 503, "archive_disabled", "当前未开启作品归档存储")
		return
	}
	work, ok := resolveOwnedStudioWork(c, c.Param("id"))
	if !ok {
		guestTrialError(c, 404, "not_found", "作品不存在或无权操作")
		return
	}
	if work.ArchiveState == model.StudioArchiveExpired {
		guestTrialError(c, 410, "video_expired", "作品已过期清理，无法重新归档")
		return
	}
	if work.TaskID == nil || *work.TaskID == "" {
		guestTrialError(c, 400, "not_ready", "作品尚未生成完成")
		return
	}
	task, exists, err := model.GetByOnlyTaskId(*work.TaskID)
	if err != nil || !exists || task == nil || task.Status != model.TaskStatusSuccess {
		guestTrialError(c, 400, "not_ready", "作品尚未生成完成")
		return
	}
	reset, err := model.ResetStudioWorkArchiveForRetry(work.ID, time.Now().Unix())
	if err != nil {
		guestTrialError(c, 503, "storage_error", "无法重试归档，请稍后重试")
		return
	}
	if !reset {
		common.ApiSuccess(c, gin.H{"request_id": work.RequestID, "archive_state": work.ArchiveState})
		return
	}
	service.EnqueueStudioArchiveByWorkID(work.ID)
	common.ApiSuccess(c, gin.H{"request_id": work.RequestID, "archive_state": model.StudioArchivePending})
}

func serveStudioArchivedObject(c *gin.Context, key string, cacheControl string, allowRange bool) bool {
	rangeHeader := ""
	if allowRange {
		rangeHeader = strings.TrimSpace(c.GetHeader("Range"))
	}
	res, err := service.OpenStudioArchiveObject(c.Request.Context(), key, rangeHeader)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidRange) {
			c.Header("Accept-Ranges", "bytes")
			c.Status(http.StatusRequestedRangeNotSatisfiable)
			return true
		}
		return false
	}
	defer res.Body.Close()

	if res.ContentType != "" {
		c.Header("Content-Type", res.ContentType)
	}
	if allowRange {
		c.Header("Accept-Ranges", "bytes")
	}
	if res.ContentLength >= 0 {
		c.Header("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	if cacheControl != "" {
		c.Header("Cache-Control", cacheControl)
	}
	if res.ETag != "" {
		c.Header("ETag", res.ETag)
	}

	if res.Partial {
		c.Header("Content-Range", fmt.Sprintf("bytes %d-%d/%d", res.Start, res.End, res.TotalSize))
		c.Status(http.StatusPartialContent)
	} else {
		c.Status(http.StatusOK)
	}
	if c.Request.Method == http.MethodHead {
		return true
	}
	if _, copyErr := io.Copy(c.Writer, res.Body); copyErr != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("Failed to stream archived object %s: %v", key, copyErr))
	}
	return true
}

func buildStudioDownloadFilename(w *model.StudioWork) string {
	cleanModel := sanitizeFilenameToken(w.Model)
	if cleanModel == "" {
		cleanModel = "video"
	}
	shortID := sanitizeFilenameToken(w.RequestID)
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	if shortID == "" {
		shortID = "work"
	}
	return fmt.Sprintf("xinghai-%s-%s.mp4", cleanModel, shortID)
}

func sanitizeFilenameToken(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == '.' || r == ' ' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}
