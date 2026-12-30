package model

import (
	"time"

	"gorm.io/gorm"
)

const (
	GuestTrialKindVideo = "video"
	GuestTrialKindImage = "image"

	GuestTrialStatusSubmitting = "submitting"
	GuestTrialStatusPending    = "pending"
	GuestTrialStatusCompleted  = "completed"
	GuestTrialStatusFailed     = "failed"
)

// GuestTrialTask 记录独立体验页（/try 与 /dashboard/interior）的游客试用与登录后直调任务。
// 游客计数按 kind 与 status != 'failed' 实时聚合，任务提交或执行失败自动返还次数。
type GuestTrialTask struct {
	ID             uint   `json:"id" gorm:"primaryKey;autoIncrement"`
	GuestID        string `json:"guest_id" gorm:"type:varchar(64);index"`
	UserID         int    `json:"user_id" gorm:"index"`
	Kind           string `json:"kind" gorm:"type:varchar(20);index"`
	Mode           string `json:"mode" gorm:"type:varchar(20);index"`
	TaskID         string `json:"task_id" gorm:"type:varchar(191);index"`
	ClientIP       string `json:"client_ip" gorm:"type:varchar(64);index"`
	Source         string `json:"source" gorm:"type:varchar(64);index"`
	Template       string `json:"template" gorm:"type:varchar(64);index"`
	Model          string `json:"model" gorm:"type:varchar(128)"`
	AspectRatio    string `json:"aspect_ratio" gorm:"type:varchar(16)"`
	UsedSample     bool   `json:"used_sample" gorm:"default:false;index"`
	IsGuestTrial   bool   `json:"is_guest_trial" gorm:"default:false;index"`
	ClaimedAt      int64  `json:"claimed_at" gorm:"default:0;index"`
	DurationMs     int64  `json:"duration_ms" gorm:"default:0"`
	CompletedAt    int64  `json:"completed_at" gorm:"default:0"`
	UserAgent      string `json:"user_agent" gorm:"type:varchar(255)"`
	Prompt         string `json:"prompt" gorm:"type:text"`
	Status         string `json:"status" gorm:"type:varchar(20);index"`
	FailReason     string `json:"fail_reason" gorm:"type:text"`
	Feedback       string `json:"feedback" gorm:"type:varchar(16)"`
	FeedbackReason string `json:"feedback_reason" gorm:"type:varchar(128)"`
	CreatedAt      int64  `json:"created_at" gorm:"index"`
	UpdatedAt      int64  `json:"updated_at"`
}

// GuestTrialEvent 记录效果图工坊全链路匿名与登录用户行为漏斗事件，供后期运营分析与导出。
type GuestTrialEvent struct {
	ID        uint   `json:"id" gorm:"primaryKey;autoIncrement"`
	GuestID   string `json:"guest_id" gorm:"type:varchar(64);index"`
	UserID    int    `json:"user_id" gorm:"index"`
	ClientIP  string `json:"client_ip" gorm:"type:varchar(64);index"`
	Source    string `json:"source" gorm:"type:varchar(64);index"`
	Event     string `json:"event" gorm:"type:varchar(40);index"`
	Tab       string `json:"tab" gorm:"type:varchar(20)"`
	Template  string `json:"template" gorm:"type:varchar(64)"`
	TaskID    string `json:"task_id" gorm:"type:varchar(191);index"`
	Meta      string `json:"meta" gorm:"type:text"`
	UserAgent string `json:"user_agent" gorm:"type:varchar(255)"`
	Referer   string `json:"referer" gorm:"type:varchar(512)"`
	CreatedAt int64  `json:"created_at" gorm:"index"`
}

func (e *GuestTrialEvent) Insert() error {
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().Unix()
	}
	return DB.Create(e).Error
}

func (g *GuestTrialTask) Insert() error {
	now := time.Now().Unix()
	if g.CreatedAt == 0 {
		g.CreatedAt = now
	}
	g.UpdatedAt = now
	return DB.Create(g).Error
}

func UpdateGuestTrialTaskByID(id uint, updates map[string]any) error {
	updates["updated_at"] = time.Now().Unix()
	return DB.Model(&GuestTrialTask{}).Where("id = ?", id).Updates(updates).Error
}

