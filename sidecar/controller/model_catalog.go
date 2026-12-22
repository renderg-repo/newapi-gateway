package controller

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	sidecarModel "github.com/QuantumNous/new-api/sidecar/model"
	"github.com/QuantumNous/new-api/sidecar/service"
	"github.com/gin-gonic/gin"
)

// --- Public API ---

func resolveOptionalCatalogViewer(c *gin.Context) (int, int) {
	uid := c.GetInt("id")
	userRole := c.GetInt("role")
	if userRole == 0 && uid > 0 && model.DB != nil && model.IsAdmin(uid) {
		userRole = common.RoleAdminUser
	}
	return uid, userRole
}

func GetModelCatalog(c *gin.Context) {
	vendor := c.Query("vendor")
	capabilities := c.Query("capabilities")
	uid, userRole := resolveOptionalCatalogViewer(c)
	models, err := service.GetModelCatalogForUser(vendor, capabilities, uid, userRole)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	common.ApiSuccess(c, models)
}

func respondModelCatalogByName(c *gin.Context, modelName string) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	uid, userRole := resolveOptionalCatalogViewer(c)
	cm, err := service.GetModelCatalogByNameForUser(modelName, uid, userRole)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	if cm == nil {
		common.ApiErrorI18n(c, i18n.MsgNotFound)
		return
	}
	common.ApiSuccess(c, cm)
}

func GetModelCatalogDetail(c *gin.Context) {
	respondModelCatalogByName(c, c.Query("model"))
}

func GetModelCatalogByName(c *gin.Context) {
	respondModelCatalogByName(c, c.Param("model_name"))
}

// --- Admin API ---

// FlexibleCapabilities 兼容前端以 []string 或 JSON 字符串两种形式传入 capabilities。
type FlexibleCapabilities []string

func (fc *FlexibleCapabilities) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*fc = []string{}
		return nil
	}
	var arr []string
	if err := common.Unmarshal(data, &arr); err == nil {
		*fc = arr
		return nil
	}
	var str string
	if err := common.Unmarshal(data, &str); err == nil {
		str = strings.TrimSpace(str)
		if str == "" {
			*fc = []string{}
			return nil
		}
		if err := common.Unmarshal([]byte(str), &arr); err == nil {
			*fc = arr
			return nil
		}
		parts := strings.Split(str, ",")
		res := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				res = append(res, p)
			}
		}
		*fc = res
		return nil
	}
	return nil
}

type AllowedUserSummary struct {
	Id          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
}

type AdminModelSpecItem struct {
	*sidecarModel.ModelSpec
	AllowedUsers []AllowedUserSummary `json:"allowed_users"`
}

func attachAllowedUsers(specs []*sidecarModel.ModelSpec) []*AdminModelSpecItem {
	idSet := make(map[int]struct{})
	parsedIDs := make([][]int, len(specs))
	for i, s := range specs {
		ids := sidecarModel.ParseAllowedUserIDs(s.AllowedUserIDs)
		parsedIDs[i] = ids
		for _, id := range ids {
			idSet[id] = struct{}{}
		}
	}

	userMap := make(map[int]AllowedUserSummary, len(idSet))
	if len(idSet) > 0 && model.DB != nil {
		allIDs := make([]int, 0, len(idSet))
		for id := range idSet {
			allIDs = append(allIDs, id)
		}
		var users []model.User
		if err := model.DB.Select("id, username, display_name, email").Where("id IN ?", allIDs).Find(&users).Error; err == nil {
			for _, u := range users {
				userMap[u.Id] = AllowedUserSummary{
					Id:          u.Id,
					Username:    u.Username,
					DisplayName: u.DisplayName,
					Email:       u.Email,
				}
			}
		}
	}

	items := make([]*AdminModelSpecItem, len(specs))
	for i, s := range specs {
		s.Visibility = sidecarModel.NormalizeVisibility(s.Visibility)
		allowedUsers := make([]AllowedUserSummary, 0, len(parsedIDs[i]))
		for _, id := range parsedIDs[i] {
			if u, ok := userMap[id]; ok {
				allowedUsers = append(allowedUsers, u)
			} else {
				allowedUsers = append(allowedUsers, AllowedUserSummary{
					Id:       id,
					Username: "user#" + strconv.Itoa(id),
				})
			}
		}
		items[i] = &AdminModelSpecItem{
			ModelSpec:    s,
			AllowedUsers: allowedUsers,
		}
	}
	return items
}

