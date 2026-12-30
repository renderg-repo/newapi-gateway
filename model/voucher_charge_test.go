package model

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestVoucherCharge(t *testing.T) {
	db := voucherTestDB(t)
	require.NoError(t, db.AutoMigrate(&VoucherCharge{}))
	u := User{Username: "buyer", AffCode: "buyer", Quota: 100}
	require.NoError(t, db.Create(&u).Error)
	now := time.Now().Unix()
	for i, k := range []string{"long", "short"} {
		require.NoError(t, db.Create(&Voucher{UserID: u.Id, GrantKey: k, Face: 50, Remaining: 50, Models: "demo,other", ExpiresAt: now + 100 - int64(i)*50}).Error)
	}
	n, e := VoucherBalanceFor(u.Id, "dem")
	require.NoError(t, e)
	require.Zero(t, n)
	_, err := AdjustVoucherCharge(u.Id, 0, "demo", 0, 201, true, false)
	require.Error(t, err)
	id, err := AdjustVoucherCharge(u.Id, 0, "demo", 0, 60, true, false)
	require.NoError(t, err)
	var short Voucher
	require.NoError(t, db.Where("grant_key = ?", "short").First(&short).Error)
	require.Zero(t, short.Remaining)
	_, err = AdjustVoucherCharge(u.Id, id, "", 60, 140, false, false)
	require.NoError(t, err)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 60, u.Quota)
	_, err = AdjustVoucherCharge(u.Id, id, "", 140, 80, false, false)
	require.NoError(t, err)
	require.NoError(t, db.Model(&short).Update("expires_at", now-1).Error)
	_, err = AdjustVoucherCharge(u.Id, id, "", 80, 0, false, true)
	require.NoError(t, err)
	_, err = AdjustVoucherCharge(u.Id, id, "", 80, 0, false, true)
	require.ErrorIs(t, err, ErrVoucherDuplicate)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 100, u.Quota)
	n, e = VoucherBalanceFor(u.Id, "demo")
	require.NoError(t, e)
	require.Equal(t, 50, n)
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, e := AdjustVoucherCharge(u.Id, 0, "demo", 0, 120, true, false); results <- e }()
	}
	a, b := <-results, <-results
	require.NotEqual(t, a == nil, b == nil)
}

func TestVoucherWildcardExcludeModel(t *testing.T) {
	db := voucherTestDB(t)
	require.NoError(t, db.AutoMigrate(&VoucherCharge{}))
	u := User{Username: "emp", AffCode: "emp1", Quota: 0}
	require.NoError(t, db.Create(&u).Error)

	// 发放一张除 doubao-seedance-2-5 外全模型可用的员工券
	require.NoError(t, IssueVoucher(u.Id, 100, 12, 1, "emp-15083390363", "employee", "*,-doubao-seedance-2-5"))

	// 被排除模型不可抵扣
	excludedBal, err := VoucherBalanceFor(u.Id, "doubao-seedance-2-5")
	require.NoError(t, err)
	require.Zero(t, excludedBal)

	_, err = AdjustVoucherCharge(u.Id, 0, "doubao-seedance-2-5", 0, 1000, true, false)
	require.ErrorIs(t, err, ErrVoucherBalance)

	// 其他任意模型（含同系列不同 ID 模型）正常可用并扣券
	otherBal, err := VoucherBalanceFor(u.Id, "doubao-seedance-2-0-260128")
	require.NoError(t, err)
	require.Equal(t, 100*VoucherUnit, otherBal)

	anyBal, err := VoucherBalanceFor(u.Id, "deepseek-v4-pro")
	require.NoError(t, err)
	require.Equal(t, 100*VoucherUnit, anyBal)

	_, err = AdjustVoucherCharge(u.Id, 0, "deepseek-v4-pro", 0, 500000, true, false)
	require.NoError(t, err)

	remainBal, err := VoucherBalanceFor(u.Id, "deepseek-v4-pro")
	require.NoError(t, err)
	require.Equal(t, 99*VoucherUnit, remainBal)
}
