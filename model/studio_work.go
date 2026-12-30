package model

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	StudioArchivePending    = "pending"
	StudioArchiveArchiving  = "archiving"
	StudioArchiveReady      = "ready"
	StudioArchiveFailed     = "failed"
	StudioArchiveExpired    = "expired"
	StudioArchiveMaxRetries = 3
)

// StudioWork reserves a submission before billing. Ownership can change on login,
// but the submitting identity and client key are immutable.
type StudioWork struct {
	ID             int
	SubmitterScope string  `gorm:"size:80;uniqueIndex:studio_scope_key"`
	RequestID      string  `gorm:"size:64;uniqueIndex:studio_scope_key"`
	RequestHash    string  `gorm:"size:64"`
	UserID         int     `gorm:"index"`
	GuestID        string  `gorm:"size:64;index"`
	SubmitStatus   string  `gorm:"size:20"`
	TaskID         *string `gorm:"size:191;uniqueIndex"`
	Mode           string  `gorm:"size:24"`
	Model          string  `gorm:"size:128"`
	TemplateKey    string  `gorm:"size:64;index"`
	Prompt         string  `gorm:"type:text"`
	AspectRatio    string  `gorm:"size:12"`
	Duration       int
	HasImage       bool
	ParamsJSON     string `gorm:"type:text"`
	ArchiveState   string `gorm:"size:20;default:'';index"`
	ObjectKey      string `gorm:"size:512;default:''"`
	CoverObjectKey string `gorm:"size:512;default:''"`
	FileSizeBytes  int64  `gorm:"default:0"`
	RetryCount     int    `gorm:"default:0"`
	NextRetryAt    int64  `gorm:"default:0;index"`
	ArchiveError   string `gorm:"size:512;default:''"`
	ExpiresAt      int64  `gorm:"default:0;index"`
	HiddenAt       int64  `gorm:"default:0;index"`
	CreatedAt      int64
	UpdatedAt      int64
}

func (w *StudioWork) Reserve() (bool, error) {
	w.SubmitStatus = "submitting"
	err := DB.Create(w).Error
	if err == nil {
		return true, nil
	}
	// Distinguish a raced insert from storage failure on all three databases.
	var prior StudioWork
	if findErr := DB.Where("submitter_scope = ? AND request_id = ?", w.SubmitterScope, w.RequestID).First(&prior).Error; findErr != nil {
		return false, err
	}
	*w = prior
	return false, nil
}

func (w *StudioWork) Finish(status, taskID string) error {
	values := map[string]any{"submit_status": status, "updated_at": time.Now().Unix()}
	if taskID != "" {
		values["task_id"] = taskID
	}
	r := DB.Model(w).Where("submit_status = ?", "submitting").Updates(values)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errors.New("studio submission no longer pending")
	}
	return nil
}

// StudioTaskProgress avoids reading upstream payloads and credentials on every poll.
func StudioTaskProgress(uid int, ids []any) ([]Task, error) {
	var tasks []Task
	err := DB.Select("task_id", "status", "progress", "quota", "finish_time").
		Where("user_id = ? AND task_id IN ?", uid, ids).Find(&tasks).Error
	return tasks, err
}

// StudioWorkQuery filters personal studio works with pagination and keyword search.
type StudioWorkQuery struct {
	UserID       int
	GuestID      string
	RequestID    string
	Query        string
	ArchiveState string
	Limit        int
	Offset       int
}

func ListStudioWorks(uid int, guestID, requestID string) ([]StudioWork, error) {
	return QueryStudioWorks(StudioWorkQuery{
		UserID:    uid,
		GuestID:   guestID,
		RequestID: requestID,
		Limit:     50,
	})
}

func QueryStudioWorks(filter StudioWorkQuery) ([]StudioWork, error) {
	var rows []StudioWork
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	q := DB.Where("(hidden_at = 0 OR hidden_at IS NULL)").Order("id DESC").Limit(limit).Offset(offset)
	if filter.UserID > 0 {
		q = q.Where("user_id = ?", filter.UserID)
	} else if filter.GuestID != "" {
		q = q.Where("guest_id = ? AND user_id = 0", filter.GuestID)
	} else {
		return nil, nil
	}
	if filter.RequestID != "" {
		q = q.Where("request_id = ?", filter.RequestID)
	}
	if state := strings.TrimSpace(filter.ArchiveState); state != "" {
		q = q.Where("archive_state = ?", state)
	}
	if keyword := strings.TrimSpace(filter.Query); keyword != "" {
		pattern := "%" + strings.ToLower(keyword) + "%"
		q = q.Where("LOWER(prompt) LIKE ? OR LOWER(model) LIKE ?", pattern, pattern)
	}
	err := q.Find(&rows).Error
	return rows, err
}

