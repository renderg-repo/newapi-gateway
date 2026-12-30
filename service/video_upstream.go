package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// UpstreamVideoError carries HTTP-friendly status & error details for callers.
type UpstreamVideoError struct {
	StatusCode int
	ErrorType  string
	Message    string
	Err        error
}

func (e *UpstreamVideoError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

// UpstreamVideoSource describes how to fetch a completed task's video stream
// using the owning channel's credentials and proxy settings.
type UpstreamVideoSource struct {
	Client   *http.Client
	Request  *http.Request
	VideoURL string
	DataURL  string
	Mode     model.VideoFetchMode
}

// ShouldSkipVideoURLSSRFValidation reports whether the upstream video URL is
// constructed from an admin-configured channel base_url rather than user input.
func ShouldSkipVideoURLSSRFValidation(mode model.VideoFetchMode) bool {
	return mode == model.VideoFetchModeChannelDownload || mode == model.VideoFetchModeProviderContent
}

// ResolveUpstreamVideo constructs an authenticated upstream HTTP request (or
// returns a data: URI) for any video channel mode, shared by live VideoProxy
// and background StudioArchiver.
func ResolveUpstreamVideo(ctx context.Context, task *model.Task) (*UpstreamVideoSource, *UpstreamVideoError) {
	if task == nil {
		return nil, &UpstreamVideoError{
			StatusCode: http.StatusNotFound,
			ErrorType:  "invalid_request_error",
			Message:    "Task not found",
		}
	}
	taskID := task.TaskID
	channel, err := model.CacheGetChannel(task.ChannelId)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Failed to get channel for task %s: %s", taskID, err.Error()))
		return nil, &UpstreamVideoError{
			StatusCode: http.StatusInternalServerError,
			ErrorType:  "server_error",
			Message:    "Failed to retrieve channel information",
			Err:        err,
		}
	}
	baseURL := channel.GetBaseURL()
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}

	proxy := channel.GetSetting().Proxy
	client, err := GetHttpClientWithProxy(proxy)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Failed to create proxy client for task %s: %s", taskID, err.Error()))
		return nil, &UpstreamVideoError{
			StatusCode: http.StatusInternalServerError,
			ErrorType:  "server_error",
			Message:    "Failed to create proxy client",
			Err:        err,
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "", nil)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Failed to create request: %s", err.Error()))
		return nil, &UpstreamVideoError{
			StatusCode: http.StatusInternalServerError,
			ErrorType:  "server_error",
			Message:    "Failed to create proxy request",
			Err:        err,
		}
	}

	// 优先使用轮询时持久化的抓取模式；历史任务按渠道能力实时推断。
	mode := task.PrivateData.VideoFetchMode
	if mode == "" {
		mode = taskcommon.ResolveVideoFetchMode(channel)
	}

	var videoURL string
	switch mode {
	case model.VideoFetchModeChannelDownload:
		videoURL = fmt.Sprintf("%s/api/v3/contents/generations/tasks/%s/download",
			baseURL,
			task.GetUpstreamTaskID(),
		)
		if upModel := task.Properties.UpstreamModelName; upModel != "" {
			videoURL += "?model=" + url.QueryEscape(upModel)
		}
		req.Header.Set("Authorization", "Bearer "+channel.Key)
	case model.VideoFetchModeDirectURL:
		videoURL = task.GetResultURL()
	case model.VideoFetchModeProviderContent:
		videoURL = fmt.Sprintf("%s/v1/videos/%s/content", baseURL, task.GetUpstreamTaskID())
		req.Header.Set("Authorization", "Bearer "+channel.Key)
	case model.VideoFetchModeProviderResolve:
		switch channel.Type {
		case constant.ChannelTypeGemini:
			apiKey := task.PrivateData.Key
			if apiKey == "" {
				logger.LogError(ctx, fmt.Sprintf("Missing stored API key for Gemini task %s", taskID))
				return nil, &UpstreamVideoError{
					StatusCode: http.StatusInternalServerError,
					ErrorType:  "server_error",
					Message:    "API key not stored for task",
				}
			}
			videoURL, err = resolveGeminiVideoURL(channel, task, apiKey)
			if err != nil {
				logger.LogError(ctx, fmt.Sprintf("Failed to resolve Gemini video URL for task %s: %s", taskID, err.Error()))
				return nil, &UpstreamVideoError{
					StatusCode: http.StatusBadGateway,
					ErrorType:  "server_error",
					Message:    "Failed to resolve Gemini video URL",
					Err:        err,
				}
			}
			req.Header.Set("x-goog-api-key", apiKey)
		case constant.ChannelTypeVertexAi:
			videoURL, err = resolveVertexVideoURL(channel, task)
			if err != nil {
				logger.LogError(ctx, fmt.Sprintf("Failed to resolve Vertex video URL for task %s: %s", taskID, err.Error()))
				return nil, &UpstreamVideoError{
					StatusCode: http.StatusBadGateway,
					ErrorType:  "server_error",
					Message:    "Failed to resolve Vertex video URL",
					Err:        err,
				}
			}
		default:
			logger.LogError(ctx, fmt.Sprintf("Unsupported provider_resolve channel type %d for task %s", channel.Type, taskID))
			return nil, &UpstreamVideoError{
				StatusCode: http.StatusInternalServerError,
				ErrorType:  "server_error",
				Message:    "Unsupported video channel type",
			}
		}
	default:
		videoURL = task.GetResultURL()
	}

	videoURL = strings.TrimSpace(videoURL)
	if videoURL == "" {
		logger.LogError(ctx, fmt.Sprintf("Video URL is empty for task %s", taskID))
		return nil, &UpstreamVideoError{
			StatusCode: http.StatusBadGateway,
			ErrorType:  "server_error",
			Message:    "Failed to fetch video content",
		}
	}

	if strings.HasPrefix(videoURL, "data:") {
		return &UpstreamVideoSource{
			DataURL: videoURL,
			Mode:    mode,
		}, nil
	}

	fetchSetting := system_setting.GetFetchSetting()
	if !ShouldSkipVideoURLSSRFValidation(mode) {
		if err := common.ValidateURLWithFetchSetting(
			videoURL,
			fetchSetting.EnableSSRFProtection,
			fetchSetting.AllowPrivateIp,
			fetchSetting.DomainFilterMode,
			fetchSetting.IpFilterMode,
			fetchSetting.DomainList,
			fetchSetting.IpList,
			fetchSetting.AllowedPorts,
			fetchSetting.ApplyIPFilterForDomain,
		); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Video URL blocked for task %s: %v", taskID, err))
			return nil, &UpstreamVideoError{
				StatusCode: http.StatusForbidden,
				ErrorType:  "server_error",
				Message:    fmt.Sprintf("request blocked: %v", err),
				Err:        err,
			}
		}
	}

	parsedURL, err := url.Parse(videoURL)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Failed to parse URL %s: %s", videoURL, err.Error()))
		return nil, &UpstreamVideoError{
			StatusCode: http.StatusInternalServerError,
			ErrorType:  "server_error",
			Message:    "Failed to create proxy request",
			Err:        err,
		}
	}
	req.URL = parsedURL

	return &UpstreamVideoSource{
		Client:   client,
		Request:  req,
		VideoURL: videoURL,
		Mode:     mode,
	}, nil
}