// ExpireStaleSubmittingGuestTrials 清理超时僵死的 submitting 占位行，避免意外崩溃锁死用户并发槽位。
func ExpireStaleSubmittingGuestTrials(cutoffUnix int64) error {
	return DB.Model(&GuestTrialTask{}).
		Where("status = ? AND created_at < ?", GuestTrialStatusSubmitting, cutoffUnix).
		Updates(map[string]any{
			"status":      GuestTrialStatusFailed,
			"fail_reason": "任务提交超时，已自动退还体验次数",
			"updated_at":  time.Now().Unix(),
		}).Error
}

func applyGuestKindFilter(query *gorm.DB, kind string) *gorm.DB {
	if kind == GuestTrialKindImage {
		return query.Where("kind = ?", GuestTrialKindImage)
	}
	return query.Where("(kind = '' OR kind = ?)", GuestTrialKindVideo)
}

func CountGuestUsed(guestID string) (int64, error) {
	return CountGuestUsedByKind(guestID, GuestTrialKindVideo)
}

func CountGuestUsedByKind(guestID, kind string) (int64, error) {
	if guestID == "" {
		return 0, nil
	}
	var count int64
	query := DB.Model(&GuestTrialTask{}).
		Where("guest_id = ? AND user_id = 0 AND status != ?", guestID, GuestTrialStatusFailed)
	err := applyGuestKindFilter(query, kind).Count(&count).Error
	return count, err
}

func CountGuestActive(guestID string) (int64, error) {
	return CountGuestActiveByKind(guestID, GuestTrialKindVideo)
}

func CountGuestActiveByKind(guestID, kind string) (int64, error) {
	if guestID == "" {
		return 0, nil
	}
	var count int64
	query := DB.Model(&GuestTrialTask{}).
		Where("guest_id = ? AND user_id = 0 AND status IN ?", guestID, []string{GuestTrialStatusSubmitting, GuestTrialStatusPending})
	err := applyGuestKindFilter(query, kind).Count(&count).Error
	return count, err
}

func CountGuestIPUsedToday(clientIP string, dayStart int64) (int64, error) {
	return CountGuestIPUsedTodayByKind(clientIP, dayStart, GuestTrialKindVideo)
}

func CountGuestIPUsedTodayByKind(clientIP string, dayStart int64, kind string) (int64, error) {
	if clientIP == "" {
		return 0, nil
	}
	var count int64
	query := DB.Model(&GuestTrialTask{}).
		Where("client_ip = ? AND user_id = 0 AND status != ? AND created_at >= ?", clientIP, GuestTrialStatusFailed, dayStart)
	err := applyGuestKindFilter(query, kind).Count(&count).Error
	return count, err
}

func CountGuestSiteUsedToday(dayStart int64) (int64, error) {
	return CountGuestSiteUsedTodayByKind(dayStart, GuestTrialKindVideo)
}

func CountGuestSiteUsedTodayByKind(dayStart int64, kind string) (int64, error) {
	var count int64
	query := DB.Model(&GuestTrialTask{}).
		Where("user_id = 0 AND status != ? AND created_at >= ?", GuestTrialStatusFailed, dayStart)
	err := applyGuestKindFilter(query, kind).Count(&count).Error
	return count, err
}

func ListGuestTrialTasks(guestID string, userID int, limit int) ([]*GuestTrialTask, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var list []*GuestTrialTask
	query := applyGuestKindFilter(DB.Model(&GuestTrialTask{}).Where("task_id != ''"), GuestTrialKindVideo)
	switch {
	case userID > 0 && guestID != "":
		query = query.Where("user_id = ? OR (guest_id = ? AND user_id = 0)", userID, guestID)
	case userID > 0:
		query = query.Where("user_id = ?", userID)
	case guestID != "":
		query = query.Where("guest_id = ? AND user_id = 0", guestID)
	default:
		return []*GuestTrialTask{}, nil
	}
	err := query.Order("id DESC").Limit(limit).Find(&list).Error
	return list, err
}

func GetGuestTrialTaskByTaskID(taskID string) (*GuestTrialTask, bool, error) {
	if taskID == "" {
		return nil, false, nil
	}
	var rec GuestTrialTask
	err := DB.Where("task_id = ?", taskID).First(&rec).Error
	exist, err := RecordExist(err)
	if err != nil || !exist {
		return nil, false, err
	}
	return &rec, true, nil
}

