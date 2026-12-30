package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStudioReserveAndRecover(t *testing.T) {
	db := voucherTestDB(t)
	require.NoError(t, db.AutoMigrate(&StudioWork{}))
	w := StudioWork{SubmitterScope: "u:7", UserID: 7, RequestID: "r", RequestHash: "hash"}
	fresh, err := w.Reserve()
	require.NoError(t, err)
	require.True(t, fresh)
	another := StudioWork{SubmitterScope: "u:8", UserID: 8, RequestID: "r"}
	fresh, err = another.Reserve()
	require.NoError(t, err)
	require.True(t, fresh)
	require.NoError(t, w.Finish("accepted", "task_demo"))
	retry := StudioWork{SubmitterScope: "u:7", RequestID: "r"}
	fresh, err = retry.Reserve()
	require.NoError(t, err)
	require.False(t, fresh)
	require.Equal(t, "task_demo", *retry.TaskID)
	require.Equal(t, "hash", retry.RequestHash)
	rows, err := ListStudioWorks(8, "", "r")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Nil(t, rows[0].TaskID)
}

func TestStudioCashLimitRollsBackVoucher(t *testing.T) {
	db := voucherTestDB(t)
	require.NoError(t, db.AutoMigrate(&VoucherCharge{}))
	u := User{Username: "studio", AffCode: "studio", Quota: 100}
	require.NoError(t, db.Create(&u).Error)
	require.NoError(t, db.Create(&Voucher{UserID: u.Id, Models: "video", Remaining: 20, Face: 20, GrantKey: "credit", ExpiresAt: time.Now().Unix() + 3600}).Error)
	_, err := ReserveStudioCharge(u.Id, "video", 30, 0)
	require.ErrorIs(t, err, ErrStudioPriceChanged)
	n, err := VoucherBalanceFor(u.Id, "video")
	require.NoError(t, err)
	require.Equal(t, 20, n)
	_, err = ReserveStudioCharge(u.Id, "video", 30, 10)
	require.NoError(t, err)
	_, err = ReserveStudioCharge(u.Id, "video", 30, 10)
	require.ErrorIs(t, err, ErrStudioPriceChanged)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 90, u.Quota)
}

func TestStudioWorksLegacyNullColumnsCompatible(t *testing.T) {
	db := voucherTestDB(t)
	require.NoError(t, db.AutoMigrate(&StudioWork{}))
	tid := "task_legacy_null"
	w := StudioWork{
		SubmitterScope: "u:9",
		UserID:         9,
		RequestID:      "legacy-req-1",
		SubmitStatus:   "accepted",
		TaskID:         &tid,
		Model:          "minimax-h3-1080p",
		Prompt:         "legacy row",
	}
	require.NoError(t, db.Create(&w).Error)
	// Simulate rows upgraded from pre-P2 schema where newly added columns are NULL
	require.NoError(t, db.Exec("UPDATE studio_works SET archive_state = NULL, hidden_at = NULL, retry_count = NULL, next_retry_at = NULL WHERE id = ?", w.ID).Error)

	rows, err := ListStudioWorks(9, "", "")
	require.NoError(t, err)
	require.Len(t, rows, 1)

	candidates, err := ListStudioWorksNeedingArchive(time.Now().Unix(), time.Now().Unix()-600, 10)
	require.NoError(t, err)
	require.Len(t, candidates, 1)

	won, err := ClaimStudioWorkArchive(w.ID, time.Now().Unix(), time.Now().Unix()-600)
	require.NoError(t, err)
	require.True(t, won)

	hidden, err := SoftHideStudioWork(w.ID, time.Now().Unix())
	require.NoError(t, err)
	require.True(t, hidden)

	rowsAfter, err := ListStudioWorks(9, "", "")
	require.NoError(t, err)
	require.Empty(t, rowsAfter)
}