// GetStudioWorkByRequestID finds a work by its client-generated UUID (scoped to owner when uid/guestID are checked).
func GetStudioWorkByRequestID(requestID string, uid int, guestID string) (*StudioWork, bool, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil, false, nil
	}
	q := DB.Where("request_id = ? AND (hidden_at = 0 OR hidden_at IS NULL)", requestID)
	if uid > 0 {
		q = q.Where("user_id = ?", uid)
	} else if guestID != "" {
		q = q.Where("guest_id = ? AND user_id = 0", guestID)
	} else {
		return nil, false, nil
	}
	var row StudioWork
	err := q.First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &row, true, nil
}

// GetStudioWorkByTaskID loads a studio work by linked task_id (regardless of owner, for internal archiver & proxy lookup).
func GetStudioWorkByTaskID(taskID string) (*StudioWork, bool, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, false, nil
	}
	var row StudioWork
	err := DB.Where("task_id = ?", taskID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &row, true, nil
}

// GetStudioWorkByID loads a studio work by primary key.
func GetStudioWorkByID(id int) (*StudioWork, bool, error) {
	if id <= 0 {
		return nil, false, nil
	}
	var row StudioWork
	err := DB.Where("id = ?", id).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &row, true, nil
}

// CanAccessStudioWork checks whether the caller (logged-in user or guest cookie) owns the visible work.
func CanAccessStudioWork(w *StudioWork, uid int, guestID string) bool {
	if w == nil || w.HiddenAt != 0 {
		return false
	}
	if w.UserID > 0 {
		return uid > 0 && w.UserID == uid
	}
	return uid == 0 && guestID != "" && w.GuestID == guestID
}

// ClaimStudioWorkArchive atomically transitions a work into 'archiving' via single-statement CAS.
// Also recovers stale 'archiving' rows left behind by process crashes and retries due failures.
func ClaimStudioWorkArchive(id int, now, staleBefore int64) (bool, error) {
	r := DB.Model(&StudioWork{}).
		Where("id = ? AND (hidden_at = 0 OR hidden_at IS NULL) AND task_id IS NOT NULL AND task_id <> ''", id).
		Where(
			"(archive_state IS NULL OR archive_state = '' OR archive_state = ? OR (archive_state = ? AND (retry_count IS NULL OR retry_count < ?) AND (next_retry_at IS NULL OR next_retry_at <= ?)) OR (archive_state = ? AND updated_at < ?))",
			StudioArchivePending,
			StudioArchiveFailed, StudioArchiveMaxRetries, now,
			StudioArchiveArchiving, staleBefore,
		).
		Updates(map[string]any{
			"archive_state": StudioArchiveArchiving,
			"updated_at":    now,
		})
	return r.RowsAffected == 1, r.Error
}

// CompleteStudioWorkArchive commits archived object metadata only if the work is still archiving and visible.
// Returns won=false when the work was soft-deleted concurrently so callers can clean up orphan objects.
func CompleteStudioWorkArchive(id int, objectKey, coverKey string, fileSize, expiresAt int64, archiveErr string) (bool, error) {
	if len(archiveErr) > 512 {
		archiveErr = archiveErr[:512]
	}
	r := DB.Model(&StudioWork{}).
		Where("id = ? AND archive_state = ? AND (hidden_at = 0 OR hidden_at IS NULL)", id, StudioArchiveArchiving).
		Updates(map[string]any{
			"archive_state":    StudioArchiveReady,
			"object_key":       objectKey,
			"cover_object_key": coverKey,
			"file_size_bytes":  fileSize,
			"expires_at":       expiresAt,
			"archive_error":    archiveErr,
			"next_retry_at":    0,
			"updated_at":       time.Now().Unix(),
		})
	return r.RowsAffected == 1, r.Error
}

// FailStudioWorkArchive records an archive error and schedules exponential backoff retry up to MaxRetries.
// If the primary video object is already archived (e.g. a cover-only retry failed), keep archive_state='ready'
// so playback never regresses to upstream.
func FailStudioWorkArchive(id int, errMsg string, now int64) error {
	if len(errMsg) > 512 {
		errMsg = errMsg[:512]
	}
	var row StudioWork
	if err := DB.Select("id", "retry_count", "object_key").Where("id = ?", id).First(&row).Error; err != nil {
		return err
	}
	if strings.TrimSpace(row.ObjectKey) != "" {
		return DB.Model(&StudioWork{}).
			Where("id = ? AND archive_state = ?", id, StudioArchiveArchiving).
			Updates(map[string]any{
				"archive_state": StudioArchiveReady,
				"archive_error": errMsg,
				"next_retry_at": 0,
				"updated_at":    now,
			}).Error
	}
	nextRetryCount := row.RetryCount + 1
	var nextRetryAt int64
	if nextRetryCount < StudioArchiveMaxRetries {
		backoffs := []int64{30, 120, 600}
		idx := min(nextRetryCount-1, len(backoffs)-1)
		nextRetryAt = now + backoffs[idx]
	}
	return DB.Model(&StudioWork{}).
		Where("id = ? AND archive_state = ?", id, StudioArchiveArchiving).
		Updates(map[string]any{
			"archive_state": StudioArchiveFailed,
			"retry_count":   nextRetryCount,
			"next_retry_at": nextRetryAt,
			"archive_error": errMsg,
			"updated_at":    now,
		}).Error
}

