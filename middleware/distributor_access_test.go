package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	sidecarModel "github.com/QuantumNous/new-api/sidecar/model"
	"github.com/gin-gonic/gin"
)

func TestCheckPrivateModelAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		sidecarModel.SetModelAccessRulesForTest(nil)
	})

	sidecarModel.SetModelAccessRulesForTest([]*sidecarModel.ModelSpec{
		{
			ModelName:      "gpt-6.3-astra",
			Visibility:     sidecarModel.VisibilityPrivate,
			AllowedUserIDs: "[18, 42]",
			Status:         1,
		},
	})

	makeCtx := func(uid int, role int) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set("id", uid)
		c.Set("role", role)
		return c
	}

	if !checkPrivateModelAccess(makeCtx(99, common.RoleCommonUser), "deepseek-v4-pro") {
		t.Fatalf("public model should be allowed for common user")
	}
	if checkPrivateModelAccess(makeCtx(99, common.RoleCommonUser), "gpt-6.3-astra") {
		t.Fatalf("non-whitelisted common user should be denied for private model")
	}
	if checkPrivateModelAccess(makeCtx(99, common.RoleCommonUser), "GPT-6.3-ASTRA") {
		t.Fatalf("case-variant private model should also be denied for non-whitelisted user")
	}
	if !checkPrivateModelAccess(makeCtx(18, common.RoleCommonUser), "gpt-6.3-astra") {
		t.Fatalf("whitelisted common user should be allowed for private model")
	}
	if !checkPrivateModelAccess(makeCtx(1, common.RoleAdminUser), "gpt-6.3-astra") {
		t.Fatalf("admin user should be allowed for private model by default")
	}
	if checkPrivateModelAccess(makeCtx(99, common.RoleCommonUser), "gpt-6.3-astra-openai-compact") {
		t.Fatalf("non-whitelisted user must not bypass private model via compact suffix")
	}
	if checkPrivateModelAccess(makeCtx(99, common.RoleCommonUser), "GPT-6.3-ASTRA-OPENAI-COMPACT") {
		t.Fatalf("case-variant compact suffix must also be denied for non-whitelisted user")
	}
	if !checkPrivateModelAccess(makeCtx(18, common.RoleCommonUser), "gpt-6.3-astra-openai-compact") {
		t.Fatalf("whitelisted user should be allowed for compact suffix of private model")
	}
}