// DecodeVideoDataURL parses a base64-encoded data: video URI into raw bytes and MIME type.
func DecodeVideoDataURL(dataURL string) ([]byte, string, error) {
	parts := strings.SplitN(dataURL, ",", 2)
	if len(parts) != 2 {
		return nil, "", fmt.Errorf("invalid data url")
	}
	header := parts[0]
	payload := parts[1]
	if !strings.HasPrefix(header, "data:") || !strings.Contains(header, ";base64") {
		return nil, "", fmt.Errorf("unsupported data url")
	}
	mimeType := strings.TrimPrefix(header, "data:")
	mimeType = strings.TrimSuffix(mimeType, ";base64")
	if mimeType == "" {
		mimeType = "video/mp4"
	}
	videoBytes, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		videoBytes, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return nil, "", err
		}
	}
	return videoBytes, mimeType, nil
}

func resolveGeminiVideoURL(channel *model.Channel, task *model.Task, apiKey string) (string, error) {
	if channel == nil || task == nil {
		return "", fmt.Errorf("invalid channel or task")
	}

	if u := extractGeminiVideoURLFromTaskData(task); u != "" {
		return ensureVideoAPIKey(u, apiKey), nil
	}

	baseURL := constant.ChannelBaseURLs[channel.Type]
	if channel.GetBaseURL() != "" {
		baseURL = channel.GetBaseURL()
	}

	if GetTaskAdaptorFunc == nil {
		return "", fmt.Errorf("task adaptor resolver not initialized")
	}
	adaptor := GetTaskAdaptorFunc(constant.TaskPlatform(strconv.Itoa(channel.Type)))
	if adaptor == nil {
		return "", fmt.Errorf("gemini task adaptor not found")
	}

	if apiKey == "" {
		return "", fmt.Errorf("api key not available for task")
	}

	proxy := channel.GetSetting().Proxy
	resp, err := adaptor.FetchTask(baseURL, apiKey, map[string]any{
		"task_id": task.GetUpstreamTaskID(),
		"action":  task.Action,
	}, proxy)
	if err != nil {
		return "", fmt.Errorf("fetch task failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read task response failed: %w", err)
	}

	taskInfo, parseErr := adaptor.ParseTaskResult(body)
	if parseErr == nil && taskInfo != nil && taskInfo.RemoteUrl != "" {
		return ensureVideoAPIKey(taskInfo.RemoteUrl, apiKey), nil
	}

	if u := extractGeminiVideoURLFromPayload(body); u != "" {
		return ensureVideoAPIKey(u, apiKey), nil
	}

	if parseErr != nil {
		return "", fmt.Errorf("parse task result failed: %w", parseErr)
	}

	return "", fmt.Errorf("gemini video url not found")
}

