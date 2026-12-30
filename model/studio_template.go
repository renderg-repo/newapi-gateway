package model

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	StudioTemplateStatusPublished = "published"
	StudioTemplateStatusHidden    = "hidden"
)

// StudioTemplate stores curated inspiration templates managed by operations.
// Uses GORM cross-database portable column types compatible with SQLite, MySQL, and PostgreSQL.
type StudioTemplate struct {
	ID               int    `json:"id"`
	TemplateKey      string `json:"template_key" gorm:"size:64;uniqueIndex"`
	Kind             string `json:"kind" gorm:"size:16;default:'video';index"`
	Category         string `json:"category" gorm:"size:32;default:'';index"`
	Title            string `json:"title" gorm:"size:128"`
	Summary          string `json:"summary" gorm:"size:512"`
	Badge            string `json:"badge" gorm:"size:64"`
	CoverURL         string `json:"cover_url" gorm:"size:512"`
	PreviewVideoURL  string `json:"preview_video_url" gorm:"size:512"`
	FullVideoURL     string `json:"full_video_url" gorm:"size:512"`
	Focal            string `json:"focal" gorm:"size:32"`
	RecommendedModel string `json:"recommended_model" gorm:"size:128;index"`
	Mode             string `json:"mode" gorm:"size:24;default:'t2v'"`
	AspectRatio      string `json:"aspect_ratio" gorm:"size:16;default:'16:9'"`
	Span             int    `json:"span" gorm:"default:4"`
	NeedsPhoto       bool   `json:"needs_photo" gorm:"default:false"`
	Prompt           string `json:"prompt" gorm:"type:text"`
	PresetJSON       string `json:"preset_json" gorm:"type:text"`
	UseCount         int64  `json:"use_count" gorm:"default:0"`
	SortOrder        int    `json:"sort_order" gorm:"default:0;index"`
	Status           string `json:"status" gorm:"size:16;default:'published';index"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

func (t *StudioTemplate) Normalize() {
	t.TemplateKey = strings.TrimSpace(t.TemplateKey)
	t.Kind = strings.ToLower(strings.TrimSpace(t.Kind))
	if t.Kind != "image" {
		t.Kind = "video"
	}
	t.Category = strings.TrimSpace(t.Category)
	t.Title = strings.TrimSpace(t.Title)
	t.Summary = strings.TrimSpace(t.Summary)
	t.Badge = strings.TrimSpace(t.Badge)
	t.CoverURL = strings.TrimSpace(t.CoverURL)
	t.PreviewVideoURL = strings.TrimSpace(t.PreviewVideoURL)
	t.FullVideoURL = strings.TrimSpace(t.FullVideoURL)
	t.Focal = strings.TrimSpace(t.Focal)
	t.RecommendedModel = strings.TrimSpace(t.RecommendedModel)
	if t.RecommendedModel == "" {
		if t.Kind == "image" {
			t.RecommendedModel = "minimax-h3-image"
		} else {
			t.RecommendedModel = "minimax-h3-1080p"
		}
	}
	t.Mode = strings.TrimSpace(t.Mode)
	if t.Mode == "" {
		if t.Kind == "image" {
			t.Mode = "txt2img"
		} else if t.NeedsPhoto {
			t.Mode = "i2v"
		} else {
			t.Mode = "t2v"
		}
	}
	t.AspectRatio = strings.TrimSpace(t.AspectRatio)
	if t.AspectRatio == "" {
		t.AspectRatio = "16:9"
	}
	if t.Span != 4 && t.Span != 5 && t.Span != 6 {
		t.Span = 4
	}
	t.Prompt = strings.TrimSpace(t.Prompt)
	t.Status = strings.ToLower(strings.TrimSpace(t.Status))
	if t.Status != StudioTemplateStatusHidden {
		t.Status = StudioTemplateStatusPublished
	}
}

func ListStudioTemplates(kind, category, status string, includeHidden bool) ([]StudioTemplate, error) {
	var rows []StudioTemplate
	q := DB.Order("sort_order DESC, id ASC")
	if k := strings.TrimSpace(kind); k != "" {
		q = q.Where("kind = ?", k)
	}
	if cat := strings.TrimSpace(category); cat != "" && cat != "全部" {
		q = q.Where("category = ?", cat)
	}
	if st := strings.TrimSpace(status); st != "" {
		q = q.Where("status = ?", st)
	} else if !includeHidden {
		q = q.Where("status = ?", StudioTemplateStatusPublished)
	}
	err := q.Find(&rows).Error
	return rows, err
}

func GetStudioTemplateByID(id int) (*StudioTemplate, bool, error) {
	if id <= 0 {
		return nil, false, nil
	}
	var row StudioTemplate
	err := DB.Where("id = ?", id).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &row, true, nil
}

func GetStudioTemplateByKey(key string) (*StudioTemplate, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, false, nil
	}
	var row StudioTemplate
	err := DB.Where("template_key = ?", key).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &row, true, nil
}

func CreateStudioTemplate(t *StudioTemplate) error {
	t.Normalize()
	now := time.Now().Unix()
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	return DB.Create(t).Error
}

func UpdateStudioTemplate(t *StudioTemplate) error {
	t.Normalize()
	t.UpdatedAt = time.Now().Unix()
	return DB.Model(&StudioTemplate{}).Where("id = ?", t.ID).Updates(map[string]any{
		"template_key":      t.TemplateKey,
		"kind":              t.Kind,
		"category":          t.Category,
		"title":             t.Title,
		"summary":           t.Summary,
		"badge":             t.Badge,
		"cover_url":         t.CoverURL,
		"preview_video_url": t.PreviewVideoURL,
		"full_video_url":    t.FullVideoURL,
		"focal":             t.Focal,
		"recommended_model": t.RecommendedModel,
		"mode":              t.Mode,
		"aspect_ratio":      t.AspectRatio,
		"span":              t.Span,
		"needs_photo":       t.NeedsPhoto,
		"prompt":            t.Prompt,
		"preset_json":       t.PresetJSON,
		"sort_order":        t.SortOrder,
		"status":            t.Status,
		"updated_at":        t.UpdatedAt,
	}).Error
}

func DeleteStudioTemplate(id int) (bool, error) {
	r := DB.Where("id = ?", id).Delete(&StudioTemplate{})
	return r.RowsAffected > 0, r.Error
}

// SeedStudioTemplates idempotently imports templates keyed by template_key.
// Existing keys are skipped unless overwrite is true.
func SeedStudioTemplates(items []StudioTemplate, overwrite bool) (created int, updated int, err error) {
	now := time.Now().Unix()
	for i := range items {
		item := items[i]
		item.Normalize()
		if item.TemplateKey == "" || item.Title == "" {
			continue
		}
		existing, exists, qErr := GetStudioTemplateByKey(item.TemplateKey)
		if qErr != nil {
			return created, updated, qErr
		}
		if exists && existing != nil {
			if !overwrite {
				continue
			}
			item.ID = existing.ID
			item.UseCount = existing.UseCount
			item.CreatedAt = existing.CreatedAt
			item.UpdatedAt = now
			if uErr := UpdateStudioTemplate(&item); uErr != nil {
				return created, updated, uErr
			}
			updated++
			continue
		}
		item.ID = 0
		item.CreatedAt = now
		item.UpdatedAt = now
		if cErr := DB.Create(&item).Error; cErr != nil {
			return created, updated, cErr
		}
		created++
	}
	return created, updated, nil
}

// IncrementStudioTemplateUseCount atomically increments template usage when a studio task is accepted.
func IncrementStudioTemplateUseCount(templateKey string) {
	key := strings.TrimSpace(templateKey)
	if key == "" {
		return
	}
	_ = DB.Model(&StudioTemplate{}).
		Where("template_key = ?", key).
		UpdateColumn("use_count", gorm.Expr("use_count + ?", 1)).Error
}
