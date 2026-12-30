package model

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A receipt follows the request into asynchronous tasks. Refunds unwind the
// original cash and voucher portions, never exchanging expired credit for cash.
type VoucherCharge struct {
	ID        int
	UserID    int    `gorm:"index"`
	Model     string `gorm:"size:255"`
	Total     int64
	Cash      int64
	Parts     string `gorm:"type:text"`
	Refunded  bool
	CreatedAt int64
}
type voucherPart struct {
	ID    int
	Units int64
}

var voucherLocks [128]sync.Mutex
var ErrStudioPriceChanged = errors.New("价格或可抵扣金额变化，请重新确认")
var ErrVoucherBalance = errors.New("可用代金券及钱包余额不足")
var ErrVoucherDuplicate = errors.New("代金券账单已处理")

// voucherMatchesModel 判断代金券适用模型规则是否覆盖目标模型。
// 兼容白名单模式（如 "deepseek-v4-pro,glm-5.3-flash"）以及全模型排除模式（如 "*,-doubao-seedance-2-5"）。
func voucherMatchesModel(models, name string) bool {
	if name == "" || strings.Contains(name, ",") {
		return false
	}
	allowAll := false
	included := false
	for _, raw := range strings.Split(models, ",") {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if item == "*" {
			allowAll = true
			continue
		}
		if strings.HasPrefix(item, "-") {
			if item[1:] == name {
				return false
			}
			continue
		}
		if item == name {
			included = true
		}
	}
	return allowAll || included
}

func eligibleVouchers(tx *gorm.DB, uid int, name string) ([]Voucher, error) {
	var list []Voucher
	err := tx.Where("user_id = ? AND revoked = ? AND remaining > 0 AND expires_at > ?", uid, false, time.Now().Unix()).Order("expires_at ASC, id ASC").Find(&list).Error
	if err != nil {
		return nil, err
	}
	available := list[:0]
	for _, v := range list {
		if voucherMatchesModel(v.Models, name) {
			available = append(available, v)
		}
	}
	return available, nil
}

func VoucherBalanceFor(uid int, name string) (int, error) {
	if DB == nil || name == "" || strings.Contains(name, ",") {
		return 0, nil
	}
	list, err := eligibleVouchers(DB, uid, name)
	var sum int64
	for _, v := range list {
		sum += v.Remaining
	}
	return int(sum), err
}

// expected and target are absolute amounts, so a retried adjustment cannot charge twice.
func AdjustVoucherCharge(uid int, receipt int, name string, expected, target int, strict, refund bool) (int, error) {
	return adjustVoucherCharge(uid, receipt, name, expected, target, strict, refund, nil)
}

// ReserveStudioCharge checks the cash ceiling in the same transaction as voucher consumption.
func ReserveStudioCharge(uid int, name string, amount, maxCash int) (int, error) {
	return adjustVoucherCharge(uid, 0, name, 0, amount, true, false, &maxCash)
}

func adjustVoucherCharge(uid int, receipt int, name string, expected, target int, strict, refund bool, maxCash *int) (int, error) {
	if uid <= 0 || expected < 0 || target < 0 || (refund && target != 0) {
		return 0, errors.New("无效的结算金额")
	}
	lock := &voucherLocks[uid%len(voucherLocks)]
	lock.Lock()
	defer lock.Unlock()
	var cashDelta int64
	row := VoucherCharge{UserID: uid, Model: name}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "quota").First(&user, uid).Error; err != nil {
			return err
		}
		var parts []voucherPart
		if receipt > 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", uid).First(&row, receipt).Error; err != nil {
				return err
			}
			if row.Refunded || row.Total != int64(expected) {
				return ErrVoucherDuplicate
			}
			if err := common.UnmarshalJsonStr(row.Parts, &parts); err != nil {
				return err
			}
		} else if expected != 0 || refund || name == "" || strings.Contains(name, ",") {
			return errors.New("无效的代金券结算记录")
		}
		diff := int64(target) - row.Total
		if diff > 0 {
			if strict && user.Quota < 0 {
				return ErrVoucherBalance
			}
			vouchers, err := eligibleVouchers(tx.Clauses(clause.Locking{Strength: "UPDATE"}), uid, row.Model)
			if err != nil {
				return err
			}
			for _, v := range vouchers {
				units := min(diff, v.Remaining)
				r := tx.Model(&Voucher{}).Where("id = ? AND remaining >= ? AND revoked = ? AND expires_at > ?", v.ID, units, false, time.Now().Unix()).UpdateColumn("remaining", gorm.Expr("remaining - ?", units))
				if r.Error != nil {
					return r.Error
				}
				if r.RowsAffected != 1 {
					return ErrVoucherBalance
				}
				parts = append(parts, voucherPart{v.ID, units})
				diff -= units
				if diff == 0 {
					break
				}
			}
			if maxCash != nil && diff > int64(*maxCash) {
				return ErrStudioPriceChanged
			}
			if strict && diff > 0 && diff > int64(user.Quota) {
				return ErrVoucherBalance
			}
			cashDelta = diff
		} else if diff < 0 {
			restore := -diff
			cashDelta = -min(restore, row.Cash)
			restore += cashDelta
			for restore > 0 && len(parts) > 0 {
				i := len(parts) - 1
				units := min(restore, parts[i].Units)
				r := tx.Model(&Voucher{}).Where("id = ? AND user_id = ? AND remaining + ? <= face", parts[i].ID, uid, units).UpdateColumn("remaining", gorm.Expr("remaining + ?", units))
				if r.Error != nil {
					return r.Error
				}
				if r.RowsAffected != 1 {
					return errors.New("代金券退款记录不匹配")
				}
				restore -= units
				parts[i].Units -= units
				if parts[i].Units == 0 {
					parts = parts[:i]
				}
			}
			if restore != 0 {
				return errors.New("代金券退款金额不匹配")
			}
		}
		if cashDelta != 0 {
			if err := tx.Model(&User{}).Where("id = ?", uid).UpdateColumn("quota", gorm.Expr("quota - ?", cashDelta)).Error; err != nil {
				return err
			}
		}
		raw, err := common.Marshal(parts)
		if err != nil {
			return err
		}
		row.Total = int64(target)
		row.Cash += cashDelta
		row.Parts = string(raw)
		row.Refunded = refund
		return tx.Save(&row).Error
	})
	if err != nil {
		return receipt, err
	}
	if cashDelta != 0 {
		if err := invalidateUserCache(uid); err != nil {
			common.SysLog("refresh voucher wallet cache: " + err.Error())
		}
	}
	return row.ID, nil
}
