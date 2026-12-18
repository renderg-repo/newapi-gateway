package service

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/video_price_setting"
)

func TestBuildCatalogModel_VideoPriceVariantsNoDouble(t *testing.T) {
	// 备份并还原全局视频价格表与分组倍率，避免污染同包其他测试
	origVideoSetting, ok := config.GlobalConfig.Get("video_price_table").(*video_price_setting.VideoPriceSetting)
	if !ok || origVideoSetting == nil {
		t.Fatalf("video_price_table config not registered")
	}
	origTable := origVideoSetting.Table
	origGroupRatioJSON := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		_ = config.GlobalConfig.LoadFromDB(map[string]string{"video_price_table.table": origTable})
		_ = ratio_setting.UpdateGroupRatioByJSONString(origGroupRatioJSON)
	})

	// 模拟线上 doubao-seedance-2-5 的官方 9.5 折价格表（单位本身已是元/百万 token）
	testTable := `{
		"doubao-seedance-2-5": [
			{"resolution": "480p/720p", "has_video": false, "price": 66.5},
			{"resolution": "480p/720p", "has_video": true,  "price": 39.9},
			{"resolution": "1080p",     "has_video": false, "price": 73.15},
			{"resolution": "1080p",     "has_video": true,  "price": 43.7}
		]
	}`
	if err := config.GlobalConfig.LoadFromDB(map[string]string{"video_price_table.table": testTable}); err != nil {
		t.Fatalf("load video_price_table failed: %v", err)
	}
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"default": 1.0, "vip": 0.8}`); err != nil {
		t.Fatalf("update group ratio failed: %v", err)
	}

	t.Run("default 分组倍率 1.0 时直接返回 9.5 折原值不乘 2", func(t *testing.T) {
		cm := buildCatalogModel(model.Pricing{
			ModelName:       "doubao-seedance-2-5",
			ModelRatio:      33.25,
			CompletionRatio: 1,
			EnableGroup:     []string{"default"},
		}, nil)

		if !cm.HasVariablePricing {
			t.Fatalf("expected HasVariablePricing=true")
		}
		if math.Abs(cm.InputPrice-66.5) > 1e-9 {
			t.Fatalf("expected base InputPrice=66.5, got %v", cm.InputPrice)
		}
		if len(cm.PriceVariants) != 4 {
			t.Fatalf("expected 4 variants, got %d", len(cm.PriceVariants))
		}

		want := map[string]float64{
			"1080p|false":     73.15,
			"1080p|true":      43.7,
			"480p/720p|false": 66.5,
			"480p/720p|true":  39.9,
		}
		for _, v := range cm.PriceVariants {
			key := v.Resolution + "|false"
			if v.HasVideo {
				key = v.Resolution + "|true"
			}
			expected, exists := want[key]
			if !exists {
				t.Fatalf("unexpected variant key %q", key)
			}
			if math.Abs(v.InputPrice-expected) > 1e-9 {
				t.Fatalf("variant %s: got %v, want %v (must not double)", key, v.InputPrice, expected)
			}
		}
	})

	t.Run("非 1.0 分组倍率按 minGroupRatio 等比缩放且不乘 2", func(t *testing.T) {
		cm := buildCatalogModel(model.Pricing{
			ModelName:       "doubao-seedance-2-5",
			ModelRatio:      33.25,
			CompletionRatio: 1,
			EnableGroup:     []string{"default", "vip"},
		}, nil)

		// minGroupRatio("default"=1.0, "vip"=0.8) = 0.8
		if math.Abs(cm.InputPrice-66.5*0.8) > 1e-9 {
			t.Fatalf("expected scaled base InputPrice=%v, got %v", 66.5*0.8, cm.InputPrice)
		}
		for _, v := range cm.PriceVariants {
			if v.Resolution == "480p/720p" && !v.HasVideo {
				if math.Abs(v.InputPrice-66.5*0.8) > 1e-9 {
					t.Fatalf("expected scaled variant price=%v, got %v", 66.5*0.8, v.InputPrice)
				}
			}
		}
	})
}

func TestBuildCatalogModel_ModelPriceScaledByGroupRatio(t *testing.T) {
	origGroupRatioJSON := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateGroupRatioByJSONString(origGroupRatioJSON)
	})
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"default": 1.0, "vip": 0.8}`); err != nil {
		t.Fatalf("update group ratio failed: %v", err)
	}

	cm := buildCatalogModel(model.Pricing{
		ModelName:   "minimax-h3-1080p",
		ModelPrice:  0.06,
		EnableGroup: []string{"default", "vip"},
	}, nil)

	if math.Abs(cm.ModelPrice-0.06*0.8) > 1e-9 {
		t.Fatalf("expected scaled ModelPrice=%v, got %v", 0.06*0.8, cm.ModelPrice)
	}
}

func TestIsAutoImageModel(t *testing.T) {
	positive := []string{
		"minimax-h3-image",
		"qwen-image-2.1-turbo",
		"dall-e-3",
		"gpt-image-1",
	}
	for _, m := range positive {
		if !isAutoImageModel(m) {
			t.Fatalf("expected %q to be detected as image model", m)
		}
	}

	negative := []string{
		"minimax-h3-1080p",
		"wan-2.2-1080p",
		"ltx-2.5",
		"gpt-4o",
	}
	for _, m := range negative {
		if isAutoImageModel(m) {
			t.Fatalf("expected %q NOT to be detected as image model", m)
		}
	}
}