type CreateModelSpecRequest struct {
	ModelName       string               `json:"model_name" binding:"required"`
	ContextLength   int                  `json:"context_length"`
	MaxOutputTokens int                  `json:"max_output_tokens"`
	Capabilities    FlexibleCapabilities `json:"capabilities"`
	ReleaseDate     string               `json:"release_date"`
	KnowledgeCutoff string               `json:"knowledge_cutoff"`
	ParameterCount  string               `json:"parameter_count"`
	Visibility      string               `json:"visibility"`
	AllowedUserIDs  []int                `json:"allowed_user_ids"`
	Status          int                  `json:"status"`
}

type UpdateModelSpecRequest struct {
	Id              int                  `json:"id" binding:"required"`
	ModelName       string               `json:"model_name" binding:"required"`
	ContextLength   int                  `json:"context_length"`
	MaxOutputTokens int                  `json:"max_output_tokens"`
	Capabilities    FlexibleCapabilities `json:"capabilities"`
	ReleaseDate     string               `json:"release_date"`
	KnowledgeCutoff string               `json:"knowledge_cutoff"`
	ParameterCount  string               `json:"parameter_count"`
	Visibility      string               `json:"visibility"`
	AllowedUserIDs  []int                `json:"allowed_user_ids"`
	Status          int                  `json:"status"`
}

func AdminListModelSpecs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")
	specs, total, err := sidecarModel.SearchModelSpecs(keyword, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(attachAllowedUsers(specs))
	common.ApiSuccess(c, pageInfo)
}

func AdminGetModelSpec(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	spec, err := sidecarModel.GetModelSpecByID(id)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	items := attachAllowedUsers([]*sidecarModel.ModelSpec{spec})
	common.ApiSuccess(c, items[0])
}

func AdminCreateModelSpec(c *gin.Context) {
	var req CreateModelSpecRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if dup, _ := sidecarModel.IsModelSpecNameDuplicated(0, req.ModelName); dup {
		common.ApiErrorI18n(c, i18n.MsgAlreadyExists)
		return
	}
	caps, _ := common.Marshal([]string(req.Capabilities))
	spec := &sidecarModel.ModelSpec{
		ModelName:       req.ModelName,
		ContextLength:   req.ContextLength,
		MaxOutputTokens: req.MaxOutputTokens,
		Capabilities:    string(caps),
		ReleaseDate:     req.ReleaseDate,
		KnowledgeCutoff: req.KnowledgeCutoff,
		ParameterCount:  req.ParameterCount,
		Visibility:      sidecarModel.NormalizeVisibility(req.Visibility),
		AllowedUserIDs:  sidecarModel.SerializeAllowedUserIDs(req.AllowedUserIDs),
		Status:          req.Status,
	}
	if spec.Status == 0 {
		spec.Status = 1
	}
	if err := spec.Insert(); err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	items := attachAllowedUsers([]*sidecarModel.ModelSpec{spec})
	common.ApiSuccess(c, items[0])
}

func AdminUpdateModelSpec(c *gin.Context) {
	var req UpdateModelSpecRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if dup, _ := sidecarModel.IsModelSpecNameDuplicated(req.Id, req.ModelName); dup {
		common.ApiErrorI18n(c, i18n.MsgAlreadyExists)
		return
	}
	caps, _ := common.Marshal([]string(req.Capabilities))
	spec := &sidecarModel.ModelSpec{
		Id:              req.Id,
		ModelName:       req.ModelName,
		ContextLength:   req.ContextLength,
		MaxOutputTokens: req.MaxOutputTokens,
		Capabilities:    string(caps),
		ReleaseDate:     req.ReleaseDate,
		KnowledgeCutoff: req.KnowledgeCutoff,
		ParameterCount:  req.ParameterCount,
		Visibility:      sidecarModel.NormalizeVisibility(req.Visibility),
		AllowedUserIDs:  sidecarModel.SerializeAllowedUserIDs(req.AllowedUserIDs),
		Status:          req.Status,
	}
	if err := spec.Update(); err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	items := attachAllowedUsers([]*sidecarModel.ModelSpec{spec})
	common.ApiSuccess(c, items[0])
}

func AdminDeleteModelSpec(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if err := sidecarModel.DeleteModelSpec(id); err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		return
	}
	common.ApiSuccess(c, nil)
}
