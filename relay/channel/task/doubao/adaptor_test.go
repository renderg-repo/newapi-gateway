package doubao

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func TestResolveDoubaoResolutionAndRatio(t *testing.T) {
	cases := []struct {
		name      string
		req       relaycommon.TaskSubmitReq
		wantRes   string
		wantRatio string
	}{
		{
			name:      "1920x1080推导1080p与16:9",
			req:       relaycommon.TaskSubmitReq{Size: "1920x1080"},
			wantRes:   "1080p",
			wantRatio: "16:9",
		},
		{
			name:      "1080x1920推导1080p与9:16",
			req:       relaycommon.TaskSubmitReq{Size: "1080x1920"},
			wantRes:   "1080p",
			wantRatio: "9:16",
		},
		{
			name:      "1024x1024推导720p与1:1",
			req:       relaycommon.TaskSubmitReq{Size: "1024x1024"},
			wantRes:   "720p",
			wantRatio: "1:1",
		},
		{
			name: "显式metadata.resolution与aspect_ratio优先",
			req: relaycommon.TaskSubmitReq{
				Size: "1920x1080",
				Metadata: map[string]interface{}{
					"resolution":   "720p",
					"aspect_ratio": "4:3",
				},
			},
			wantRes:   "720p",
			wantRatio: "4:3",
		},
		{
			name:      "3840x2160推导4k",
			req:       relaycommon.TaskSubmitReq{Size: "3840x2160"},
			wantRes:   "4k",
			wantRatio: "16:9",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveDoubaoResolution(&tc.req); got != tc.wantRes {
				t.Fatalf("resolution: got %q, want %q", got, tc.wantRes)
			}
			if got := resolveDoubaoRatio(&tc.req); got != tc.wantRatio {
				t.Fatalf("ratio: got %q, want %q", got, tc.wantRatio)
			}
		})
	}
}

func TestConvertToRequestPayload_ForwardsResolutionRatioAndDuration(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := &relaycommon.TaskSubmitReq{
		Model:    "doubao-seedance-2-5",
		Prompt:   "日出云海航拍",
		Size:     "1920x1080",
		Duration: 5,
		Metadata: map[string]interface{}{
			"aspect_ratio": "16:9",
		},
	}

	payload, err := adaptor.convertToRequestPayload(req)
	if err != nil {
		t.Fatalf("convertToRequestPayload failed: %v", err)
	}
	if payload.Resolution != "1080p" {
		t.Fatalf("expected resolution=1080p, got %q", payload.Resolution)
	}
	if payload.Ratio != "16:9" {
		t.Fatalf("expected ratio=16:9, got %q", payload.Ratio)
	}
	if payload.Duration == nil || int(*payload.Duration) != 5 {
		t.Fatalf("expected duration=5, got %v", payload.Duration)
	}
}

func TestEstimateBilling_UsesSizeDerived1080pTier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adaptor := &TaskAdaptor{}
	info := &relaycommon.RelayInfo{OriginModelName: "doubao-seedance-2-0-260128"}

	t.Run("size=1920x1080命中1080p档位", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", nil)
		c.Set("task_request", relaycommon.TaskSubmitReq{
			Model:    "doubao-seedance-2-0-260128",
			Prompt:   "航拍雪山",
			Size:     "1920x1080",
			Duration: 5,
		})

		ratios := adaptor.EstimateBilling(c, info)
		if ratios == nil {
			t.Fatalf("expected video_input ratio for 1080p, got nil")
		}
		// defaultTableJSON 中 480p/720p=46, 1080p=51, 4k=26(最低基准)
		want := 51.0 / 26.0
		if math.Abs(ratios["video_input"]-want) > 1e-6 {
			t.Fatalf("expected video_input=%v, got %v", want, ratios["video_input"])
		}
	})

	t.Run("size=3840x2160命中4k基准档返回nil", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", nil)
		c.Set("task_request", relaycommon.TaskSubmitReq{
			Model:  "doubao-seedance-2-0-260128",
			Prompt: "航拍雪山",
			Size:   "3840x2160",
		})

		if ratios := adaptor.EstimateBilling(c, info); ratios != nil {
			t.Fatalf("expected nil for base tier ratio=1.0, got %+v", ratios)
		}
	})
}
