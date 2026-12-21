package model

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func TestModelAccessWhitelistCache(t *testing.T) {
	t.Cleanup(func() {
		loadModelAccessCacheFromSpecs(nil)
	})

	loadModelAccessCacheFromSpecs([]*ModelSpec{
		{
			ModelName:      "gpt-6.3-astra",
			Visibility:     VisibilityPrivate,
			AllowedUserIDs: "[12, 5, 12, -1]",
			Status:         1,
		},
		{
			ModelName:      "deepseek-v4-pro",
			Visibility:     VisibilityPublic,
			AllowedUserIDs: "[]",
			Status:         1,
		},
		{
			ModelName:      "disabled-private-model",
			Visibility:     VisibilityPrivate,
			AllowedUserIDs: "[5]",
			Status:         0,
		},
	})

	if !IsModelPrivate("gpt-6.3-astra") {
		t.Fatalf("expected gpt-6.3-astra to be private")
	}
	if !IsModelPrivate("GPT-6.3-ASTRA") {
		t.Fatalf("expected case-insensitive private match")
	}
	if IsModelPrivate("deepseek-v4-pro") {
		t.Fatalf("expected deepseek-v4-pro to be public")
	}
	if IsModelPrivate("disabled-private-model") {
		t.Fatalf("expected disabled model spec not to mark model as private")
	}

	// 普通未授权用户被拦截
	if CanUserAccessModel("gpt-6.3-astra", 99, common.RoleCommonUser) {
		t.Fatalf("expected non-whitelisted common user to be denied")
	}
	if CanUserAccessModel("gpt-6.3-astra", 0, common.RoleCommonUser) {
		t.Fatalf("expected anonymous user to be denied")
	}
	// 白名单用户放行
	if !CanUserAccessModel("gpt-6.3-astra", 5, common.RoleCommonUser) {
		t.Fatalf("expected whitelisted user 5 to be allowed")
	}
	if !CanUserAccessModel("GPT-6.3-ASTRA", 12, common.RoleCommonUser) {
		t.Fatalf("expected whitelisted user 12 to be allowed")
	}
	// 管理员和超级管理员默认放行
	if !CanUserAccessModel("gpt-6.3-astra", 999, common.RoleAdminUser) {
		t.Fatalf("expected admin user to be allowed by default")
	}
	if !CanUserAccessModel("gpt-6.3-astra", 1, common.RoleRootUser) {
		t.Fatalf("expected root user to be allowed by default")
	}
	// 公开模型对所有人放行
	if !CanUserAccessModel("deepseek-v4-pro", 99, common.RoleCommonUser) {
		t.Fatalf("expected public model to be allowed for common user")
	}
}

func TestModelAccessCacheConcurrentSafety(t *testing.T) {
	t.Cleanup(func() {
		loadModelAccessCacheFromSpecs(nil)
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				loadModelAccessCacheFromSpecs([]*ModelSpec{
					{
						ModelName:      "gpt-6.3-astra",
						Visibility:     VisibilityPrivate,
						AllowedUserIDs: SerializeAllowedUserIDs([]int{id, id + 1}),
						Status:         1,
					},
				})
			}
		}(i + 1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = IsModelPrivate("gpt-6.3-astra")
				_ = CanUserAccessModel("gpt-6.3-astra", id, common.RoleCommonUser)
			}
		}(i + 1)
	}
	wg.Wait()
}
