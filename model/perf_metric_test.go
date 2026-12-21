package model

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type nopConnPool struct{}

func (nopConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) { return nil, nil }
func (nopConnPool) ExecContext(context.Context, string, ...interface{}) (sql.Result, error) {
	return nil, nil
}
func (nopConnPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, nil
}
func (nopConnPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row { return nil }

func TestUpsertPerfMetricQualifiesColumnsForPostgres(t *testing.T) {
	origDB := DB
	t.Cleanup(func() { DB = origDB })

	dryDB, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 nopConnPool{},
		PreferSimpleProtocol: true,
	}), &gorm.Config{
		DryRun: true,
	})
	require.NoError(t, err)

	var capturedSQL string
	require.NoError(t, dryDB.Callback().Create().After("gorm:create").Register("test:capture_sql", func(tx *gorm.DB) {
		capturedSQL = tx.Statement.SQL.String()
	}))
	DB = dryDB

	err = UpsertPerfMetric(&PerfMetric{
		ModelName:      "gpt-6.3-astra",
		Group:          "default",
		BucketTs:       1700000000,
		RequestCount:   1,
		SuccessCount:   1,
		TotalLatencyMs: 500,
		TtftSumMs:      120,
		TtftCount:      1,
		OutputTokens:   80,
		GenerationMs:   380,
	})
	require.NoError(t, err)
	require.Contains(t, capturedSQL, "ON CONFLICT")

	for _, col := range []string{
		"perf_metrics.request_count",
		"perf_metrics.success_count",
		"perf_metrics.total_latency_ms",
		"perf_metrics.ttft_sum_ms",
		"perf_metrics.ttft_count",
		"perf_metrics.output_tokens",
		"perf_metrics.generation_ms",
	} {
		require.Contains(t, capturedSQL, col)
	}
}