func extractGeminiVideoURLFromTaskData(task *model.Task) string {
	if task == nil || len(task.Data) == 0 {
		return ""
	}
	var payload map[string]any
	if err := common.Unmarshal(task.Data, &payload); err != nil {
		return ""
	}
	return extractGeminiVideoURLFromMap(payload)
}

func extractGeminiVideoURLFromPayload(body []byte) string {
	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return extractGeminiVideoURLFromMap(payload)
}

func extractGeminiVideoURLFromMap(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if uri, ok := payload["uri"].(string); ok && uri != "" {
		return uri
	}
	if resp, ok := payload["response"].(map[string]any); ok {
		if uri := extractGeminiVideoURLFromResponse(resp); uri != "" {
			return uri
		}
	}
	return ""
}

func extractGeminiVideoURLFromResponse(resp map[string]any) string {
	if resp == nil {
		return ""
	}
	if gvr, ok := resp["generateVideoResponse"].(map[string]any); ok {
		if uri := extractGeminiVideoURLFromGeneratedSamples(gvr); uri != "" {
			return uri
		}
	}
	if videos, ok := resp["videos"].([]any); ok {
		for _, video := range videos {
			if vm, ok := video.(map[string]any); ok {
				if uri, ok := vm["uri"].(string); ok && uri != "" {
					return uri
				}
			}
		}
	}
	if uri, ok := resp["video"].(string); ok && uri != "" {
		return uri
	}
	if uri, ok := resp["uri"].(string); ok && uri != "" {
		return uri
	}
	return ""
}

func extractGeminiVideoURLFromGeneratedSamples(gvr map[string]any) string {
	if gvr == nil {
		return ""
	}
	if samples, ok := gvr["generatedSamples"].([]any); ok {
		for _, sample := range samples {
			if sm, ok := sample.(map[string]any); ok {
				if video, ok := sm["video"].(map[string]any); ok {
					if uri, ok := video["uri"].(string); ok && uri != "" {
						return uri
					}
				}
			}
		}
	}
	return ""
}

