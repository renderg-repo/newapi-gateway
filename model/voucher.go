package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const VoucherUnit = 500000

var campaignZone = time.FixedZone("CST", 8*3600)

type VoucherCampaign struct {
	ID           int    `json:"id"`
	Revision     int    `json:"revision"`
	Enabled      bool   `json:"enabled"`
	StartsAt     int64  `json:"starts_at"`
	EndsAt       int64  `json:"ends_at"`
	NewYuan      int    `json:"new_yuan"`
	InviteYuan   int    `json:"invite_yuan"`
	NewMonths    int    `json:"new_months"`
	InviteMonths int    `json:"invite_months"`
	MonthlyLimit int    `json:"monthly_limit"`
	BudgetYuan   int    `json:"budget_yuan"`
	Models       string `json:"models" gorm:"type:text"`
	Operator     int    `json:"operator"`
}

type Voucher struct {
	ID        int    `json:"id"`
	UserID    int    `json:"user_id" gorm:"index"`
	Kind      string `json:"kind" gorm:"size:20;index"`
	GrantKey  string `json:"-" gorm:"size:128;uniqueIndex"`
	Face      int64  `json:"face"`
	Remaining int64  `json:"remaining"`
	IssuedAt  int64  `json:"issued_at" gorm:"index"`
	ExpiresAt int64  `json:"expires_at" gorm:"index"`
	Models    string `json:"models" gorm:"type:text"`
	Revoked   bool   `json:"revoked"`
	Operator  int    `json:"operator,omitempty"`
}

type VoucherSignup struct {
	ID           int    `json:"id"`
	UserID       int    `json:"user_id" gorm:"uniqueIndex"`
	Phone        string `json:"-" gorm:"size:20;uniqueIndex"`
	InviterID    int    `json:"inviter_id" gorm:"index"`
	RegisteredAt int64  `json:"registered_at" gorm:"index"`
	InviterYuan  int    `json:"inviter_yuan"`
	NewUserYuan  int    `json:"new_user_yuan"`
	Result       string `json:"result" gorm:"size:24"`
}

func (c VoucherCampaign) Active(now int64) bool {
	return c.Enabled && now >= c.StartsAt && (c.EndsAt == 0 || now < c.EndsAt)
}

// Snapshot model scope on each grant. Updating or pausing issuance never changes outstanding credits.
func Campaign(tx *gorm.DB, lock bool) (VoucherCampaign, error) {
	var c VoucherCampaign
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := tx.First(&c, 1).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return VoucherCampaign{ID: 1, NewYuan: 20, InviteYuan: 20, NewMonths: 1, InviteMonths: 3, MonthlyLimit: 10, Models: "deepseek-v4-pro,glm-5.3-flash"}, nil
	}
	return c, err
}

func (c *VoucherCampaign) Validate() error {
	if c.NewYuan < 1 || c.NewYuan > 10000 || c.InviteYuan < 1 || c.InviteYuan > 10000 ||
		c.NewMonths < 1 || c.NewMonths > 36 || c.InviteMonths < 1 || c.InviteMonths > 36 ||
		c.MonthlyLimit < 1 || c.MonthlyLimit > 10000 || c.BudgetYuan < 0 || c.BudgetYuan > 100000000 ||
		c.StartsAt < 0 || c.EndsAt < 0 || (c.EndsAt != 0 && c.EndsAt <= c.StartsAt) {
		return errors.New("请检查金额、月数、邀请上限、预算和活动时间")
	}
	if c.Enabled && c.BudgetYuan < c.NewYuan+2*c.InviteYuan {
		return errors.New("请先配置足以发放一组完整奖励的总预算")
	}
	names := strings.FieldsFunc(c.Models, func(r rune) bool { return r == ',' || r == '，' || r == ' ' || r == '\n' || r == '\t' || r == '\r' })
	if len(names) == 0 || len(names) > 200 {
		return errors.New("请设置 1 至 200 个适用模型")
	}
	for _, n := range names {
		if len(n) > 200 || strings.Contains(n, "*") {
			return errors.New("请填写完整模型 ID")
		}
	}
	c.Models = strings.Join(names, ",")
	return nil
}

// Clamp month-end grants to the last day in the destination month.
func voucherExpiry(now int64, months int) int64 {
	t := time.Unix(now, 0).In(campaignZone)
	last := time.Date(t.Year(), t.Month()+time.Month(months)+1, 0, t.Hour(), t.Minute(), t.Second(), 0, campaignZone)
	return last.AddDate(0, 0, min(0, t.Day()-last.Day())).Unix()
}

func normalizeVoucherModels(raw string, allowWildcard bool) (string, error) {
	items := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' || r == ' ' || r == '\n' || r == '\t' || r == '\r' })
	if len(items) == 0 || len(items) > 200 {
		return "", errors.New("请设置 1 至 200 个适用模型")
	}
	seen := make(map[string]struct{}, len(items))
	result := make([]string, 0, len(items))
	hasAllow := false
	for _, item := range items {
		if len(item) > 200 {
			return "", errors.New("请填写完整模型 ID")
		}
		if item == "*" {
			if !allowWildcard {
				return "", errors.New("请填写完整模型 ID")
			}
			hasAllow = true
		} else if strings.HasPrefix(item, "-") {
			excluded := item[1:]
			if !allowWildcard || excluded == "" || strings.Contains(excluded, "*") || strings.HasPrefix(excluded, "-") {
				return "", errors.New("请填写有效的排除模型 ID")
			}
		} else {
			if strings.Contains(item, "*") {
				return "", errors.New("请填写完整模型 ID")
			}
			hasAllow = true
		}
		if _, exists := seen[item]; !exists {
			seen[item] = struct{}{}
			result = append(result, item)
		}
	}
	if !hasAllow {
		return "", errors.New("请至少指定一个适用模型或通配符 *")
	}
	return strings.Join(result, ","), nil
}

