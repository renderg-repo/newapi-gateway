package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	sidecarModel "github.com/QuantumNous/new-api/sidecar/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRetrieveModelEnforcesPrivateModelAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origMap := openAIModelsMap
	t.Cleanup(func() {
		openAIModelsMap = origMap
		sidecarModel.SetModelAccessRulesForTest(nil)
	})

	openAIModelsMap = map[string]dto.OpenAIModels{
		"gpt-6.3-astra": {
			Id:      "gpt-6.3-astra",
			Object:  "model",
			Created: 1700000000,
			OwnedBy: "openai",
		},
	}
	sidecarModel.SetModelAccessRulesForTest([]*sidecarModel.ModelSpec{
		{
			ModelName:      "gpt-6.3-astra",
			Visibility:     sidecarModel.VisibilityPrivate,
			AllowedUserIDs: "[42]",
			Status:         1,
		},
	})

	callRetrieve := func(uid int, role int) string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models/gpt-6.3-astra", nil)
		c.Params = gin.Params{{Key: "model", Value: "gpt-6.3-astra"}}
		c.Set("id", uid)
		c.Set("role", role)
		RetrieveModel(c, constant.ChannelTypeOpenAI)
		return w.Body.String()
	}

	deniedBody := callRetrieve(99, common.RoleCommonUser)
	require.Contains(t, deniedBody, "model_not_found")

	allowedBody := callRetrieve(42, common.RoleCommonUser)
	require.Contains(t, allowedBody, `"id":"gpt-6.3-astra"`)
	require.NotContains(t, allowedBody, "model_not_found")

	adminBody := callRetrieve(1, common.RoleAdminUser)
	require.Contains(t, adminBody, `"id":"gpt-6.3-astra"`)
}

func TestListModelsAnthropicEmptyListDoesNotPanic(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	require.NoError(t, db.Create(&model.User{
		Id:       99,
		Username: "tester",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}).Error)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set("id", 99)
	c.Set("role", common.RoleCommonUser)
	c.Set("token_model_limit_enabled", true)
	c.Set("token_model_limit", map[string]bool{})

	require.NotPanics(t, func() {
		ListModels(c, constant.ChannelTypeAnthropic)
	})
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Data    []dto.AnthropicModel `json:"data"`
		FirstID string               `json:"first_id"`
		LastID  string               `json:"last_id"`
		HasMore bool                 `json:"has_more"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
	require.Empty(t, resp.Data)
	require.Equal(t, "", resp.FirstID)
	require.Equal(t, "", resp.LastID)
	require.False(t, resp.HasMore)
}