func resolveVertexVideoURL(channel *model.Channel, task *model.Task) (string, error) {
	if channel == nil || task == nil {
		return "", fmt.Errorf("invalid channel or task")
	}
	if u := strings.TrimSpace(task.GetResultURL()); u != "" && !isTaskProxyContentURL(u, task.TaskID) {
		return u, nil
	}
	if u := extractVertexVideoURLFromTaskData(task); u != "" {
		return u, nil
	}

	baseURL := constant.ChannelBaseURLs[channel.Type]
	if channel.GetBaseURL() != "" {
		baseURL = channel.GetBaseURL()
	}

	if GetTaskAdaptorFunc == nil {
		return "", fmt.Errorf("task adaptor resolver not initialized")
	}
	adaptor := GetTaskAdaptorFunc(constant.TaskPlatform(strconv.Itoa(channel.Type)))
	if adaptor == nil {
		return "", fmt.Errorf("vertex task adaptor not found")
	}

	key := getVertexTaskKey(channel, task)
	if key == "" {
		return "", fmt.Errorf("vertex key not available for task")
	}

	resp, err := adaptor.FetchTask(baseURL, key, map[string]any{
		"task_id": task.GetUpstreamTaskID(),
		"action":  task.Action,
	}, channel.GetSetting().Proxy)
	if err != nil {
		return "", fmt.Errorf("fetch task failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read task response failed: %w", err)
	}

	taskInfo, parseErr := adaptor.ParseTaskResult(body)
	if parseErr == nil && taskInfo != nil && strings.TrimSpace(taskInfo.Url) != "" {
		return taskInfo.Url, nil
	}
	if u := extractVertexVideoURLFromPayload(body); u != "" {
		return u, nil
	}
	if parseErr != nil {
		return "", fmt.Errorf("parse task result failed: %w", parseErr)
	}
	return "", fmt.Errorf("vertex video url not found")
}

func isTaskProxyContentURL(rawURL string, taskID string) bool {
	if strings.TrimSpace(rawURL) == "" || strings.TrimSpace(taskID) == "" {
		return false
	}
	return strings.Contains(rawURL, "/v1/videos/"+taskID+"/content")
}

func getVertexTaskKey(channel *model.Channel, task *model.Task) string {
	if task != nil {
		if key := strings.TrimSpace(task.PrivateData.Key); key != "" {
			return key
		}
	}
	if channel == nil {
		return ""
	}
	keys := channel.GetKeys()
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key != "" {
			return key
		}
	}
	return strings.TrimSpace(channel.Key)
}

func extractVertexVideoURLFromTaskData(task *model.Task) string {
	if task == nil || len(task.Data) == 0 {
		return ""
	}
	return extractVertexVideoURLFromPayload(task.Data)
}

func extractVertexVideoURLFromPayload(body []byte) string {
	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		return ""
	}
	resp, ok := payload["response"].(map[string]any)
	if !ok || resp == nil {
		return ""
	}

	if videos, ok := resp["videos"].([]any); ok && len(videos) > 0 {
		if video, ok := videos[0].(map[string]any); ok && video != nil {
			if b64, _ := video["bytesBase64Encoded"].(string); strings.TrimSpace(b64) != "" {
				mime, _ := video["mimeType"].(string)
				enc, _ := video["encoding"].(string)
				return buildVideoDataURL(mime, enc, b64)
			}
		}
	}
	if b64, _ := resp["bytesBase64Encoded"].(string); strings.TrimSpace(b64) != "" {
		enc, _ := resp["encoding"].(string)
		return buildVideoDataURL("", enc, b64)
	}
	if video, _ := resp["video"].(string); strings.TrimSpace(video) != "" {
		if strings.HasPrefix(video, "data:") || strings.HasPrefix(video, "http://") || strings.HasPrefix(video, "https://") {
			return video
		}
		enc, _ := resp["encoding"].(string)
		return buildVideoDataURL("", enc, video)
	}
	return ""
}

func buildVideoDataURL(mimeType string, encoding string, base64Data string) string {
	mime := strings.TrimSpace(mimeType)
	if mime == "" {
		enc := strings.TrimSpace(encoding)
		if enc == "" {
			enc = "mp4"
		}
		if strings.Contains(enc, "/") {
			mime = enc
		} else {
			mime = "video/" + enc
		}
	}
	return "data:" + mime + ";base64," + base64Data
}

func ensureVideoAPIKey(uri, key string) string {
	if key == "" || uri == "" {
		return uri
	}
	if strings.Contains(uri, "key=") {
		return uri
	}
	if strings.Contains(uri, "?") {
		return fmt.Sprintf("%s&key=%s", uri, key)
	}
	return fmt.Sprintf("%s?key=%s", uri, key)
}