func VoucherIssued(tx *gorm.DB) (int64, error) {
	var issued int64
	err := tx.Model(&Voucher{}).Where("kind <> ?", "employee").Select("COALESCE(SUM(face),0)").Scan(&issued).Error
	return issued, err
}

func grantVoucherWithModels(tx *gorm.DB, models string, uid, amount, months int, kind, key string, now int64, operator int) error {
	quota := int64(amount) * VoucherUnit
	return tx.Create(&Voucher{UserID: uid, Kind: kind, GrantKey: key, Face: quota, Remaining: quota, IssuedAt: now, ExpiresAt: voucherExpiry(now, months), Models: models, Operator: operator}).Error
}

func grantVoucher(tx *gorm.DB, c VoucherCampaign, uid, amount, months int, kind, key string, now int64, operator int) error {
	return grantVoucherWithModels(tx, c.Models, uid, amount, months, kind, key, now, operator)
}

func rewardSignup(tx *gorm.DB, c VoucherCampaign, u *User, now int64) error {
	row := VoucherSignup{UserID: u.Id, Phone: u.Phone, InviterID: u.InviterId, RegisteredAt: now, Result: "new"}
	total := c.NewYuan
	if u.InviterId > 0 {
		t := time.Unix(now, 0).In(campaignZone)
		start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, campaignZone)
		var count int64
		if err := tx.Model(&VoucherSignup{}).Where("inviter_id = ? AND inviter_yuan > 0 AND registered_at >= ? AND registered_at < ?", u.InviterId, start.Unix(), start.AddDate(0, 1, 0).Unix()).Count(&count).Error; err != nil {
			return err
		}
		if count < int64(c.MonthlyLimit) {
			row.InviterYuan = c.InviteYuan
			row.Result = "rewarded"
		} else {
			row.Result = "limit"
		}
		total += c.InviteYuan + row.InviterYuan
	}
	issued, err := VoucherIssued(tx)
	if err != nil {
		return err
	}
	if issued+int64(total)*VoucherUnit > int64(c.BudgetYuan)*VoucherUnit {
		row.Result = "budget"
		row.InviterYuan = 0
		return tx.Create(&row).Error
	}
	row.NewUserYuan = c.NewYuan
	key := fmt.Sprint(u.Id)
	if err := grantVoucher(tx, c, u.Id, c.NewYuan, c.NewMonths, "welcome", "welcome:"+key, now, 0); err != nil {
		return err
	}
	if u.InviterId > 0 {
		if err := grantVoucher(tx, c, u.Id, c.InviteYuan, c.InviteMonths, "invitee", "invitee:"+key, now, 0); err != nil {
			return err
		}
		row.NewUserYuan += c.InviteYuan
		if row.InviterYuan > 0 {
			if err := grantVoucher(tx, c, u.InviterId, c.InviteYuan, c.InviteMonths, "inviter", "inviter:"+key, now, 0); err != nil {
				return err
			}
		}
	}
	return tx.Create(&row).Error
}

// RegisterVerifiedPhone is called only after successful SMS verification.
// Serialize issuance on the campaign row for the shared budget and monthly cap.
func (u *User) RegisterVerifiedPhone() error {
	if u.Phone == "" {
		return errors.New("请验证手机号")
	}
	var promo bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		c, err := Campaign(tx, true)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		promo = c.Active(now)
		if !promo {
			return nil
		}
		if u.InviterId > 0 {
			var inviter User
			err := tx.Select("id", "phone", "status").First(&inviter, u.InviterId).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if inviter.Id == 0 || inviter.Status != common.UserStatusEnabled || inviter.Phone == u.Phone || inviter.Id == u.Id {
				u.InviterId = 0
			}
		}
		var used int64
		if err := tx.Model(&VoucherSignup{}).Where("phone = ?", u.Phone).Count(&used).Error; err != nil {
			return err
		}
		if err := u.InsertWithTx(tx, u.InviterId); err != nil {
			return err
		}
		if err := tx.Model(u).UpdateColumn("quota", 0).Error; err != nil {
			return err
		}
		u.Quota = 0
		if used > 0 {
			return nil
		}
		return rewardSignup(tx, c, u, now)
	})
	if err != nil {
		return err
	}
	if !promo {
		return u.Insert(u.InviterId)
	}
	u.initVoucherSidebar()
	return nil
}

func (u *User) initVoucherSidebar() {
	setting := u.GetSetting()
	setting.SidebarModules = generateDefaultSidebarConfigForRole(u.Role)
	u.SetSetting(setting)
	if err := DB.Model(u).UpdateColumn("setting", u.Setting).Error; err != nil {
		common.SysLog("initialize voucher user sidebar: " + err.Error())
	}
}
