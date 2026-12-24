package perfmetrics

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQuerySummaryAllOverallWeightedByRequestCount(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))

	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		hotBuckets.Range(func(key, _ any) bool {
			hotBuckets.Delete(key)
			return true
		})
	})

	bucketTs := time.Now().Unix() - 300
	require.NoError(t, db.Create(&model.PerfMetric{
		ModelName:      "claude-opus-5-5",
		Group:          "default",
		BucketTs:       bucketTs,
		RequestCount:   1000,
		SuccessCount:   990,
		TotalLatencyMs: 1000 * 10000,
		OutputTokens:   1000 * 500,
		GenerationMs:   1000 * 5000,
	}).Error)
	require.NoError(t, db.Create(&model.PerfMetric{
		ModelName:      "rare-rejected-model",
		Group:          "default",
		BucketTs:       bucketTs,
		RequestCount:   1,
		SuccessCount:   0,
		TotalLatencyMs: 100,
		OutputTokens:   0,
		GenerationMs:   0,
	}).Error)

	res, err := QuerySummaryAll(24, nil)
	require.NoError(t, err)
	require.Len(t, res.Models, 2)
	require.NotNil(t, res.Overall)
	// 加权：990 / 1001 ≈ 98.90%（而非等权 (99 + 0) / 2 = 49.5%）
	assert.InDelta(t, 98.90, res.Overall.SuccessRate, 0.01)
	assert.Equal(t, int64(9990), res.Overall.AvgLatencyMs)
	assert.InDelta(t, 100.0, res.Overall.AvgTps, 0.01)
}
