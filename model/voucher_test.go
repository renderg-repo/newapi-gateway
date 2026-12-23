package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func voucherTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous; sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&User{}, &VoucherCampaign{}, &Voucher{}, &VoucherSignup{}))
	return db
}
func TestVoucherSignup(t *testing.T) {
	db := voucherTestDB(t)
	c, err := Campaign(db, false)
	require.NoError(t, err)
	require.False(t, c.Active(time.Now().Unix()))
	c.Enabled = true
	c.MonthlyLimit = 1
	c.BudgetYuan = 100
	require.NoError(t, c.Validate())
	require.NoError(t, db.Create(&c).Error)
	inviter := User{Username: "existing", Phone: "100", AffCode: "aaaa", Status: common.UserStatusEnabled, Quota: 765}
	require.NoError(t, db.Create(&inviter).Error)
	for _, name := range []string{"one", "two", "three"} {
		u := User{Username: name, Phone: name, InviterId: inviter.Id}
		require.NoError(t, u.RegisterVerifiedPhone())
		require.Zero(t, u.Quota)
	}
	var records []VoucherSignup
	require.NoError(t, db.Order("id").Find(&records).Error)
	require.Len(t, records, 3)
	require.Equal(t, 20, records[0].InviterYuan)
	require.Equal(t, 40, records[0].NewUserYuan)
	require.Equal(t, "limit", records[1].Result)
	require.Equal(t, 40, records[1].NewUserYuan)
	require.Equal(t, "budget", records[2].Result)
	require.Zero(t, records[2].NewUserYuan)
	issued, err := VoucherIssued(db)
	require.NoError(t, err)
	require.Equal(t, int64(100*VoucherUnit), issued)
	require.NoError(t, db.First(&inviter, inviter.Id).Error)
	require.Equal(t, 765, inviter.Quota)
	jan := time.Date(2028, 1, 31, 14, 20, 0, 0, campaignZone)
	require.Equal(t, time.Date(2028, 2, 29, 14, 20, 0, 0, campaignZone).Unix(), voucherExpiry(jan.Unix(), 1))
	require.Equal(t, time.Date(2028, 4, 30, 14, 20, 0, 0, campaignZone).Unix(), voucherExpiry(jan.Unix(), 3))
}
