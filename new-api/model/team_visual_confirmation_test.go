package model

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func visualConfirmationModelDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&TeamVisualDecisionScope{}, &TeamVisualDisplayChallenge{}))
	return db
}

func visualConfirmationModelChallenge(id string) TeamVisualDisplayChallenge {
	return TeamVisualDisplayChallenge{
		ID: id, OwnerKey: "owner", UserID: 1, AnswerUserID: "answer-user", TeamID: 10,
		ProjectID: "project", ScopeID: "scope", CandidateID: "candidate", SourceRunID: "historical-run", DisplayRunID: "current-run",
		SessionID: "session", ClientInstanceID: "client", WorkspaceID: "workspace", WorkspaceEpoch: "workspace-epoch",
		ManifestRawSHA256: strings.Repeat("1", 64), ManifestDigest: strings.Repeat("2", 64),
		StateIDsJSON: `["page-default"]`, RequirementIDsJSON: `["requirement"]`, GalleryDigest: strings.Repeat("3", 64),
		SourcesJSON: `{"producer":"historical"}`, DeviceBindingDigest: strings.Repeat("4", 64),
		SurfaceKind: "authenticated_mobile_ui_report", SurfaceBindingRef: "mobile-route", ExpectedDecisionVersion: 2,
		NonceHash: id + "-nonce", ChallengeJSON: "{\n  \"challenge\": \"original\"\n}", ChallengeDigest: strings.Repeat("5", 64),
		IdempotencyKey: id + "-idempotency", RequestJSON: "{\n  \"request\": \"original\"\n}", RequestRawSHA256: strings.Repeat("6", 64),
		SourceJSON: `{"device":"initial-observation"}`, State: "issued", ExpiresAtMs: 1800000300000,
		CreatedAtMs: 1800000000000, UpdatedAtMs: 1800000000000,
	}
}

