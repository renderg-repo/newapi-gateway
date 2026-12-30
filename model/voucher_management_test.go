package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestVoucherManagement(t *testing.T) {
	db := voucherTestDB(t)
	require.NoError(t, db.AutoMigrate(&TopUp{}))
	u := User{Username: "existing", AffCode: "old"}
	require.NoError(t, db.Create(&u).Error)
	c, err := Campaign(db, false)
	require.NoError(t, err)
	c.Enabled = true
	require.Error(t, SaveCampaign(c, 1))
	c.BudgetYuan = 100
	require.NoError(t, SaveCampaign(c, 1))
	require.Error(t, SaveCampaign(c, 1))
	rules, err := VoucherRules(time.Now().Unix())
	require.NoError(t, err)
	require.Equal(t, true, rules["active"])
	for i := 0; i < 2; i++ {
		require.NoError(t, ManualVoucher(u.Id, 15, 1, 1, "manual-reference"))
	}
	mine, err := PersonalVouchers(u.Id)
	require.NoError(t, err)
	require.Equal(t, int64(15*VoucherUnit), mine["balance"])
	overview, err := VoucherOverview(1, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), overview["total"])
	c, err = Campaign(db, false)
	require.NoError(t, err)
	c.Enabled = false
	require.NoError(t, SaveCampaign(c, 1))
	require.Error(t, ManualVoucher(u.Id, 15, 1, 1, "another-grant"))
	n, err := VoucherBalanceFor(u.Id, "deepseek-v4-pro")
	require.NoError(t, err)
	require.Equal(t, 15*VoucherUnit, n)
	require.NoError(t, RevokeVoucher(mine["vouchers"].([]Voucher)[0].ID, 1))
	n, err = VoucherBalanceFor(u.Id, "deepseek-v4-pro")
	require.NoError(t, err)
	require.Zero(t, n)

	// 活动关闭状态下，仍可独立发放员工专属券，且不计入公共活动预算
	require.NoError(t, IssueVoucher(u.Id, 100, 12, 1, "emp-19059672525", "employee", "*,-doubao-seedance-2-5"))
	// 相同 reference 跨管理员重放保持幂等
	require.NoError(t, IssueVoucher(u.Id, 100, 12, 2, "emp-19059672525", "employee", "*,-doubao-seedance-2-5"))
	// 相同 reference 更改参数拒绝
	require.Error(t, IssueVoucher(u.Id, 50, 12, 1, "emp-19059672525", "employee", "*,-doubao-seedance-2-5"))
	// 非法模型规则拒绝（仅有排除项无允许项）
	require.Error(t, IssueVoucher(u.Id, 100, 12, 1, "emp-18238797279", "employee", "-doubao-seedance-2-5"))
	// 公共活动已发额度只包含非 employee 券（前面那张 15 元手动券）
	issued, err := VoucherIssued(db)
	require.NoError(t, err)
	require.Equal(t, int64(15*VoucherUnit), issued)
}
