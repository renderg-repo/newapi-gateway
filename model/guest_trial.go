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

// GuestTrialTask 记录独立体验页（/try）的游客试用与登录后直调任务。
// 游客计数按 kind 与 status != 'failed' 实时聚合，任务提交或执行失败自动返还次数。
type GuestTrialTask struct {
	ID             uint   `json:"id" gorm:"primaryKey;autoIncrement"`
	GuestID        string `json:"-" gorm:"type:varchar(64);index"`
	UserID         int    `json:"user_id" gorm:"index"`
	Kind           string `json:"kind" gorm:"type:varchar(20);index"`
	TaskID         string `json:"task_id" gorm:"type:varchar(191);index"`
	ClientIP       string `json:"-" gorm:"type:varchar(64);index"`
	Source         string `json:"source" gorm:"type:varchar(64)"`
	Template       string `json:"template" gorm:"type:varchar(64)"`
	Model          string `json:"model" gorm:"type:varchar(128)"`
	Prompt         string `json:"prompt" gorm:"type:text"`
	Status         string `json:"status" gorm:"type:varchar(20);index"`
	FailReason     string `json:"fail_reason" gorm:"type:text"`
	Feedback       string `json:"feedback" gorm:"type:varchar(16)"`
	FeedbackReason string `json:"feedback_reason" gorm:"type:varchar(128)"`
	CreatedAt      int64  `json:"created_at" gorm:"index"`
	UpdatedAt      int64  `json:"updated_at"`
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
		if len(rows) == 0 {
			return nil
		}
		taskIDs := make([]string, 0, len(rows))
		for _, r := range rows {
			if r.TaskID != "" {
				taskIDs = append(taskIDs, r.TaskID)
			}
		}
		res := tx.Model(&GuestTrialTask{}).
			Where("guest_id = ? AND user_id = 0", guestID).
			Updates(map[string]any{
				"user_id":    userID,
				"updated_at": time.Now().Unix(),
			})
		if res.Error != nil {
			return res.Error
		}
		claimed = res.RowsAffected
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
