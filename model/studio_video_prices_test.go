package model

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestStudioVideoPriceMigrationPreservesCustomRates(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.AutoMigrate(&Option{}))
	opt := Option{Key: "ModelPrice", Value: `{"minimax-h3-1080p":0.08,"wan-2.2-1080p":0.06}`}
	require.NoError(t, db.Create(&opt).Error)
	require.NoError(t, migrateStudioVideoPrices(db))
	require.NoError(t, db.First(&opt).Error)
	require.JSONEq(t, `{"minimax-h3-1080p":0.08,"wan-2.2-1080p":0.21}`, opt.Value)
}

func TestStudioVideoPriceMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.AutoMigrate(&Option{}))
	const protected = `"deepseek-v4-pro":0.06,"deepseek-v4.1-flash":0.07,"glm-5.3-flash":0.06,"doubao-seedance-2-5":0.07,"minimax-h3-max":0.1`
	const old = `{"minimax-h3-1080p":0.06,"minimax-h3-ref":0.07,"wan-2.2-1080p":0.06,` + protected + `}`
	const updated = `{"minimax-h3-1080p":0.42,"minimax-h3-ref":0.42,"wan-2.2-1080p":0.21,` + protected + `}`
	opt := Option{Key: "ModelPrice", Value: old}
	require.NoError(t, db.Create(&opt).Error)
	require.NoError(t, migrateStudioVideoPrices(db))
	require.NoError(t, db.First(&opt).Error)
	require.JSONEq(t, updated, opt.Value)
	require.NoError(t, db.Model(&opt).Update("value", old).Error)
	require.NoError(t, migrateStudioVideoPrices(db))
	require.NoError(t, db.First(&opt).Error)
	require.Equal(t, old, opt.Value)
	for model, rate := range map[string]float64{"minimax-h3-1080p": 0.42, "minimax-h3-ref": 0.42, "wan-2.2-1080p": 0.21} {
		require.Equal(t, rate, ratio_setting.GetDefaultModelPriceMap()[model])
	}
}
