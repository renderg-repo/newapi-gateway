package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"time"
)

func SaveCampaign(c VoucherCampaign, operator int) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		before, err := Campaign(tx, true)
		if err != nil {
			return err
		}
		if before.Revision != c.Revision {
			return errors.New("活动配置已更新，请刷新后重试")
		}
		c.ID = 1
		c.Revision++
		c.Operator = operator
		if before.Revision == 0 {
			return tx.Create(&c).Error
		}
		return tx.Save(&c).Error
	})
}

func ManualVoucher(uid, yuan, months, operator int, reference string) error {
	return IssueVoucher(uid, yuan, months, operator, reference, "manual", "")
}

// IssueVoucher 支持管理员发放手动券（kind=manual，遵循全局活动开关与预算）
// 或员工专属券（kind=employee，独立于活动开关与公共预算，支持 "*,-<model_id>" 排除写法）。
func IssueVoucher(uid, yuan, months, operator int, reference, kind, models string) error {
	if uid <= 0 || yuan < 1 || yuan > 10000 || months < 1 || months > 36 || len(reference) < 10 || len(reference) > 64 {
		return errors.New("请检查账号、面额、月数和发放编号")
	}
	if kind == "" {
		kind = "manual"
	}
	if kind != "manual" && kind != "employee" {
		return errors.New("不支持的代金券类型")
	}
	var normalizedModels string
	if models != "" {
		var err error
		normalizedModels, err = normalizeVoucherModels(models, true)
		if err != nil {
			return err
		}
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		now := time.Now().Unix()
		c, err := Campaign(tx, kind != "employee")
		if err != nil {
			return err
		}
		if kind != "employee" && !c.Active(now) {
			return errors.New("活动未开启，无法发券")
		}
		targetModels := normalizedModels
		if targetModels == "" {
			targetModels = c.Models
		}
		if targetModels == "" {
			return errors.New("请设置适用模型")
		}
		var user User
		if err := tx.Select("id", "status").First(&user, uid).Error; err != nil || user.Status != common.UserStatusEnabled {
			return errors.New("账号不存在或已停用")
		}
		key := fmt.Sprintf("manual:%d:%s", operator, reference)
		if kind == "employee" {
			key = fmt.Sprintf("employee:%s", reference)
		}
		var prior Voucher
		if err := tx.Where("grant_key = ?", key).First(&prior).Error; err == nil {
			if prior.UserID != uid || prior.Face != int64(yuan)*VoucherUnit || prior.ExpiresAt != voucherExpiry(prior.IssuedAt, months) || prior.Models != targetModels {
				return errors.New("发放编号已使用")
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if kind != "employee" {
			issued, err := VoucherIssued(tx)
			if err != nil {
				return err
			}
			if issued+int64(yuan)*VoucherUnit > int64(c.BudgetYuan)*VoucherUnit {
				return errors.New("剩余预算不足")
			}
		}
		return grantVoucherWithModels(tx, targetModels, uid, yuan, months, kind, key, now, operator)
	})
}

func RevokeVoucher(id, operator int) error {
	r := DB.Model(&Voucher{}).Where("id = ? AND revoked = ? AND remaining > 0 AND expires_at > ?", id, false, time.Now().Unix()).Updates(map[string]any{"revoked": true, "operator": operator})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errors.New("没有可以撤销的余券")
	}
	return nil
}

func VoucherRules(now int64) (map[string]any, error) {
	c, err := Campaign(DB, false)
	if err != nil {
		return nil, err
	}
	off := map[string]any{"active": false}
	if !c.Active(now) {
		return off, nil
	}
	issued, err := VoucherIssued(DB)
	if err != nil {
		return nil, err
	}
	if issued+int64(c.NewYuan+2*c.InviteYuan)*VoucherUnit > int64(c.BudgetYuan)*VoucherUnit {
		return off, nil
	}
	return map[string]any{"active": true, "new_yuan": c.NewYuan, "invite_yuan": c.InviteYuan, "new_months": c.NewMonths, "invite_months": c.InviteMonths, "monthly_limit": c.MonthlyLimit, "ends_at": c.EndsAt, "models": c.Models}, nil
}

func PersonalVouchers(uid int) (map[string]any, error) {
	now := time.Now().Unix()
	var user User
	if err := DB.Select("id", "aff_code").First(&user, uid).Error; err != nil {
		return nil, err
	}
	var list []Voucher
	if err := DB.Where("user_id = ?", uid).Order("expires_at ASC,id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	var balance, expiring int64
	for i, v := range list {
		list[i].Operator = 0
		if v.Revoked || now >= v.ExpiresAt {
			continue
		}
		balance += v.Remaining
		if v.ExpiresAt <= now+7*86400 {
			expiring += v.Remaining
		}
	}
	var invited []VoucherSignup
	if err := DB.Select("id", "registered_at", "inviter_yuan", "result").Where("inviter_id = ?", uid).Order("id DESC").Find(&invited).Error; err != nil {
		return nil, err
	}
	var earned, monthCount int
	current := time.Unix(now, 0).In(campaignZone)
	for _, record := range invited {
		earned += record.InviterYuan
		t := time.Unix(record.RegisteredAt, 0).In(campaignZone)
		if t.Year() == current.Year() && t.Month() == current.Month() && record.InviterYuan > 0 {
			monthCount++
		}
	}
	return map[string]any{"vouchers": list, "balance": balance, "expiring": expiring, "now": now, "aff_code": user.AffCode, "invitations": invited, "reward_yuan": earned, "month_count": monthCount}, nil
}

func VoucherOverview(page, uid int) (map[string]any, error) {
	c, err := Campaign(DB, false)
	if err != nil {
		return nil, err
	}
	var vouchers []Voucher
	var signups []VoucherSignup
	var count, registered, paid, invited int64
	q := DB.Model(&Voucher{})
	if uid > 0 {
		q = q.Where("user_id = ?", uid)
	}
	if err := q.Count(&count).Error; err != nil {
		return nil, err
	}
	if err := q.Order("id DESC").Offset((page - 1) * 20).Limit(20).Find(&vouchers).Error; err != nil {
		return nil, err
	}
	sq := DB.Model(&VoucherSignup{})
	if uid > 0 {
		sq = sq.Where("user_id = ? OR inviter_id = ?", uid, uid)
	}
	var signupCount int64
	if err := sq.Count(&signupCount).Error; err != nil {
		return nil, err
	}
	if err := sq.Order("id DESC").Offset((page - 1) * 20).Limit(20).Find(&signups).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&VoucherSignup{}).Count(&registered).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&VoucherSignup{}).Where("inviter_id > 0").Count(&invited).Error; err != nil {
		return nil, err
	}
	payers := DB.Model(&TopUp{}).Select("user_id").Where("status = ? AND money > 0", common.TopUpStatusSuccess)
	if err := DB.Model(&VoucherSignup{}).Where("user_id IN (?)", payers).Count(&paid).Error; err != nil {
		return nil, err
	}
	var totals struct {
		Issued int64
		Spent  int64
	}
	if err := DB.Model(&Voucher{}).Select("COALESCE(SUM(face),0) AS issued, COALESCE(SUM(face - remaining),0) AS spent").Scan(&totals).Error; err != nil {
		return nil, err
	}
	return map[string]any{"config": c, "vouchers": vouchers, "signups": signups, "total": count, "signup_total": signupCount, "issued": totals.Issued, "spent": totals.Spent, "registered": registered, "invited": invited, "converted": paid, "now": time.Now().Unix()}, nil
}
