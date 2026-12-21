package model

import (
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	VisibilityPublic  = "public"
	VisibilityPrivate = "private"
)

var DB *gorm.DB

var (
	modelAccessMu    sync.RWMutex
	privateModelMap  = make(map[string]map[int]struct{})
)

func SetDB(db *gorm.DB) {
	DB = db
}

func Migrate() error {
	if err := DB.AutoMigrate(&ModelSpec{}); err != nil {
		return err
	}
	// 如果 model_name 字段缺失（之前迁移被误删），重新添加
	if !DB.Migrator().HasColumn(&ModelSpec{}, "model_name") {
		if err := DB.Migrator().AddColumn(&ModelSpec{}, "model_name"); err != nil {
			common.SysLog("failed to add model_name column: " + err.Error())
		}
	}
	// 移除已废弃的字段和逻辑删除列
	for _, col := range []string{"description", "icon", "deleted_at"} {
		if DB.Migrator().HasColumn(&ModelSpec{}, col) {
			_ = DB.Migrator().DropColumn(&ModelSpec{}, col)
		}
	}
	// 移除旧的复合唯一索引
	if DB.Migrator().HasIndex(&ModelSpec{}, "uk_model_spec_name_delete_at") {
		_ = DB.Migrator().DropIndex(&ModelSpec{}, "uk_model_spec_name_delete_at")
	}
	// 兜底历史空 visibility 记录为 public
	_ = DB.Model(&ModelSpec{}).
		Where("visibility = ? OR visibility IS NULL", "").
		Update("visibility", VisibilityPublic).Error
	// 预热模型访问权限内存缓存
	if err := RefreshModelAccessCache(); err != nil {
		common.SysLog("failed to refresh model access cache: " + err.Error())
	}
	return nil
}

