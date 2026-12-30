package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"strconv"
	"time"
)

func voucherResponse(c *gin.Context, data any, err error) {
	c.Header("Cache-Control", "no-store")
	if err != nil {
		common.ApiErrorMsg(c, "暂时无法读取代金券数据")
		return
	}
	common.ApiSuccess(c, data)
}
func GetVoucherRules(c *gin.Context) {
	data, err := model.VoucherRules(time.Now().Unix())
	voucherResponse(c, data, err)
}
func GetPersonalVouchers(c *gin.Context) {
	data, err := model.PersonalVouchers(c.GetInt("id"))
	voucherResponse(c, data, err)
}
func GetVoucherOverview(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	uid, _ := strconv.Atoi(c.Query("uid"))
	data, err := model.VoucherOverview(max(1, min(page, 1000000)), uid)
	voucherResponse(c, data, err)
}
func ManageVouchers(c *gin.Context) {
	var req struct {
		Action    string                `json:"action"`
		Config    model.VoucherCampaign `json:"config"`
		UserID    int                   `json:"user_id"`
		ID        int                   `json:"id"`
		Yuan      int                   `json:"yuan"`
		Months    int                   `json:"months"`
		Reference string                `json:"reference"`
		Models    string                `json:"models"`
		Kind      string                `json:"kind"`
	}
	if c.ShouldBindJSON(&req) != nil {
		common.ApiErrorMsg(c, "请检查活动参数")
		return
	}
	var err error
	operator := c.GetInt("id")
	switch req.Action {
	case "save":
		err = model.SaveCampaign(req.Config, operator)
	case "issue":
		err = model.IssueVoucher(req.UserID, req.Yuan, req.Months, operator, req.Reference, req.Kind, req.Models)
	case "revoke":
		err = model.RevokeVoucher(req.ID, operator)
	default:
		common.ApiErrorMsg(c, "未知操作")
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, true)
}
