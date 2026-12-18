package sora

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func TestTaskAdaptor_EstimateBilling_OpenSourceModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adaptor := &TaskAdaptor{}

	t.Run("开源视频模型默认5秒且不触发sora-2-pro尺寸溢价", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c.Set("task_request", relaycommon.TaskSubmitReq{
			Model:  "minimax-h3-1080p",
			Prompt: "古风女子执伞漫步",
			Size:   "1024x1792",
		})
		info := &relaycommon.RelayInfo{
			OriginModelName: "minimax-h3-1080p",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "minimax-h3-1080p"},
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		}

		ratios := adaptor.EstimateBilling(c, info)
		if ratios["seconds"] != 5 {
			t.Fatalf("expected default seconds=5, got %v", ratios["seconds"])
		}
		if ratios["size"] != 1 {
			t.Fatalf("expected size ratio=1 for open-source model, got %v", ratios["size"])
		}
	})

	t.Run("Sora模型保持默认4秒与1792x1024尺寸溢价", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c.Set("task_request", relaycommon.TaskSubmitReq{
			Model:  "sora-2-pro",
			Prompt: "ocean wave",
			Size:   "1792x1024",
		})
		info := &relaycommon.RelayInfo{
			OriginModelName: "sora-2-pro",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "sora-2-pro"},
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		}

		ratios := adaptor.EstimateBilling(c, info)
		if ratios["seconds"] != 4 {
			t.Fatalf("expected sora default seconds=4, got %v", ratios["seconds"])
		}
		if ratios["size"] != 1.666667 {
			t.Fatalf("expected sora-2-pro size ratio=1.666667, got %v", ratios["size"])
		}
	})

	t.Run("TaskSubmitReq兼容数字seconds与多参考图", func(t *testing.T) {
		raw := []byte(`{"model":"minimax-h3-ref","prompt":"<Picture 1> 下车","seconds":6,"reference_images":["https://example.com/a.png","https://example.com/b.png"]}`)
		var req relaycommon.TaskSubmitReq
		if err := common.Unmarshal(raw, &req); err != nil {
			t.Fatalf("unmarshal failed: %v", err)
		}
		if req.Seconds != "6" {
			t.Fatalf("expected seconds='6', got %q", req.Seconds)
		}
		if !req.HasImage() {
			t.Fatalf("expected HasImage()=true when reference_images provided")
		}

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c.Set("task_request", req)
		info := &relaycommon.RelayInfo{
			OriginModelName: "minimax-h3-ref",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "minimax-h3-ref"},
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionGenerate},
		}
		ratios := adaptor.EstimateBilling(c, info)
		if ratios["seconds"] != 6 {
			t.Fatalf("expected seconds=6, got %v", ratios["seconds"])
		}
	})
}