type ModelSpec struct {
	Id              int    `json:"id"`
	ModelName       string `json:"model_name" gorm:"size:128;uniqueIndex"`
	ContextLength   int    `json:"context_length"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	Capabilities    string `json:"capabilities,omitempty" gorm:"type:text"`
	ReleaseDate     string `json:"release_date,omitempty" gorm:"size:32"`
	KnowledgeCutoff string `json:"knowledge_cutoff,omitempty" gorm:"size:32"`
	ParameterCount  string `json:"parameter_count,omitempty" gorm:"size:32"`
	Visibility      string `json:"visibility" gorm:"size:16;default:'public'"`
	AllowedUserIDs  string `json:"allowed_user_ids,omitempty" gorm:"type:text"`
	Status          int    `json:"status" gorm:"default:1"`
	CreatedTime     int64  `json:"created_time" gorm:"bigint"`
	UpdatedTime     int64  `json:"updated_time" gorm:"bigint"`
}

// NormalizeVisibility 规范化模型可见性，仅支持 public / private，默认 public。
func NormalizeVisibility(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), VisibilityPrivate) {
		return VisibilityPrivate
	}
	return VisibilityPublic
}

// ParseAllowedUserIDs 将 JSON 数组字符串解析为去重升序的正整数用户 ID 列表。
func ParseAllowedUserIDs(raw string) []int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []int{}
	}
	var ids []int
	if err := common.Unmarshal([]byte(raw), &ids); err != nil {
		return []int{}
	}
	return normalizeUserIDs(ids)
}

// SerializeAllowedUserIDs 将用户 ID 列表去重排序后序列化为 JSON 字符串。
func SerializeAllowedUserIDs(ids []int) string {
	clean := normalizeUserIDs(ids)
	if len(clean) == 0 {
		return "[]"
	}
	b, err := common.Marshal(clean)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func normalizeUserIDs(ids []int) []int {
	if len(ids) == 0 {
		return []int{}
	}
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

// RefreshModelAccessCache 从数据库重建私有模型与白名单用户的内存映射。
func RefreshModelAccessCache() error {
	if DB == nil {
		return nil
	}
	var specs []*ModelSpec
	if err := DB.Where("status = ? AND visibility = ?", 1, VisibilityPrivate).Find(&specs).Error; err != nil {
		return err
	}
	loadModelAccessCacheFromSpecs(specs)
	return nil
}

func loadModelAccessCacheFromSpecs(specs []*ModelSpec) {
	next := make(map[string]map[int]struct{}, len(specs))
	for _, s := range specs {
		if s == nil || s.Status != 1 || NormalizeVisibility(s.Visibility) != VisibilityPrivate {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(s.ModelName))
		if key == "" {
			continue
		}
		allowed := make(map[int]struct{})
		for _, uid := range ParseAllowedUserIDs(s.AllowedUserIDs) {
			allowed[uid] = struct{}{}
		}
		next[key] = allowed
	}
	modelAccessMu.Lock()
	privateModelMap = next
	modelAccessMu.Unlock()
}

// SetModelAccessRulesForTest 供单元测试直接注入内存白名单规则。
func SetModelAccessRulesForTest(specs []*ModelSpec) {
	loadModelAccessCacheFromSpecs(specs)
}

// IsModelPrivate 判断模型是否设为私有隐藏（公开目录不可见）。
func IsModelPrivate(modelName string) bool {
	key := strings.ToLower(strings.TrimSpace(modelName))
	if key == "" {
		return false
	}
	modelAccessMu.RLock()
	_, isPrivate := privateModelMap[key]
	modelAccessMu.RUnlock()
	return isPrivate
}

// CanUserAccessModel 判断指定用户是否有权访问目标模型。
// 公开模型对所有用户放行；私有模型对管理员（role >= RoleAdminUser）及白名单用户放行。
func CanUserAccessModel(modelName string, userID int, userRole int) bool {
	key := strings.ToLower(strings.TrimSpace(modelName))
	if key == "" {
		return true
	}
	modelAccessMu.RLock()
	allowedSet, isPrivate := privateModelMap[key]
	if !isPrivate {
		modelAccessMu.RUnlock()
		return true
	}
	if userRole >= common.RoleAdminUser {
		modelAccessMu.RUnlock()
		return true
	}
	_, allowed := allowedSet[userID]
	modelAccessMu.RUnlock()
	return userID > 0 && allowed
}

func (s *ModelSpec) Insert() error {
	now := common.GetTimestamp()
	s.CreatedTime = now
	s.UpdatedTime = now
	s.Visibility = NormalizeVisibility(s.Visibility)
	s.AllowedUserIDs = SerializeAllowedUserIDs(ParseAllowedUserIDs(s.AllowedUserIDs))
	originalStatus := s.Status
	if err := DB.Create(s).Error; err != nil {
		return err
	}
	if err := DB.Model(&ModelSpec{}).Where("id = ?", s.Id).Update("status", originalStatus).Error; err != nil {
		return err
	}
	_ = RefreshModelAccessCache()
	return nil
}

func (s *ModelSpec) AfterFind() error {
	return nil
}

func (s *ModelSpec) Update() error {
	s.UpdatedTime = common.GetTimestamp()
	s.Visibility = NormalizeVisibility(s.Visibility)
	s.AllowedUserIDs = SerializeAllowedUserIDs(ParseAllowedUserIDs(s.AllowedUserIDs))
	err := DB.Model(&ModelSpec{}).Where("id = ?", s.Id).Updates(map[string]interface{}{
		"model_name":        s.ModelName,
		"context_length":    s.ContextLength,
		"max_output_tokens": s.MaxOutputTokens,
		"capabilities":      s.Capabilities,
		"release_date":      s.ReleaseDate,
		"knowledge_cutoff":  s.KnowledgeCutoff,
		"parameter_count":   s.ParameterCount,
		"visibility":        s.Visibility,
		"allowed_user_ids":  s.AllowedUserIDs,
		"status":            s.Status,
		"updated_time":      s.UpdatedTime,
	}).Error
	if err != nil {
		return err
	}
	_ = RefreshModelAccessCache()
	return nil
}

func GetAllModelSpecs(startIdx int, pageSize int) ([]*ModelSpec, error) {
	var specs []*ModelSpec
	err := DB.Order("id desc").Limit(pageSize).Offset(startIdx).Find(&specs).Error
	return specs, err
}

func SearchModelSpecs(keyword string, startIdx int, pageSize int) ([]*ModelSpec, int64, error) {
	var specs []*ModelSpec
	var total int64
	query := DB.Model(&ModelSpec{})
	if keyword != "" {
		query = query.Where("model_name LIKE ?", "%"+keyword+"%")
	}
	err := query.Count(&total).Error
	if err != nil {
		return nil, 0, err
	}
	err = query.Order("id desc").Limit(pageSize).Offset(startIdx).Find(&specs).Error
	return specs, total, err
}

func GetModelSpecByModelName(modelName string) (*ModelSpec, error) {
	var spec ModelSpec
	err := DB.Where("model_name = ? AND status = ?", modelName, 1).First(&spec).Error
	if err != nil {
		return nil, err
	}
	return &spec, nil
}

func GetModelSpecByID(id int) (*ModelSpec, error) {
	var spec ModelSpec
	err := DB.First(&spec, id).Error
	if err != nil {
		return nil, err
	}
	return &spec, nil
}

func DeleteModelSpec(id int) error {
	if err := DB.Delete(&ModelSpec{}, id).Error; err != nil {
		return err
	}
	_ = RefreshModelAccessCache()
	return nil
}

func IsModelSpecNameDuplicated(id int, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	var cnt int64
	err := DB.Model(&ModelSpec{}).Where("model_name = ? AND id <> ?", name, id).Count(&cnt).Error
	return cnt > 0, err
}
