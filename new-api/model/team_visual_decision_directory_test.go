package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualDecisionDirectoryIndexUpgradePreservesRecords(t *testing.T) {
	db := visualConfirmationModelDB(t)
	require.NoError(t, db.AutoMigrate(&TeamVisualDecisionRecord{}))
	require.NoError(t, db.Migrator().DropIndex(&TeamVisualDecisionRecord{}, "idx_visual_decision_directory"))
	row := TeamVisualDecisionRecord{ID: "record", OwnerKey: "owner", ProjectID: "project", ScopeID: "scope", Version: 1, CreatedAtMs: 17, RequestJSON: "original immutable bytes"}
	require.NoError(t, db.Create(&row).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.AutoMigrate(&TeamVisualDecisionRecord{}))
	}
	assert.True(t, db.Migrator().HasIndex(&TeamVisualDecisionRecord{}, "idx_visual_decision_directory"))
	var stored TeamVisualDecisionRecord
	require.NoError(t, db.First(&stored, "id = ?", row.ID).Error)
	assert.Equal(t, row, stored)
	var plan []struct{ Detail string }
	require.NoError(t, db.Raw("EXPLAIN QUERY PLAN SELECT id FROM team_visual_decision_records WHERE owner_key = ? AND project_id = ? AND (created_at_ms < ? OR (created_at_ms = ? AND id < ?)) ORDER BY created_at_ms DESC, id DESC LIMIT 21", "owner", "project", 18, 18, "cursor").Scan(&plan).Error)
	require.NotEmpty(t, plan)
	assert.Contains(t, plan[0].Detail, "idx_visual_decision_directory")
}
