package router

import (
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/sidecar/controller"
	"github.com/gin-gonic/gin"
)

func RegisterModelCatalogRoutes(apiRouter *gin.RouterGroup) {
	// Public catalog endpoints (optional user session auth for private model whitelist visibility)
	catalogRoute := apiRouter.Group("/model-catalog")
	catalogRoute.Use(middleware.TryUserAuth())
	{
		catalogRoute.GET("", controller.GetModelCatalog)
		catalogRoute.GET("/", controller.GetModelCatalog)
		catalogRoute.GET("/detail", controller.GetModelCatalogDetail)
		catalogRoute.GET("/:model_name", controller.GetModelCatalogByName)
	}

	// Admin spec management endpoints
	adminRoute := apiRouter.Group("/model-catalog/admin/specs")
	adminRoute.Use(middleware.AdminAuth())
	{
		adminRoute.GET("", controller.AdminListModelSpecs)
		adminRoute.GET("/", controller.AdminListModelSpecs)
		adminRoute.GET("/:id", controller.AdminGetModelSpec)
		adminRoute.POST("", controller.AdminCreateModelSpec)
		adminRoute.POST("/", controller.AdminCreateModelSpec)
		adminRoute.PUT("", controller.AdminUpdateModelSpec)
		adminRoute.PUT("/", controller.AdminUpdateModelSpec)
		adminRoute.DELETE("/:id", controller.AdminDeleteModelSpec)
	}
}
