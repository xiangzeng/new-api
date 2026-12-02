package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUsageAnomalyControllerDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType, previousLogDatabaseType := common.MainDatabaseType(), common.LogDatabaseType()
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(&model.UsageAnomalyEvent{}, &model.Log{}, &model.User{}))
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func performHandleUsageAnomaly(t *testing.T, id int, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/usage_anomaly/events/%d", id), strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(id)}}
	c.Set("id", 31)
	c.Set("role", common.RoleAdminUser)
	c.Set("username", "ops")
	HandleUsageAnomalyEvent(c)
	return recorder
}

func TestHandleUsageAnomalyEventRecordsOperatorAndAudit(t *testing.T) {
	db := setupUsageAnomalyControllerDB(t)
	ev := model.UsageAnomalyEvent{DedupeKey: "model_shift:29:20261202:critical", UserId: 29, Username: "victim", Rule: "model_shift", Severity: "critical"}
	require.NoError(t, db.Create(&ev).Error)

	recorder := performHandleUsageAnomaly(t, ev.Id, `{"status":2,"note":"  客户本人在换模型  "}`)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)

	var stored model.UsageAnomalyEvent
	require.NoError(t, db.First(&stored, ev.Id).Error)
	assert.Equal(t, model.UsageAnomalyStatusFalsePositive, stored.Status)
	assert.Equal(t, "ops", stored.HandledBy)
	assert.Equal(t, "客户本人在换模型", stored.Note)
	assert.NotZero(t, stored.HandledAt)

	var audit model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeManage).First(&audit).Error)
	assert.Equal(t, 31, audit.UserId)
	assert.Contains(t, audit.Other, `"action":"usage_anomaly.false_positive"`)
	assert.Contains(t, audit.Content, "as a false positive")
	assert.Contains(t, audit.Other, `"target_user_id":29`)
}

func TestHandleUsageAnomalyEventRejectsUnknownStatus(t *testing.T) {
	db := setupUsageAnomalyControllerDB(t)
	ev := model.UsageAnomalyEvent{DedupeKey: "k", UserId: 29, Rule: "daily_spike", Severity: "warn"}
	require.NoError(t, db.Create(&ev).Error)

	recorder := performHandleUsageAnomaly(t, ev.Id, `{"status":9}`)
	assert.Contains(t, recorder.Body.String(), `"success":false`)

	var stored model.UsageAnomalyEvent
	require.NoError(t, db.First(&stored, ev.Id).Error)
	assert.Equal(t, model.UsageAnomalyStatusOpen, stored.Status)
	var auditCount int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeManage).Count(&auditCount).Error)
	assert.Zero(t, auditCount)
}
