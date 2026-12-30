package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

func SetVideoRouter(router *gin.Engine) {
	// Video proxy: accepts either session auth (dashboard) or token auth (API clients)
	videoProxyRouter := router.Group("/v1")
	videoProxyRouter.Use(middleware.RouteTag("relay"))
	videoProxyRouter.Use(middleware.TokenOrUserAuth())
	{
		videoProxyRouter.GET("/videos/:task_id/content", controller.VideoProxy)
	}

	// Alias under /api/v1: the APIToken frontend proxies dashboard API calls
	// with the /api prefix preserved, so its video preview requests arrive as
	// /api/v1/videos/:task_id/content instead of /v1/videos/:task_id/content.
	apiVideoProxyRouter := router.Group("/api/v1")
	apiVideoProxyRouter.Use(middleware.RouteTag("relay"))
	apiVideoProxyRouter.Use(middleware.TokenOrUserAuth())
	{
		apiVideoProxyRouter.GET("/videos/:task_id/content", controller.VideoProxy)
	}

	// Guest trial video stream proxy: registered outside gzip middleware for smooth MP4 streaming
	guestVideoProxyRouter := router.Group("/api/guest")
	guestVideoProxyRouter.Use(middleware.RouteTag("relay"))
	guestVideoProxyRouter.Use(middleware.TryUserAuth())
	{
		guestVideoProxyRouter.GET("/videos/:task_id/content", controller.GetGuestVideoContent)
	}

	// Studio personal works media streaming (MP4 Range 206 & cover JPEG): registered outside gzip middleware
	studioMediaRouter := router.Group("/api/studio")
	studioMediaRouter.Use(middleware.RouteTag("relay"))
	studioMediaRouter.Use(middleware.TryUserAuth(), controller.StudioSession)
	{
		studioMediaRouter.GET("/works/:id/content", controller.StudioWorkContent)
		studioMediaRouter.HEAD("/works/:id/content", controller.StudioWorkContent)
		studioMediaRouter.GET("/works/:id/cover", controller.StudioWorkCover)
		studioMediaRouter.HEAD("/works/:id/cover", controller.StudioWorkCover)
	}

	videoV1Router := router.Group("/v1")
	videoV1Router.Use(middleware.RouteTag("relay"))
	videoV1Router.Use(middleware.TokenAuth(), middleware.Distribute())
	{
		videoV1Router.POST("/video/generations", controller.RelayTask)
		videoV1Router.GET("/video/generations/:task_id", controller.RelayTaskFetch)
		videoV1Router.POST("/videos/:video_id/remix", controller.RelayTask)
	}
	// openai compatible API video routes
	// docs: https://platform.openai.com/docs/api-reference/videos/create
	{
		videoV1Router.POST("/videos", controller.RelayTask)
		videoV1Router.GET("/videos/:task_id", controller.RelayTaskFetch)
	}

	klingV1Router := router.Group("/kling/v1")
	klingV1Router.Use(middleware.RouteTag("relay"))
	klingV1Router.Use(middleware.KlingRequestConvert(), middleware.TokenAuth(), middleware.Distribute())
	{
		klingV1Router.POST("/videos/text2video", controller.RelayTask)
		klingV1Router.POST("/videos/image2video", controller.RelayTask)
		klingV1Router.GET("/videos/text2video/:task_id", controller.RelayTaskFetch)
		klingV1Router.GET("/videos/image2video/:task_id", controller.RelayTaskFetch)
	}

	// Jimeng official API routes - direct mapping to official API format
	jimengOfficialGroup := router.Group("jimeng")
	jimengOfficialGroup.Use(middleware.RouteTag("relay"))
	jimengOfficialGroup.Use(middleware.JimengRequestConvert(), middleware.TokenAuth(), middleware.Distribute())
	{
		// Maps to: /?Action=CVSync2AsyncSubmitTask&Version=2022-08-31 and /?Action=CVSync2AsyncGetResult&Version=2022-08-31
		jimengOfficialGroup.POST("/", controller.RelayTask)
	}
}
