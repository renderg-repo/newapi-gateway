package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	sidecarModel "github.com/QuantumNous/new-api/sidecar/model"
	"github.com/stretchr/testify/require"
)

func TestCanCatalogViewerSeeModel(t *testing.T) {
	t.Cleanup(func() {
		sidecarModel.SetModelAccessRulesForTest(nil)
	})

	privateSpec := &sidecarModel.ModelSpec{
		ModelName:      "gpt-6.3-astra",
		Visibility:     sidecarModel.VisibilityPrivate,
		AllowedUserIDs: "[41, 42]",
		Status:         1,
	}
	sidecarModel.SetModelAccessRulesForTest([]*sidecarModel.ModelSpec{privateSpec})

	require.False(t, canCatalogViewerSeeModel("gpt-6.3-astra", privateSpec, 0, 0))
	require.False(t, canCatalogViewerSeeModel("gpt-6.3-astra", privateSpec, 99, common.RoleCommonUser))
	require.True(t, canCatalogViewerSeeModel("gpt-6.3-astra", privateSpec, 41, common.RoleCommonUser))
	require.True(t, canCatalogViewerSeeModel("gpt-6.3-astra", privateSpec, 1, common.RoleAdminUser))
	require.True(t, canCatalogViewerSeeModel("deepseek-v4-pro", nil, 0, 0))
}
