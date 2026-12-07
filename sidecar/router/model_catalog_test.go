package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	sidecarModel "github.com/QuantumNous/new-api/sidecar/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupModelCatalogTestDB(t *testing.T) {
	t.Helper()
	origDB := model.DB
	origSidecarDB := sidecarModel.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Channel{},
		&model.Ability{},
		&model.Model{},
		&model.Vendor{},
		&sidecarModel.ModelSpec{},
	))

	ch := &model.Channel{Id: 1, Name: "test-ch", Status: 1}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "deepseek-ai/DeepSeek-V3",
		ChannelId: 1,
		Enabled:   true,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "gpt-4o",
		ChannelId: 1,
		Enabled:   true,
	}).Error)

	model.DB = db
	sidecarModel.DB = db
	t.Cleanup(func() {
		model.DB = origDB
		sidecarModel.DB = origSidecarDB
	})
}

func TestRegisterModelCatalogRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupModelCatalogTestDB(t)

	engine := gin.New()
	apiRouter := engine.Group("/api")

	// Must not panic due to radix tree route conflicts between /detail, /:model_name and /admin/specs
	RegisterModelCatalogRoutes(apiRouter)

	t.Run("detail route rejects empty model query param", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/model-catalog/detail", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.False(t, resp.Success)
	})

	t.Run("detail route returns slash-containing model successfully", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/model-catalog/detail?model=deepseek-ai%2FDeepSeek-V3", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				ModelName string `json:"model_name"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.True(t, resp.Success, "body=%s", w.Body.String())
		require.Equal(t, "deepseek-ai/DeepSeek-V3", resp.Data.ModelName)
	})

	t.Run("legacy single-segment route remains compatible", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/model-catalog/gpt-4o", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				ModelName string `json:"model_name"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.True(t, resp.Success, "body=%s", w.Body.String())
		require.Equal(t, "gpt-4o", resp.Data.ModelName)
	})
}
