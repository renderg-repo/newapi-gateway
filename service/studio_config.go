package service

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	OptionKeyStudioSpotlight        = "StudioSpotlightConfig"
	OptionKeyStudioCommercialModels = "StudioCommercialModels"

	StudioPricingFixedPerSecond = "fixed_per_second"
	StudioPricingFixedPerCall   = "fixed_per_call"
	StudioPricingPostUsage      = "post_usage"
)

type StudioHighlightItem struct {
	TemplateKey string `json:"template_key"`
	Tag         string `json:"tag"`
	Title       string `json:"title"`
	Caption     string `json:"caption"`
}

type StudioShortcutItem struct {
	TemplateKey string `json:"template_key"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	Badge       string `json:"badge"`
}

type StudioSpotlightConfig struct {
	Highlights []StudioHighlightItem `json:"highlights"`
	Shortcuts  []StudioShortcutItem  `json:"shortcuts"`
}

type StudioCommercialModel struct {
	Model       string   `json:"model"`
	Label       string   `json:"label"`
	Provider    string   `json:"provider"`
	Badge       string   `json:"badge"`
	Desc        string   `json:"desc"`
	Specs       []string `json:"specs"`
	PricingMode string   `json:"pricing_mode"` // fixed_per_second | fixed_per_call | post_usage
	Durations   []int    `json:"durations"`
	Modes       []string `json:"modes"`
	Enabled     bool     `json:"enabled"`
	SortOrder   int      `json:"sort_order"`
}

var (
	studioCfgMu sync.RWMutex
)

func DefaultStudioSpotlightConfig() StudioSpotlightConfig {
	return StudioSpotlightConfig{
		Highlights: []StudioHighlightItem{
			{
				TemplateKey: "wuxia-snow",
				Tag:         "MiniMax H3 实拍样片",
				Title:       "一镜入戏，雪夜回眸",
				Caption:     "古风短剧 · 暗调慢推特写镜头",
			},
			{
				TemplateKey: "dy-cyber-taoist",
				Tag:         "抖音热门漫剧",
				Title:       "霓虹符阵，中式赛博",
				Caption:     "国风漫剧 · 全息符箓与雨夜古观",
			},
			{
				TemplateKey: "dy-ancient-cavalry",
				Tag:         "AI 短剧大片",
				Title:       "烽火城楼，铁骑出征",
				Caption:     "历史权谋 · 千军万马史诗航拍",
			},
		},
		Shortcuts: []StudioShortcutItem{
			{TemplateKey: "dy-hk-neon-rain", Title: "美女人像", Subtitle: "雨夜港风胶片氛围", Badge: "9:16 竖屏"},
			{TemplateKey: "dy-ceo-window", Title: "AI 短剧", Subtitle: "豪门落地窗大女主", Badge: "热门短剧"},
			{TemplateKey: "dy-hanfu-sakura", Title: "国风变装", Subtitle: "樱雪古廊汉服回眸", Badge: "9:16 竖屏"},
			{TemplateKey: "dy-xianxia-sword", Title: "仙侠漫剧", Subtitle: "云海御剑青光破阵", Badge: "9:16 竖屏"},
			{TemplateKey: "h3-mecha-orbit", Title: "环绕运镜", Subtitle: "360° 环拍工业细节", Badge: "实拍样片"},
			{TemplateKey: "crystal-tvc", Title: "产品广告", Subtitle: "商品图变展示短片", Badge: "商拍样片"},
		},
	}
}

func DefaultCommercialModels() []StudioCommercialModel {
	return []StudioCommercialModel{
		{
			Model:       "kling-v2-master",
			Label:       "可灵 Kling 2.0 Master",
			Provider:    "kling",
			Badge:       "商业旗舰",
			Desc:        "快手可灵旗舰视频模型，复杂物理运动与人物表演表现出色",
			Specs:       []string{"1080P", "物理真实", "首尾帧"},
			PricingMode: StudioPricingFixedPerCall,
			Durations:   []int{5, 10},
			Modes:       []string{"t2v", "i2v", "first_last"},
			Enabled:     false,
			SortOrder:   30,
		},
		{
			Model:       "kling-v1-6",
			Label:       "可灵 Kling 1.6",
			Provider:    "kling",
			Badge:       "商业模型",
			Desc:        "稳定均衡的可灵商业视频版本，适合广告与人物运动镜头",
			Specs:       []string{"1080P", "文生 / 图生", "稳定出片"},
			PricingMode: StudioPricingFixedPerCall,
			Durations:   []int{5, 10},
			Modes:       []string{"t2v", "i2v", "first_last"},
			Enabled:     false,
			SortOrder:   25,
		},
		{
			Model:       "viduq2",
			Label:       "Vidu Q2",
			Provider:    "vidu",
			Badge:       "商业旗舰",
			Desc:        "生数科技新一代模型，支持多主体参考与首尾帧流畅衔接",
			Specs:       []string{"1080P", "动漫 / 写实", "首尾帧"},
			PricingMode: StudioPricingFixedPerCall,
			Durations:   []int{5, 8},
			Modes:       []string{"t2v", "i2v", "first_last"},
			Enabled:     false,
			SortOrder:   20,
		},
		{
			Model:       "viduq1",
			Label:       "Vidu Q1",
			Provider:    "vidu",
			Badge:       "商业模型",
			Desc:        "高质感二次元与影视镜头，运镜与主体一致性优秀",
			Specs:       []string{"1080P", "影视质感", "首尾帧"},
			PricingMode: StudioPricingFixedPerCall,
			Durations:   []int{5},
			Modes:       []string{"t2v", "i2v", "first_last"},
			Enabled:     false,
			SortOrder:   15,
		},
		{
			Model:       "doubao-seedance-2-0-260128",
			Label:       "豆包 Seedance 2.0",
			Provider:    "doubao",
			Badge:       "高阶商业",
			Desc:        "火山引擎旗舰视频模型，多镜头叙事与细腻光影表现优异（按实际用量结算）",
			Specs:       []string{"1080P", "多镜头叙事", "按量结算"},
			PricingMode: StudioPricingPostUsage,
			Durations:   []int{5, 10},
			Modes:       []string{"t2v", "i2v", "first_last"},
			Enabled:     false,
			SortOrder:   10,
		},
		{
			Model:       "doubao-seedance-1-5-pro-251215",
			Label:       "豆包 Seedance 1.5 Pro",
			Provider:    "doubao",
			Badge:       "高阶商业",
			Desc:        "影视级画质与稳定构图，适合高预算商拍与镜头精修（按实际用量结算）",
			Specs:       []string{"1080P", "影视光影", "按量结算"},
			PricingMode: StudioPricingPostUsage,
			Durations:   []int{5, 10},
			Modes:       []string{"t2v", "i2v", "first_last"},
			Enabled:     false,
			SortOrder:   5,
		},
	}
}

// IsCommercialVideoChannelType reports whether a channel type is safe for commercial studio video routing.
func IsCommercialVideoChannelType(channelType int) bool {
	switch channelType {
	case constant.ChannelTypeKling,
		constant.ChannelTypeVidu,
		constant.ChannelTypeDoubaoVideo,
		constant.ChannelTypeVolcEngine,
		constant.ChannelTypeJimeng,
		constant.ChannelTypeSora,
		constant.ChannelTypeOpenAI:
		return true
	default:
		return false
	}
}

func readOptionValue(key string) (string, bool, error) {
	if model.DB == nil {
		return "", false, nil
	}
	var opt model.Option
	err := model.DB.Where(&model.Option{Key: key}).First(&opt).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		// Fallback for PostgreSQL reserved-column quoting differences if needed
		return "", false, err
	}
	return opt.Value, true, nil
}

func writeOptionValue(key, value string) error {
	if model.DB == nil {
		return errors.New("database not initialized")
	}
	opt := model.Option{Key: key, Value: value}
	return model.DB.Save(&opt).Error
}

func GetStudioSpotlightConfig() (StudioSpotlightConfig, bool, error) {
	studioCfgMu.RLock()
	defer studioCfgMu.RUnlock()
	raw, exists, err := readOptionValue(OptionKeyStudioSpotlight)
	if err != nil {
		return DefaultStudioSpotlightConfig(), false, err
	}
	if !exists || strings.TrimSpace(raw) == "" {
		return DefaultStudioSpotlightConfig(), false, nil
	}
	var cfg StudioSpotlightConfig
	if err := common.UnmarshalJsonStr(raw, &cfg); err != nil {
		return DefaultStudioSpotlightConfig(), false, err
	}
	if cfg.Highlights == nil {
		cfg.Highlights = []StudioHighlightItem{}
	}
	if cfg.Shortcuts == nil {
		cfg.Shortcuts = []StudioShortcutItem{}
	}
	return cfg, true, nil
}

func SaveStudioSpotlightConfig(cfg StudioSpotlightConfig) error {
	clean := StudioSpotlightConfig{
		Highlights: make([]StudioHighlightItem, 0, len(cfg.Highlights)),
		Shortcuts:  make([]StudioShortcutItem, 0, len(cfg.Shortcuts)),
	}
	for _, h := range cfg.Highlights {
		h.TemplateKey = strings.TrimSpace(h.TemplateKey)
		h.Tag = strings.TrimSpace(h.Tag)
		h.Title = strings.TrimSpace(h.Title)
		h.Caption = strings.TrimSpace(h.Caption)
		if h.TemplateKey == "" || h.Title == "" {
			continue
		}
		clean.Highlights = append(clean.Highlights, h)
	}
	for _, sc := range cfg.Shortcuts {
		sc.TemplateKey = strings.TrimSpace(sc.TemplateKey)
		sc.Title = strings.TrimSpace(sc.Title)
		sc.Subtitle = strings.TrimSpace(sc.Subtitle)
		sc.Badge = strings.TrimSpace(sc.Badge)
		if sc.TemplateKey == "" || sc.Title == "" {
			continue
		}
		clean.Shortcuts = append(clean.Shortcuts, sc)
	}
	if len(clean.Highlights) > 8 {
		clean.Highlights = clean.Highlights[:8]
	}
	if len(clean.Shortcuts) > 12 {
		clean.Shortcuts = clean.Shortcuts[:12]
	}
	encoded, err := common.Marshal(clean)
	if err != nil {
		return err
	}
	studioCfgMu.Lock()
	defer studioCfgMu.Unlock()
	return writeOptionValue(OptionKeyStudioSpotlight, string(encoded))
}

func normalizeCommercialModel(m StudioCommercialModel) (StudioCommercialModel, bool) {
	m.Model = strings.TrimSpace(m.Model)
	if m.Model == "" {
		return m, false
	}
	m.Label = strings.TrimSpace(m.Label)
	if m.Label == "" {
		m.Label = m.Model
	}
	m.Provider = strings.ToLower(strings.TrimSpace(m.Provider))
	if m.Provider == "" {
		switch {
		case strings.HasPrefix(m.Model, "kling"):
			m.Provider = "kling"
		case strings.HasPrefix(m.Model, "vidu"):
			m.Provider = "vidu"
		case strings.Contains(m.Model, "seedance") || strings.HasPrefix(m.Model, "doubao"):
			m.Provider = "doubao"
		default:
			m.Provider = "commercial"
		}
	}
	m.Badge = strings.TrimSpace(m.Badge)
	if m.Badge == "" {
		m.Badge = "商业模型"
	}
	m.Desc = strings.TrimSpace(m.Desc)
	switch strings.TrimSpace(m.PricingMode) {
	case StudioPricingFixedPerSecond, StudioPricingFixedPerCall, StudioPricingPostUsage:
		m.PricingMode = strings.TrimSpace(m.PricingMode)
	default:
		if m.Provider == "doubao" {
			m.PricingMode = StudioPricingPostUsage
		} else {
			m.PricingMode = StudioPricingFixedPerCall
		}
	}
	cleanDurations := make([]int, 0, len(m.Durations))
	for _, d := range m.Durations {
		if d >= 4 && d <= 15 && !slices.Contains(cleanDurations, d) {
			cleanDurations = append(cleanDurations, d)
		}
	}
	if len(cleanDurations) == 0 {
		cleanDurations = []int{5}
	}
	sort.Ints(cleanDurations)
	m.Durations = cleanDurations

	cleanModes := make([]string, 0, len(m.Modes))
	for _, mode := range m.Modes {
		mode = strings.TrimSpace(mode)
		if (mode == "t2v" || mode == "i2v" || mode == "first_last" || mode == "multi_ref") && !slices.Contains(cleanModes, mode) {
			cleanModes = append(cleanModes, mode)
		}
	}
	if len(cleanModes) == 0 {
		cleanModes = []string{"t2v", "i2v"}
	}
	m.Modes = cleanModes

	if m.Specs == nil {
		m.Specs = []string{}
	}
	return m, true
}

func GetCommercialModelsConfig() ([]StudioCommercialModel, error) {
	studioCfgMu.RLock()
	defer studioCfgMu.RUnlock()
	raw, exists, err := readOptionValue(OptionKeyStudioCommercialModels)
	if err != nil {
		return DefaultCommercialModels(), err
	}
	if !exists || strings.TrimSpace(raw) == "" {
		return DefaultCommercialModels(), nil
	}
	var list []StudioCommercialModel
	if err := common.UnmarshalJsonStr(raw, &list); err != nil {
		return DefaultCommercialModels(), err
	}
	out := make([]StudioCommercialModel, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		norm, ok := normalizeCommercialModel(item)
		if !ok || seen[norm.Model] {
			continue
		}
		seen[norm.Model] = true
		out = append(out, norm)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder > out[j].SortOrder
		}
		return out[i].Model < out[j].Model
	})
	return out, nil
}

func SaveCommercialModelsConfig(list []StudioCommercialModel, selfHostedBlacklist map[string]bool) error {
	clean := make([]StudioCommercialModel, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		norm, ok := normalizeCommercialModel(item)
		if !ok || seen[norm.Model] || selfHostedBlacklist[norm.Model] {
			continue
		}
		seen[norm.Model] = true
		clean = append(clean, norm)
	}
	encoded, err := common.Marshal(clean)
	if err != nil {
		return err
	}
	studioCfgMu.Lock()
	defer studioCfgMu.Unlock()
	return writeOptionValue(OptionKeyStudioCommercialModels, string(encoded))
}

func GetEnabledCommercialModels() []StudioCommercialModel {
	list, err := GetCommercialModelsConfig()
	if err != nil {
		return nil
	}
	enabled := make([]StudioCommercialModel, 0, len(list))
	for _, item := range list {
		if item.Enabled {
			enabled = append(enabled, item)
		}
	}
	return enabled
}

func FindEnabledCommercialModel(modelName string) (StudioCommercialModel, bool) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return StudioCommercialModel{}, false
	}
	for _, item := range GetEnabledCommercialModels() {
		if item.Model == modelName {
			return item, true
		}
	}
	return StudioCommercialModel{}, false
}