func TestTeamVisualConfirmationScopeKeepsOneBaselineAuthority(t *testing.T) {
	db := visualConfirmationModelDB(t)
	original := TeamVisualDecisionScope{ID: "scope", OwnerKey: "owner", UserID: 1, AnswerUserID: "answer-user", TeamID: 10, ProjectID: "project", BaselineID: "baseline", Version: 2, CreatedAtMs: 1800000000000, UpdatedAtMs: 1800000000000}
	require.NoError(t, db.Create(&original).Error)

	t.Run("same baseline cannot obtain a second head", func(t *testing.T) {
		duplicate := original
		duplicate.ID = "second-scope"
		duplicate.Version = 0
		require.Error(t, db.Create(&duplicate).Error)
		var count int64
		require.NoError(t, db.Model(&TeamVisualDecisionScope{}).Where("owner_key = ? AND project_id = ? AND baseline_id = ?", original.OwnerKey, original.ProjectID, original.BaselineID).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	})

	t.Run("owner and project partitions remain independent", func(t *testing.T) {
		otherOwner := original
		otherOwner.ID, otherOwner.OwnerKey = "other-owner-scope", "other-owner"
		require.NoError(t, db.Create(&otherOwner).Error)
		otherProject := original
		otherProject.ID, otherProject.ProjectID = "other-project-scope", "other-project"
		require.NoError(t, db.Create(&otherProject).Error)
	})

	t.Run("identity cannot be replaced while version advances", func(t *testing.T) {
		update := db.Model(&original).Where("version = ?", original.Version).Updates(map[string]any{
			"owner_key": "replacement-owner", "project_id": "replacement-project", "baseline_id": "replacement-baseline",
			"user_id": 99, "answer_user_id": "replacement-user", "team_id": 99,
			"created_at_ms": 1, "version": int64(3), "updated_at_ms": int64(1800000001000),
		})
		require.NoError(t, update.Error)
		require.EqualValues(t, 1, update.RowsAffected)
		var stored TeamVisualDecisionScope
		require.NoError(t, db.Where("id = ?", "scope").First(&stored).Error)
		assert.Equal(t, "owner", stored.OwnerKey)
		assert.Equal(t, "project", stored.ProjectID)
		assert.Equal(t, "baseline", stored.BaselineID)
		assert.Equal(t, 1, stored.UserID)
		assert.Equal(t, "answer-user", stored.AnswerUserID)
		assert.EqualValues(t, 10, stored.TeamID)
		assert.EqualValues(t, 1800000000000, stored.CreatedAtMs)
		assert.EqualValues(t, 3, stored.Version)
		assert.EqualValues(t, 1800000001000, stored.UpdatedAtMs)
		require.ErrorIs(t, db.Delete(&stored).Error, ErrTeamVisualAuthorityRetained)
		require.NoError(t, db.Where("id = ?", "scope").First(&stored).Error)
	})
}

func TestTeamVisualConfirmationChallengeUniqueIdentitiesAndNullableReceipt(t *testing.T) {
	db := visualConfirmationModelDB(t)
	original := visualConfirmationModelChallenge("first")
	second := visualConfirmationModelChallenge("second")
	require.NoError(t, db.Create(&original).Error)
	require.NoError(t, db.Create(&second).Error)
	var noReceipt int64
	require.NoError(t, db.Model(&TeamVisualDisplayChallenge{}).Where("display_receipt_id IS NULL").Count(&noReceipt).Error)
	assert.EqualValues(t, 2, noReceipt, "independent issued challenges must not collide on an empty receipt ID")

	t.Run("idempotency survives candidate and run changes", func(t *testing.T) {
		duplicate := visualConfirmationModelChallenge("idempotency-conflict")
		duplicate.IdempotencyKey = original.IdempotencyKey
		duplicate.CandidateID, duplicate.SourceRunID, duplicate.DisplayRunID = "new-candidate", "new-source-run", "new-display-run"
		require.Error(t, db.Create(&duplicate).Error)
	})

	t.Run("idempotency is scoped to owner and project", func(t *testing.T) {
		otherOwner := visualConfirmationModelChallenge("other-owner")
		otherOwner.OwnerKey, otherOwner.IdempotencyKey = "other-owner", original.IdempotencyKey
		require.NoError(t, db.Create(&otherOwner).Error)
		otherProject := visualConfirmationModelChallenge("other-project")
		otherProject.ProjectID, otherProject.IdempotencyKey = "other-project", original.IdempotencyKey
		require.NoError(t, db.Create(&otherProject).Error)
	})

	t.Run("nonce cannot be reused for another owner", func(t *testing.T) {
		duplicate := visualConfirmationModelChallenge("nonce-conflict")
		duplicate.OwnerKey, duplicate.NonceHash = "another-owner", original.NonceHash
		require.Error(t, db.Create(&duplicate).Error)
	})

	t.Run("a nonnull receipt belongs to exactly one challenge", func(t *testing.T) {
		receiptID := "display-receipt"
		update := db.Model(&TeamVisualDisplayChallenge{}).Where("id = ? AND state = ? AND display_receipt_id IS NULL", original.ID, "issued").Updates(map[string]any{"display_receipt_id": receiptID, "state": "displayed"})
		require.NoError(t, update.Error)
		require.EqualValues(t, 1, update.RowsAffected)
		require.Error(t, db.Model(&TeamVisualDisplayChallenge{}).Where("id = ?", second.ID).Update("display_receipt_id", receiptID).Error)
		var stored TeamVisualDisplayChallenge
		require.NoError(t, db.Where("id = ?", second.ID).First(&stored).Error)
		assert.Nil(t, stored.DisplayReceiptID)
		assert.Equal(t, "issued", stored.State)
	})
}

func TestTeamVisualConfirmationChallengeKeepsFrozenInputAndSeparateReceiptAudit(t *testing.T) {
	db := visualConfirmationModelDB(t)
	original := visualConfirmationModelChallenge("challenge")
	require.NoError(t, db.Create(&original).Error)
	receiptBody := "{\n  \"display_payload\": {\"report\": \"displayed\"}\n}"
	receiptPayload := "{\"report\": \"displayed\"}"
	update := db.Model(&TeamVisualDisplayChallenge{}).Where("id = ? AND state = ? AND display_receipt_id IS NULL", original.ID, "issued").Updates(map[string]any{
		"owner_key": "forged-owner", "candidate_id": "forged-candidate", "source_run_id": "forged-source-run", "display_run_id": "forged-display-run",
		"session_id": "forged-session", "workspace_epoch": "forged-epoch", "expected_decision_version": 99,
		"challenge_json": "{}", "challenge_digest": "forged-challenge-digest", "nonce_hash": "forged-nonce", "expires_at_ms": 1,
		"request_json": "{}", "request_raw_sha256": "forged-create-digest", "source_json": "{}", "sources_json": "{}",
		"state": "displayed", "display_receipt_id": "receipt", "display_payload_json": receiptPayload,
		"display_payload_digest": strings.Repeat("7", 64), "display_request_json": receiptBody, "display_request_raw_sha256": strings.Repeat("8", 64),
		"device_public_key": "encoded-public-key", "device_signature": "encoded-signature", "display_source_json": `{"device":"receipt-observation"}`,
		"displayed_at_ms": int64(1800000001000), "received_at_ms": int64(1800000002000), "updated_at_ms": int64(1800000002000),
	})
	require.NoError(t, update.Error)
	require.EqualValues(t, 1, update.RowsAffected)
	var stored TeamVisualDisplayChallenge
	require.NoError(t, db.Where("id = ?", original.ID).First(&stored).Error)
	assert.Equal(t, original.OwnerKey, stored.OwnerKey)
	assert.Equal(t, original.CandidateID, stored.CandidateID)
	assert.Equal(t, original.SourceRunID, stored.SourceRunID)
	assert.Equal(t, original.DisplayRunID, stored.DisplayRunID)
	assert.Equal(t, original.SessionID, stored.SessionID)
	assert.Equal(t, original.WorkspaceEpoch, stored.WorkspaceEpoch)
	assert.Equal(t, original.ExpectedDecisionVersion, stored.ExpectedDecisionVersion)
	assert.Equal(t, original.ChallengeJSON, stored.ChallengeJSON)
	assert.Equal(t, original.ChallengeDigest, stored.ChallengeDigest)
	assert.Equal(t, original.NonceHash, stored.NonceHash)
	assert.Equal(t, original.ExpiresAtMs, stored.ExpiresAtMs)
	assert.Equal(t, original.RequestJSON, stored.RequestJSON)
	assert.Equal(t, original.RequestRawSHA256, stored.RequestRawSHA256)
	assert.Equal(t, original.SourceJSON, stored.SourceJSON)
	assert.Equal(t, original.SourcesJSON, stored.SourcesJSON)
	require.NotNil(t, stored.DisplayReceiptID)
	assert.Equal(t, "receipt", *stored.DisplayReceiptID)
	assert.Equal(t, TeamDocument(receiptPayload), stored.DisplayPayloadJSON)
	assert.Equal(t, TeamDocument(receiptBody), stored.DisplayRequestJSON)
	assert.Equal(t, strings.Repeat("8", 64), stored.DisplayRequestRawSHA256)
	assert.Equal(t, "encoded-public-key", stored.DevicePublicKey)
	assert.Equal(t, "encoded-signature", stored.DeviceSignature)
	assert.Equal(t, TeamDocument(`{"device":"receipt-observation"}`), stored.DisplaySourceJSON)
	assert.EqualValues(t, 1800000001000, stored.DisplayedAtMs)
	assert.EqualValues(t, 1800000002000, stored.ReceivedAtMs)
	require.ErrorIs(t, db.Delete(&stored).Error, ErrTeamVisualAuthorityRetained)
	require.NoError(t, db.Where("id = ?", original.ID).First(&stored).Error)
}
