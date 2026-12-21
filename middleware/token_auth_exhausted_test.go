package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupTokenAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	if err := db.AutoMigrate(&model.Token{}); err != nil {
		t.Fatalf("failed to migrate token table: %v", err)
	}

	origDB := model.DB
	origRedis := common.RedisEnabled
	model.DB = db
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = origDB
		common.RedisEnabled = origRedis
	})
	return db
}

func TestTokenAuthReturns402WhenTokenQuotaExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTokenAuthTestDB(t)

	// 1. 有限额令牌 remain_quota = 0
	zeroQuotaToken := &model.Token{
		UserId:         1,
		Name:           "zero-quota",
		Key:            "zero1234quota5678",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		RemainQuota:    0,
		UnlimitedQuota: false,
	}
	if err := db.Create(zeroQuotaToken).Error; err != nil {
		t.Fatalf("failed to seed zeroQuotaToken: %v", err)
	}

	// 2. 已标记为 TokenStatusExhausted 的令牌
	exhaustedToken := &model.Token{
		UserId:         1,
		Name:           "already-exhausted",
		Key:            "exha1234token5678",
		Status:         common.TokenStatusExhausted,
		ExpiredTime:    -1,
		RemainQuota:    0,
		UnlimitedQuota: false,
	}
	if err := db.Create(exhaustedToken).Error; err != nil {
		t.Fatalf("failed to seed exhaustedToken: %v", err)
	}

	router := gin.New()
	router.GET("/v1/models", TokenAuth(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for _, tc := range []struct {
		name       string
		authHeader string
		wantStatus int
		wantSubstr string
	}{
		{
			name:       "limited token with zero remain quota returns 402",
			authHeader: "Bearer sk-" + zeroQuotaToken.Key,
			wantStatus: http.StatusPaymentRequired,
			wantSubstr: string(types.ErrorCodeTokenQuotaExhausted),
		},
		{
			name:       "already exhausted token returns 402",
			authHeader: "Bearer sk-" + exhaustedToken.Key,
			wantStatus: http.StatusPaymentRequired,
			wantSubstr: string(types.ErrorCodeTokenQuotaExhausted),
		},
		{
			name:       "unknown token still returns 401",
			authHeader: "Bearer sk-nonexistentkey1234",
			wantStatus: http.StatusUnauthorized,
			wantSubstr: "invalid",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			req.Header.Set("Authorization", tc.authHeader)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("expected status %d, got %d, body=%s", tc.wantStatus, rec.Code, rec.Body.String())
			}
			if !strings.Contains(strings.ToLower(rec.Body.String()), strings.ToLower(tc.wantSubstr)) {
				t.Fatalf("expected body to contain %q, got %s", tc.wantSubstr, rec.Body.String())
			}
		})
	}
}
