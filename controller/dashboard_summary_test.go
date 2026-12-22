package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"testing"
)

func dashboardDB(t *testing.T, table any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	oldDB, oldLog := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLog; sqlDB, _ := db.DB(); sqlDB.Close() })
	if err = db.AutoMigrate(table); err != nil {
		t.Fatal(err)
	}
	return db
}
func TestDashboardConsumption(t *testing.T) {
	db := dashboardDB(t, &model.Log{})
	rows := make([]model.Log, 137)
	for i := range rows {
		rows[i] = model.Log{UserId: 7, Type: model.LogTypeConsume, CreatedAt: 100, TokenName: "a", ModelName: "chat", Quota: 5000, PromptTokens: 1000, CompletionTokens: 300, UseTime: 2}
	}
	rows[0].PromptTokens = 1001
	rows[0].Quota++
	rows = append(rows, model.Log{UserId: 7, Type: model.LogTypeTopup, CreatedAt: 100}, model.Log{UserId: 8, Type: model.LogTypeConsume, CreatedAt: 100}, model.Log{UserId: 7, Type: model.LogTypeConsume, CreatedAt: 50})
	if err := db.CreateInBatches(rows, 20).Error; err != nil {
		t.Fatal(err)
	}
	f := model.UserLogFilter{UserID: 7, Start: 100, End: 100}
	got, err := f.Consumption()
	if err != nil || len(got) != 1 || got[0].Requests != 137 || got[0].Quota != 685001 || got[0].Tokens != 178101 || got[0].Seconds != 274 || got[0].Timed != 137 {
		t.Fatalf("unexpected groups %v %v", got, err)
	}
	if _, err := common.Marshal(got); err != nil {
		t.Fatal(err)
	}
	f.Type = model.LogTypeConsume
	for _, by := range []string{"tokens", "cost"} {
		page, n, err := f.Page(0, 10, by, "desc")
		if err != nil || n != 137 || len(page) != 10 || page[0].Quota != 5001 {
			t.Fatalf("unexpected page %v %v", page, err)
		}
	}
	f.Token = "missing"
	if g, e := f.Consumption(); e != nil || len(g) != 0 {
		t.Fatalf("unexpected empty result %v %v", g, e)
	}
}

func TestDashboardTopUps(t *testing.T) {
	db := dashboardDB(t, &model.TopUp{})
	for i := 0; i < 23; i++ {
		row := model.TopUp{UserId: 7, Status: common.TopUpStatusSuccess, Money: 50, CreateTime: 1, TradeNo: string(rune('A' + i))}
		if i == 21 {
			row.UserId = 8
		}
		if i == 22 {
			row.Status = "failed"
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if got, e := model.PaidTopUpTotal(7); e != nil || got != 1050 {
		t.Fatalf("total %v %v", got, e)
	}
	for _, tc := range []struct {
		id    int
		order string
		want  bool
	}{{7, "A", true}, {8, "A", false}, {7, "W", false}} {
		if ok, e := model.UserTopUpPaid(tc.id, tc.order); e != nil || ok != tc.want {
			t.Fatalf("order %v %v", ok, e)
		}
	}
}

func TestDashboardTokenCounts(t *testing.T) {
	db := dashboardDB(t, &model.Token{})
	for i := 0; i < 14; i++ {
		row := model.Token{UserId: 7, Status: common.TokenStatusEnabled, Key: string(rune('A' + i))}
		if i >= 10 {
			row.Status = common.TokenStatusDisabled
		}
		if i == 12 {
			row.UserId = 8
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if i == 13 {
			if err := db.Delete(&row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, e := model.CountUserTokenStatuses(7); e != nil || got.Total != 12 || got.Enabled != 10 {
		t.Fatalf("counts %v %v", got, e)
	}
}
