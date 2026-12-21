package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func TestAppendOtherRatios_TextAndImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	now := time.Now()
	info := &relaycommon.RelayInfo{
		StartTime:         now,
		FirstResponseTime: now,
		ChannelMeta:       &relaycommon.ChannelMeta{},
		PriceData: types.PriceData{
			ModelPrice:  0.02,
			UsePrice:    true,
			OtherRatios: map[string]float64{"n": 4},
		},
	}

	other := GenerateTextOtherInfo(c, info, 0, 1, 0, 0, 0, 0.02, -1)
	raw, ok := other["other_ratios"].(map[string]float64)
	if !ok {
		t.Fatalf("expected other_ratios map in log other, got %#v", other["other_ratios"])
	}
	if raw["n"] != 4 {
		t.Fatalf("expected other_ratios[n]=4, got %v", raw["n"])
	}
}

func TestAppendOtherRatios_EmptyNotWritten(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	other := make(map[string]interface{})
	appendOtherRatios(info, other)
	if _, exists := other["other_ratios"]; exists {
		t.Fatalf("expected other_ratios omitted when empty, got %#v", other["other_ratios"])
	}
}

func TestAppendOtherRatios_VideoSeconds(t *testing.T) {
	info := &relaycommon.RelayInfo{
		PriceData: types.PriceData{
			OtherRatios: map[string]float64{"seconds": 5, "size": 1},
		},
	}
	other := make(map[string]interface{})
	appendOtherRatios(info, other)
	raw, ok := other["other_ratios"].(map[string]float64)
	if !ok || raw["seconds"] != 5 || raw["size"] != 1 {
		t.Fatalf("unexpected other_ratios: %#v", other["other_ratios"])
	}
}
