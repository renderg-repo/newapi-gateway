package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// videoProxyError returns a standardized OpenAI-style error response.
func videoProxyError(c *gin.Context, status int, errType, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
		},
	})
}

func VideoProxy(c *gin.Context) {
	taskID := c.Param("task_id")
	if taskID == "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "task_id is required")
		return
	}

	userID := c.GetInt("id")
	task, exists, err := model.GetByTaskId(userID, taskID)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to query task %s: %s", taskID, err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to query task")
		return
	}
	if !exists || task == nil {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}

	if task.Status != model.TaskStatusSuccess {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Task is not completed yet, current status: %s", task.Status))
		return
	}

	proxyVideoTask(c, task)
}

func proxyVideoTask(c *gin.Context, task *model.Task) {
	proxyVideoTaskWithCache(c, task, "public, max-age=86400")
}

func proxyVideoTaskPrivate(c *gin.Context, task *model.Task) {
	proxyVideoTaskWithCache(c, task, "private, no-store")
}

func proxyVideoTaskWithCache(c *gin.Context, task *model.Task, cacheControl string) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	src, uErr := service.ResolveUpstreamVideo(ctx, task)
	if uErr != nil {
		videoProxyError(c, uErr.StatusCode, uErr.ErrorType, uErr.Message)
		return
	}

	if src.DataURL != "" {
		if err := writeVideoDataURL(c, src.DataURL, cacheControl); err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to decode video data URL for task %s: %s", task.TaskID, err.Error()))
			videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
		}
		return
	}

	streamUpstreamVideoWithCache(c, src.Client, src.Request, src.VideoURL, cacheControl)
}

var videoProxySafeHeaders = []string{
	"Content-Type",
	"Content-Length",
	"Content-Range",
	"Accept-Ranges",
	"ETag",
	"Last-Modified",
}

func streamUpstreamVideo(c *gin.Context, client *http.Client, req *http.Request, videoURL string) {
	streamUpstreamVideoWithCache(c, client, req, videoURL, "public, max-age=86400")
}

func streamUpstreamVideoWithCache(c *gin.Context, client *http.Client, req *http.Request, videoURL string, cacheControl string) {
	if rangeHeader := strings.TrimSpace(c.GetHeader("Range")); rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}

	resp, err := client.Do(req)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to fetch video from %s: %s", videoURL, err.Error()))
		videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("Upstream video expired or not found (status %d) for %s", resp.StatusCode, videoURL))
		videoProxyError(c, http.StatusGone, "video_expired", "Video file has expired and is no longer available")
		return
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Upstream returned status %d for %s", resp.StatusCode, videoURL))
		videoProxyError(c, http.StatusBadGateway, "server_error",
			fmt.Sprintf("Upstream service returned status %d", resp.StatusCode))
		return
	}

	for _, key := range videoProxySafeHeaders {
		if val := resp.Header.Get(key); val != "" {
			c.Writer.Header().Set(key, val)
		}
	}
	if c.Writer.Header().Get("Content-Type") == "" {
		c.Writer.Header().Set("Content-Type", "video/mp4")
	}

	if cacheControl != "" {
		c.Writer.Header().Set("Cache-Control", cacheControl)
	}
	c.Writer.WriteHeader(resp.StatusCode)
	if c.Request.Method == http.MethodHead {
		return
	}
	if _, err = io.Copy(c.Writer, resp.Body); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to stream video content: %s", err.Error()))
	}
}

func writeVideoDataURL(c *gin.Context, dataURL string, cacheControl string) error {
	videoBytes, mimeType, err := service.DecodeVideoDataURL(dataURL)
	if err != nil {
		return err
	}
	c.Writer.Header().Set("Content-Type", mimeType)
	if cacheControl != "" {
		c.Writer.Header().Set("Cache-Control", cacheControl)
	}
	c.Writer.WriteHeader(http.StatusOK)
	if c.Request.Method == http.MethodHead {
		return nil
	}
	_, err = c.Writer.Write(videoBytes)
	return err
}

// shouldSkipVideoURLSSRFValidation delegates to service.ShouldSkipVideoURLSSRFValidation
// to keep existing controller-level callers and tests compatible.
func shouldSkipVideoURLSSRFValidation(mode model.VideoFetchMode) bool {
	return service.ShouldSkipVideoURLSSRFValidation(mode)
}
