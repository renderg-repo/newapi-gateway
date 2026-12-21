package sora

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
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

func TestTaskAdaptor_AdjustBillingOnSubmit(t *testing.T) {
	adaptor := &TaskAdaptor{}

	t.Run("用户传1秒但上游实际钳位为2秒时按实际秒数校准", func(t *testing.T) {
		info := &relaycommon.RelayInfo{
			OriginModelName: "minimax-h3-1080p",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionTextGenerate},
			PriceData: types.PriceData{
				ModelPrice:  0.06,
				UsePrice:    true,
				Quota:       30000,
				OtherRatios: map[string]float64{"seconds": 1, "size": 1},
			},
		}
		taskData := []byte(`{"id":"video_1","status":"queued","seconds":"2","size":"1920x1080"}`)

		adjusted := adaptor.AdjustBillingOnSubmit(info, taskData)
		if adjusted == nil {
			t.Fatalf("expected adjusted ratios, got nil")
		}
		if adjusted["seconds"] != 2 {
			t.Fatalf("expected seconds=2, got %v", adjusted["seconds"])
		}
		if adjusted["size"] != 1 {
			t.Fatalf("expected size=1 preserved, got %v", adjusted["size"])
		}
	})

	t.Run("兼容数字与小数seconds且保留原有size倍率", func(t *testing.T) {
		info := &relaycommon.RelayInfo{
			OriginModelName: "sora-2-pro",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionTextGenerate},
			PriceData: types.PriceData{
				ModelPrice:  0.5,
				UsePrice:    true,
				Quota:       1666667,
				OtherRatios: map[string]float64{"seconds": 4, "size": 1.666667},
			},
		}
		taskData := []byte(`{"id":"video_2","status":"queued","seconds":8}`)

		adjusted := adaptor.AdjustBillingOnSubmit(info, taskData)
		if adjusted == nil || adjusted["seconds"] != 8 || adjusted["size"] != 1.666667 {
			t.Fatalf("unexpected adjusted ratios: %+v", adjusted)
		}
	})

	t.Run("上游返回与预估一致时返回nil不触发多余结算", func(t *testing.T) {
		info := &relaycommon.RelayInfo{
			OriginModelName: "minimax-h3-max",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionTextGenerate},
			PriceData: types.PriceData{
				OtherRatios: map[string]float64{"seconds": 5, "size": 1},
			},
		}
		taskData := []byte(`{"id":"video_3","status":"queued","seconds":"5"}`)

		if adjusted := adaptor.AdjustBillingOnSubmit(info, taskData); adjusted != nil {
			t.Fatalf("expected nil when seconds unchanged, got %+v", adjusted)
		}
	})

	t.Run("remix路径或上游未返回seconds时跳过调整", func(t *testing.T) {
		remixInfo := &relaycommon.RelayInfo{
			OriginModelName: "minimax-h3-1080p",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionRemix},
			PriceData: types.PriceData{
				OtherRatios: map[string]float64{"seconds": 5, "size": 1},
			},
		}
		if adjusted := adaptor.AdjustBillingOnSubmit(remixInfo, []byte(`{"id":"v","seconds":"8"}`)); adjusted != nil {
			t.Fatalf("expected nil for remix, got %+v", adjusted)
		}

		noSecInfo := &relaycommon.RelayInfo{
			OriginModelName: "minimax-h3-1080p",
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionTextGenerate},
			PriceData: types.PriceData{
				OtherRatios: map[string]float64{"seconds": 5, "size": 1},
			},
		}
		if adjusted := adaptor.AdjustBillingOnSubmit(noSecInfo, []byte(`{"id":"v"}`)); adjusted != nil {
			t.Fatalf("expected nil when seconds absent, got %+v", adjusted)
		}
	})
}
