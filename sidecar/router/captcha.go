package router

import (
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/sidecar/controller"
	"github.com/gin-gonic/gin"
)

func RegisterCaptchaRoutes(r *gin.RouterGroup) {
	captchaGroup := r.Group("/captcha")
	captchaGroup.Use(middleware.CriticalRateLimit())
	{
		captchaGroup.GET("/get", controller.GetCaptcha)
		captchaGroup.POST("/verify", controller.VerifyCaptcha)
	}
}