// ResetStudioWorkArchiveForRetry resets a failed/pending/cover-missing work so it can be archived again.
func ResetStudioWorkArchiveForRetry(id int, now int64) (bool, error) {
	r := DB.Model(&StudioWork{}).
		Where("id = ? AND (hidden_at = 0 OR hidden_at IS NULL) AND task_id IS NOT NULL AND task_id <> ''", id).
		Where(
			"(archive_state IS NULL OR archive_state = '' OR archive_state = ? OR archive_state = ? OR (archive_state = ? AND (cover_object_key IS NULL OR cover_object_key = '')))",
			StudioArchivePending, StudioArchiveFailed, StudioArchiveReady,
		).
		Updates(map[string]any{
			"archive_state": StudioArchivePending,
			"retry_count":   0,
			"next_retry_at": 0,
			"archive_error": "",
			"updated_at":    now,
		})
	return r.RowsAffected == 1, r.Error
}

// SoftHideStudioWork marks a work hidden without deleting billing/idempotency records.
func SoftHideStudioWork(id int, now int64) (bool, error) {
	r := DB.Model(&StudioWork{}).
		Where("id = ? AND (hidden_at = 0 OR hidden_at IS NULL)", id).
		Updates(map[string]any{
			"hidden_at":  now,
			"updated_at": now,
		})
	return r.RowsAffected == 1, r.Error
}

// MarkStudioWorkExpired transitions an expired archived/pending work and clears object pointers.
func MarkStudioWorkExpired(id int, now int64) (bool, error) {
	r := DB.Model(&StudioWork{}).
		Where("id = ? AND archive_state IN ?", id, []string{StudioArchiveReady, StudioArchiveArchiving, StudioArchivePending}).
		Updates(map[string]any{
			"archive_state":    StudioArchiveExpired,
			"object_key":       "",
			"cover_object_key": "",
			"updated_at":       now,
		})
	return r.RowsAffected == 1, r.Error
}

// ListStudioWorksNeedingArchive returns candidate accepted works eligible for initial archiving,
// crash recovery, or scheduled backoff retry.
func ListStudioWorksNeedingArchive(now, staleBefore int64, limit int) ([]StudioWork, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []StudioWork
	err := DB.
		Where("(hidden_at = 0 OR hidden_at IS NULL) AND submit_status = 'accepted' AND task_id IS NOT NULL AND task_id <> ''").
		Where(
			"(archive_state IS NULL OR archive_state = '' OR archive_state = ? OR (archive_state = ? AND (retry_count IS NULL OR retry_count < ?) AND next_retry_at > 0 AND next_retry_at <= ?) OR (archive_state = ? AND updated_at < ?))",
			StudioArchivePending,
			StudioArchiveFailed, StudioArchiveMaxRetries, now,
			StudioArchiveArchiving, staleBefore,
		).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// ListExpiredStudioWorks returns archived works whose retention period has elapsed.
func ListExpiredStudioWorks(now int64, limit int) ([]StudioWork, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []StudioWork
	err := DB.
		Where("archive_state = ? AND expires_at > 0 AND expires_at <= ?", StudioArchiveReady, now).
		Order("expires_at ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// ListStudioWorksForAnalytics fetches recent studio works (including hidden ones for accurate billing/usage totals)
// within a time window for admin operational analytics.
func ListStudioWorksForAnalytics(startUnix int64, limit int) ([]StudioWork, error) {
	if limit <= 0 {
		limit = 10000
	}
	var rows []StudioWork
	q := DB.Order("created_at DESC, id DESC").Limit(limit)
	if startUnix > 0 {
		q = q.Where("created_at >= ?", startUnix)
	}
	err := q.Find(&rows).Error
	return rows, err
}

// StudioTasksByTaskIDs loads minimal task status and quota metadata for analytics aggregation.
func StudioTasksByTaskIDs(taskIDs []string) ([]Task, error) {
	if len(taskIDs) == 0 {
		return nil, nil
	}
	var tasks []Task
	const chunkSize = 500
	for start := 0; start < len(taskIDs); start += chunkSize {
		end := min(start+chunkSize, len(taskIDs))
		var part []Task
		if err := DB.Select("task_id", "status", "quota", "user_id").
			Where("task_id IN ?", taskIDs[start:end]).
			Find(&part).Error; err != nil {
			return nil, err
		}
		tasks = append(tasks, part...)
	}
	return tasks, nil
}
