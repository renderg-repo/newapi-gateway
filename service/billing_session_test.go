package service

import (
	"github.com/QuantumNous/new-api/model"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubFundingSource struct {
	source        string
	preConsumed   int
	settledDeltas []int
	refundCalls   int
}

func (f *stubFundingSource) Source() string { return f.source }

func (f *stubFundingSource) PreConsume(amount int) error {
	f.preConsumed += amount
	return nil
}

func (f *stubFundingSource) Settle(delta int) error {
	f.settledDeltas = append(f.settledDeltas, delta)
	return nil
}

func (f *stubFundingSource) Refund() error {
	f.refundCalls++
	return nil
}

func TestNewBillingSessionWalletSkipsPreConsume(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := getUserQuotaForBilling
	t.Cleanup(func() { getUserQuotaForBilling = orig })

	// 模拟用户余额 ¥26.3263，但估算预扣高达 ¥37.5239
	getUserQuotaForBilling = func(userId int, fromDB bool) (int, error) {
		return 13163167, nil
	}

	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	info := &relaycommon.RelayInfo{
		UserId:          41,
		OriginModelName: "gpt-6.3-astra",
		TokenUnlimited:  true,
		ForcePreConsume: true,
		UserSetting: dto.UserSetting{
			BillingPreference: "wallet_only",
		},
	}

	session, apiErr := NewBillingSession(ctx, info, 18761962)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.Equal(t, 0, session.GetPreConsumedQuota())
	require.Equal(t, 0, info.FinalPreConsumedQuota)
	require.Equal(t, 13163167, info.UserQuota)
	require.Equal(t, BillingSourceWallet, info.BillingSource)
	require.False(t, session.NeedsRefund())
}

func TestNewBillingSessionWalletInsufficientReturns402(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := getUserQuotaForBilling
	t.Cleanup(func() { getUserQuotaForBilling = orig })

	for _, remaining := range []int{0, -100} {
		getUserQuotaForBilling = func(userId int, fromDB bool) (int, error) {
			return remaining, nil
		}

		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		info := &relaycommon.RelayInfo{
			UserId:          41,
			OriginModelName: "gpt-6.3-astra",
			UserSetting: dto.UserSetting{
				BillingPreference: "wallet_only",
			},
		}

		session, apiErr := NewBillingSession(ctx, info, 1000)
		require.Nil(t, session)
		require.NotNil(t, apiErr)
		require.Equal(t, http.StatusPaymentRequired, apiErr.StatusCode)
		require.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
	}
}

func TestPreConsumeQuotaSkipsPreConsumeAndReturns402WhenDepleted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := getUserQuotaForBilling
	t.Cleanup(func() { getUserQuotaForBilling = orig })

	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	getUserQuotaForBilling = func(userId int, fromDB bool) (int, error) {
		return 100, nil
	}
	info := &relaycommon.RelayInfo{UserId: 41}
	apiErr := PreConsumeQuota(ctx, 18761962, info)
	require.Nil(t, apiErr)
	require.Equal(t, 100, info.UserQuota)
	require.Equal(t, 0, info.FinalPreConsumedQuota)

	getUserQuotaForBilling = func(userId int, fromDB bool) (int, error) {
		return 0, nil
	}
	apiErr = PreConsumeQuota(ctx, 1000, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusPaymentRequired, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
}

func TestBillingSessionZeroPreConsumeSettlesActualQuotaOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	funding := &stubFundingSource{source: BillingSourceWallet}
	info := &relaycommon.RelayInfo{
		UserId:       41,
		IsPlayground: true,
	}
	session := &BillingSession{
		relayInfo: info,
		funding:   funding,
	}

	apiErr := session.preConsume(ctx, 0)
	require.Nil(t, apiErr)
	require.Equal(t, 0, funding.preConsumed)
	require.Equal(t, 0, session.GetPreConsumedQuota())
	require.False(t, session.NeedsRefund())

	require.NoError(t, session.Settle(75000))
	require.Equal(t, []int{75000}, funding.settledDeltas)

	// 幂等保护：重复结算不再重复扣费
	require.NoError(t, session.Settle(75000))
	require.Equal(t, []int{75000}, funding.settledDeltas)

	// 结算后 Refund 不应触发退款
	session.Refund(ctx)
	require.Equal(t, 0, funding.refundCalls)
}

