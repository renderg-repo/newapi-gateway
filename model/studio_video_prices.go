package model

import (
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Upgrade only the original self-hosted rates. Never reapply on later restarts.
func migrateStudioVideoPrices(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		marker := Option{Key: "MigrationStudioVideoRatesV1", Value: "done"}
		result := tx.Where(&Option{Key: marker.Key}).FirstOrCreate(&marker)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}

		var opt Option
		result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(&Option{Key: "ModelPrice"}).Limit(1).Find(&opt)
		if result.Error != nil || result.RowsAffected == 0 || opt.Value == "" {
			return result.Error
		}

		var prices map[string]json.RawMessage
		if err := common.UnmarshalJsonStr(opt.Value, &prices); err != nil {
			return err
		}
		changed := false
		for name, rate := range map[string]struct{ old, next float64 }{
			"minimax-h3-1080p": {0.06, 0.42},
			"minimax-h3-ref":   {0.07, 0.42},
			"wan-2.2-1080p":    {0.06, 0.21},
		} {
			var current float64
			raw, ok := prices[name]
			if !ok || common.Unmarshal(raw, &current) != nil || current != rate.old {
				continue
			}
			encoded, err := common.Marshal(rate.next)
			if err != nil {
				return err
			}
			prices[name] = encoded
			changed = true
		}
		if !changed {
			return nil
		}
		data, err := common.Marshal(prices)
		if err != nil {
			return err
		}
		result = tx.Model(&opt).Where("value = ?", opt.Value).Update("value", string(data))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("ModelPrice changed during studio price migration")
		}
		return nil
	})
}
