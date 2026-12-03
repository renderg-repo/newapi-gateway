package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenOrUserAuthRejectsSpoofedNewApiUserHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	store := cookie.NewStore([]byte("test-secret"))
	r.Use(sessions.Sessions("session", store))

	r.GET("/test/login", func(c *gin.Context) {
		sess := sessions.Default(c)
		sess.Set("id", 42)
		if c.Query("disabled") == "1" {
			sess.Set("status", common.UserStatusDisabled)
		} else {
			sess.Set("status", common.UserStatusEnabled)
		}
		require.NoError(t, sess.Save())
		c.Status(http.StatusOK)
	})

	r.GET("/api/v1/videos/:task_id/content", TokenOrUserAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"id": c.GetInt("id")})
	})

	t.Run("spoofed New-API-User header without session or token is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/videos/task-1/content", nil)
		req.Header.Set("New-API-User", "1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("valid enabled session cookie is allowed", func(t *testing.T) {
		loginReq := httptest.NewRequest(http.MethodGet, "/test/login", nil)
		loginW := httptest.NewRecorder()
		r.ServeHTTP(loginW, loginReq)
		cookies := loginW.Result().Cookies()
		require.NotEmpty(t, cookies)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/videos/task-1/content", nil)
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"id":42`)
	})

	t.Run("disabled user session cookie is rejected", func(t *testing.T) {
		loginReq := httptest.NewRequest(http.MethodGet, "/test/login?disabled=1", nil)
		loginW := httptest.NewRecorder()
		r.ServeHTTP(loginW, loginReq)
		cookies := loginW.Result().Cookies()
		require.NotEmpty(t, cookies)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/videos/task-1/content", nil)
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
	})
}