func TestVoucherSessionWithZeroCash(t *testing.T) {
	truncate(t)
	seedUser(t, 91, 0)
	require.NoError(t, model.DB.Create(&model.Voucher{UserID: 91, GrantKey: "task", Face: 500, Remaining: 500, Models: "demo", ExpiresAt: time.Now().Unix() + 1000}).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{UserId: 91, OriginModelName: "demo", IsPlayground: true, ForcePreConsume: true, UserSetting: dto.UserSetting{BillingPreference: "wallet_only"}}
	session, apiErr := NewBillingSession(ctx, info, 200)
	require.Nil(t, apiErr)
	require.Positive(t, info.VoucherReceipt)
	require.NoError(t, session.Reserve(300))
	require.NoError(t, session.Settle(250))
	require.NoError(t, session.Settle(250))
	n, err := model.VoucherBalanceFor(91, "demo")
	require.NoError(t, err)
	require.Equal(t, 250, n)
	task := &model.Task{UserId: 91, Quota: 250, PrivateData: model.TaskPrivateData{VoucherReceipt: info.VoucherReceipt}}
	require.NoError(t, taskAdjustFunding(task, -250))
	require.ErrorIs(t, taskAdjustFunding(task, -250), model.ErrVoucherDuplicate)
	n, err = model.VoucherBalanceFor(91, "demo")
	require.NoError(t, err)
	require.Equal(t, 500, n)
	cash, err := model.GetUserQuota(91, true)
	require.NoError(t, err)
	require.Zero(t, cash)
}

func TestNewBillingSessionRejectsOverdrawnUserEvenWithVoucher(t *testing.T) {
	truncate(t)
	seedUser(t, 92, -100)
	require.NoError(t, model.DB.Create(&model.Voucher{UserID: 92, GrantKey: "promo", Face: 500, Remaining: 500, Models: "qwen-image-2.1-turbo", ExpiresAt: time.Now().Unix() + 1000}).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		UserId:          92,
		OriginModelName: "qwen-image-2.1-turbo",
		RelayFormat:     types.RelayFormatOpenAIImage,
		UserSetting:     dto.UserSetting{BillingPreference: "wallet_only"},
	}
	session, apiErr := NewBillingSession(ctx, info, 200)
	require.Nil(t, session)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusPaymentRequired, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
}

func TestNewBillingSessionFixedPriceImagePreventsOverdraft(t *testing.T) {
	truncate(t)
	seedUser(t, 93, 50)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		UserId:          93,
		OriginModelName: "qwen-image-2.1-turbo",
		RelayFormat:     types.RelayFormatOpenAIImage,
		IsPlayground:    true,
		UserSetting:     dto.UserSetting{BillingPreference: "wallet_only"},
	}
	// 50 cash < 200 needed -> must reject 402 and keep cash untouched at 50
	session, apiErr := NewBillingSession(ctx, info, 200)
	require.Nil(t, session)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusPaymentRequired, apiErr.StatusCode)
	cash, err := model.GetUserQuota(93, true)
	require.NoError(t, err)
	require.Equal(t, 50, cash)

	// Add 150 voucher -> 50 cash + 150 voucher == 200 needed -> succeeds atomically without overdraft
	require.NoError(t, model.DB.Create(&model.Voucher{UserID: 93, GrantKey: "img", Face: 150, Remaining: 150, Models: "qwen-image-2.1-turbo", ExpiresAt: time.Now().Unix() + 1000}).Error)
	session, apiErr = NewBillingSession(ctx, info, 200)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.Equal(t, 200, session.GetPreConsumedQuota())
	cash, err = model.GetUserQuota(93, true)
	require.NoError(t, err)
	require.Equal(t, 0, cash)
	vbal, err := model.VoucherBalanceFor(93, "qwen-image-2.1-turbo")
	require.NoError(t, err)
	require.Equal(t, 0, vbal)
}