// ClaimGuestTrialTasks 将当前浏览器的游客试用作品绑定到已登录用户，同时同步 tasks 表的归属关系。
func ClaimGuestTrialTasks(guestID string, userID int) (int64, error) {
	if guestID == "" || userID <= 0 {
		return 0, nil
	}
	var claimed int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var rows []GuestTrialTask
		if err := tx.Where("guest_id = ? AND user_id = 0", guestID).Find(&rows).Error; err != nil {
			return err
		}
		taskIDs := make([]string, 0, len(rows))
		for _, r := range rows {
			if r.TaskID != "" {
				taskIDs = append(taskIDs, r.TaskID)
			}
		}
		now := time.Now().Unix()
		if len(rows) > 0 {
			res := tx.Model(&GuestTrialTask{}).
				Where("guest_id = ? AND user_id = 0", guestID).
				Updates(map[string]any{
					"user_id":        userID,
					"is_guest_trial": true,
					"claimed_at":     now,
					"updated_at":     now,
				})
			if res.Error != nil {
				return res.Error
			}
			claimed = res.RowsAffected
		}
		var studioRows []StudioWork
		if err := tx.Select("id", "task_id").Where("guest_id = ? AND user_id = 0", guestID).Find(&studioRows).Error; err != nil {
			return err
		}
		for _, sw := range studioRows {
			if sw.TaskID != nil && *sw.TaskID != "" {
				taskIDs = append(taskIDs, *sw.TaskID)
			}
		}
		if len(studioRows) > 0 {
			swRes := tx.Model(&StudioWork{}).Where("guest_id = ? AND user_id = 0", guestID).Update("user_id", userID)
			if swRes.Error != nil {
				return swRes.Error
			}
			if swRes.RowsAffected > claimed {
				claimed = swRes.RowsAffected
			}
		}
		if len(taskIDs) > 0 {
			if err := tx.Model(&Task{}).
				Where("task_id IN ? AND user_id = 0", taskIDs).
				Update("user_id", userID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return claimed, err
}

func ListGuestTrialTasksForAnalytics(startUnix, endUnix int64, source string, limit int) ([]*GuestTrialTask, error) {
	query := DB.Model(&GuestTrialTask{})
	if startUnix > 0 {
		query = query.Where("created_at >= ?", startUnix)
	}
	if endUnix > 0 {
		query = query.Where("created_at <= ?", endUnix)
	}
	if source != "" {
		query = query.Where("source = ?", source)
	}
	if limit > 0 {
		query = query.Limit(limit)
	}
	var list []*GuestTrialTask
	err := query.Order("created_at DESC, id DESC").Find(&list).Error
	return list, err
}

func ListGuestTrialEventsForAnalytics(startUnix, endUnix int64, source string, limit int) ([]*GuestTrialEvent, error) {
	query := DB.Model(&GuestTrialEvent{})
	if startUnix > 0 {
		query = query.Where("created_at >= ?", startUnix)
	}
	if endUnix > 0 {
		query = query.Where("created_at <= ?", endUnix)
	}
	if source != "" {
		query = query.Where("source = ?", source)
	}
	if limit > 0 {
		query = query.Limit(limit)
	}
	var list []*GuestTrialEvent
	err := query.Order("created_at DESC, id DESC").Find(&list).Error
	return list, err
}

func ListDistinctInteriorSources() ([]string, error) {
	sourceSet := make(map[string]struct{})
	var taskSources []string
	if err := DB.Model(&GuestTrialTask{}).Where("source != ''").Distinct().Pluck("source", &taskSources).Error; err != nil {
		return nil, err
	}
	for _, s := range taskSources {
		if s != "" {
			sourceSet[s] = struct{}{}
		}
	}
	var eventSources []string
	if err := DB.Model(&GuestTrialEvent{}).Where("source != ''").Distinct().Pluck("source", &eventSources).Error; err != nil {
		return nil, err
	}
	for _, s := range eventSources {
		if s != "" {
			sourceSet[s] = struct{}{}
		}
	}
	out := make([]string, 0, len(sourceSet))
	for s := range sourceSet {
		out = append(out, s)
	}
	return out, nil
}
