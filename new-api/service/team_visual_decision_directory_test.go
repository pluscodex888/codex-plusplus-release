package service

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func visualDecisionDirectoryFixture(t *testing.T) (TeamVisualConfirmationService, TeamOwner, model.TeamProject) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "directory.sqlite")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.TeamProject{}, &model.TeamVisualDecisionRecord{}))
	owner := TeamOwner{UserID: 37, AnswerUserID: "decision-directory-owner"}
	project := model.TeamProject{ID: strings.Repeat("a", 32), OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, SourceKey: "directory-project"}
	require.NoError(t, db.Create(&project).Error)
	return TeamVisualConfirmationService{DB: db}, owner, project
}

func visualDirectoryRecord(project model.TeamProject, n int, at int64) model.TeamVisualDecisionRecord {
	id := fmt.Sprintf("%032x", n)
	return model.TeamVisualDecisionRecord{ID: id, OwnerKey: project.OwnerKey, UserID: project.UserID, AnswerUserID: project.AnswerUserID, ProjectID: project.ID,
		ScopeID: fmt.Sprintf("%032x", 1000+n), CandidateID: strings.Repeat("c", 32), Version: 1, Decision: []string{"approve", "reject", "revoke"}[n%3], CreatedAtMs: at,
		IdempotencyKey: "key_" + id, EventID: "event_" + id, RequestJSON: "PRIVATE-request", InputText: "PRIVATE-user-text", DeviceSignature: "PRIVATE-signature", SourceJSON: "PRIVATE-source"}
}

func TestTeamVisualDecisionDirectoryPaginationAndImmutableSummaries(t *testing.T) {
	s, owner, project := visualDecisionDirectoryFixture(t)
	for n := 1; n <= 47; n++ {
		row := visualDirectoryRecord(project, n, int64(1700000000000+n/3))
		require.NoError(t, s.DB.Create(&row).Error)
	}
	first, err := s.ListDecisions(t.Context(), owner, project.ID, "")
	require.NoError(t, err)
	require.Len(t, first.Decisions, 20)
	assert.Equal(t, fmt.Sprintf("%032x", 28), first.NextDecisionID)
	assert.Equal(t, dto.TeamVisualDecisionDirectorySchema, first.Schema)
	assert.Equal(t, project.ID, first.ProjectID)
	// A later insertion ahead of the current keyset must not shift or repeat
	// the next page; same-millisecond ordering is determined by canonical ID.
	newer := visualDirectoryRecord(project, 100, 1800000000000)
	require.NoError(t, s.DB.Create(&newer).Error)
	all := append([]dto.TeamVisualDecisionDirectoryEntry(nil), first.Decisions...)
	next := first.NextDecisionID
	for page := 0; next != "" && page < 3; page++ {
		got, e := s.ListDecisions(t.Context(), owner, project.ID, next)
		require.NoError(t, e)
		assert.LessOrEqual(t, len(got.Decisions), 20)
		all = append(all, got.Decisions...)
		next = got.NextDecisionID
	}
	require.Empty(t, next)
	require.Len(t, all, 47)
	for i, entry := range all {
		assert.Equal(t, fmt.Sprintf("%032x", 47-i), entry.DecisionID)
		assert.EqualValues(t, 1, entry.RecordedVersion)
	}
	latest, err := s.ListDecisions(t.Context(), owner, project.ID, "")
	require.NoError(t, err)
	assert.Equal(t, newer.ID, latest.Decisions[0].DecisionID)
	raw, err := common.Marshal(latest)
	require.NoError(t, err)
	for _, forbidden := range []string{"PRIVATE", "request_raw", "idempotency", "effective_states", "current_scope_version", "device", "event", "permission", "grant"} {
		assert.NotContains(t, string(raw), forbidden)
	}
	// Existing immutable-record guards survive the additive index migration.
	require.NoError(t, s.DB.AutoMigrate(&model.TeamVisualDecisionRecord{}))
	assert.ErrorIs(t, s.DB.Model(&newer).Update("decision", "reject").Error, model.ErrTeamVisualAuthorityRetained)
	assert.ErrorIs(t, s.DB.Delete(&newer).Error, model.ErrTeamVisualAuthorityRetained)
}

func TestTeamVisualDecisionDirectoryOwnerProjectCursorAndFailures(t *testing.T) {
	s, owner, project := visualDecisionDirectoryFixture(t)
	other := project
	other.ID, other.SourceKey = strings.Repeat("b", 32), "other-project"
	require.NoError(t, s.DB.Create(&other).Error)
	foreign := project
	foreign.ID, foreign.SourceKey, foreign.UserID, foreign.AnswerUserID = strings.Repeat("d", 32), "foreign-project", 38, "foreign"
	foreign.OwnerKey = teamScopeKey(foreign.UserID, foreign.AnswerUserID)
	require.NoError(t, s.DB.Create(&foreign).Error)
	for n, p := range []model.TeamProject{project, other, foreign} {
		row := visualDirectoryRecord(p, n+1, 1700000000000)
		require.NoError(t, s.DB.Create(&row).Error)
	}
	for _, tc := range []struct {
		name, project, cursor string
		owner                 TeamOwner
		status                int
	}{
		{"other user", project.ID, "", TeamOwner{UserID: 38, AnswerUserID: owner.AnswerUserID}, 404},
		{"other Answer user", project.ID, "", TeamOwner{UserID: owner.UserID, AnswerUserID: "foreign"}, 404},
		{"foreign empty project", foreign.ID, "", owner, 404},
		{"missing project", strings.Repeat("e", 32), "", owner, 404},
		{"other project cursor", project.ID, fmt.Sprintf("%032x", 2), owner, 404},
		{"other owner cursor", project.ID, fmt.Sprintf("%032x", 3), owner, 404},
		{"missing cursor", project.ID, strings.Repeat("f", 32), owner, 404},
		{"uppercase cursor", project.ID, strings.Repeat("A", 32), owner, 400},
		{"invalid cursor", project.ID, "../directory", owner, 400},
		{"no owner", project.ID, "", TeamOwner{}, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.ListDecisions(t.Context(), tc.owner, tc.project, tc.cursor)
			require.Nil(t, got)
			var pe *dto.TeamProtocolError
			require.ErrorAs(t, err, &pe)
			assert.Equal(t, tc.status, pe.HTTPStatus)
		})
	}
	// SQL filters retain both clear owner IDs even if a damaged row reuses
	// the caller's OwnerKey; it cannot become a catalog entry or a cursor.
	badOwner := visualDirectoryRecord(project, 4, 1800000000000)
	badOwner.UserID++
	require.NoError(t, s.DB.Create(&badOwner).Error)
	page, err := s.ListDecisions(t.Context(), owner, project.ID, "")
	require.NoError(t, err)
	require.Len(t, page.Decisions, 1)
	_, err = s.ListDecisions(t.Context(), owner, project.ID, badOwner.ID)
	require.Error(t, err)
	empty := project
	empty.ID, empty.SourceKey = strings.Repeat("9", 32), "empty-owned"
	require.NoError(t, s.DB.Create(&empty).Error)
	page, err = s.ListDecisions(t.Context(), owner, empty.ID, "")
	require.NoError(t, err)
	require.NotNil(t, page.Decisions)
	assert.Empty(t, page.Decisions)
	assert.Empty(t, page.NextDecisionID)
	bad := visualDirectoryRecord(project, 5, 1800000000000)
	bad.Decision = "grant"
	require.NoError(t, s.DB.Create(&bad).Error)
	page, err = s.ListDecisions(t.Context(), owner, project.ID, "")
	require.Nil(t, page)
	var pe *dto.TeamProtocolError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, 503, pe.HTTPStatus)
	require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("directory-failure", func(tx *gorm.DB) { tx.AddError(errors.New("PRIVATE-database-failure")) }))
	t.Cleanup(func() { require.NoError(t, s.DB.Callback().Query().Remove("directory-failure")) })
	page, err = s.ListDecisions(t.Context(), owner, project.ID, "")
	require.Nil(t, page)
	require.ErrorContains(t, err, "PRIVATE-database-failure")
}

func TestTeamVisualDecisionDirectoryHistoricalApprovalStillReadsCurrentRevocation(t *testing.T) {
	f := visualDecisionFixture(t)
	r, _ := visualDecisionRequest(t, f, "approve", "directory_approve", true)
	approved, err := visualDecide(t, f, r)
	require.NoError(t, err)
	revoked, err := visualRevoke(t, f, visualRevokeRequest(t, f, approved, approved.StateIDs, "directory_revoke", approved.RecordedVersion))
	require.NoError(t, err)
	require.NoError(t, f.service.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("state", "canceled").Error)
	page, err := f.service.ListDecisions(t.Context(), f.f.owner, f.run.ProjectID, "")
	require.NoError(t, err)
	require.Len(t, page.Decisions, 2)
	byID := map[string]dto.TeamVisualDecisionDirectoryEntry{}
	for _, row := range page.Decisions {
		byID[row.DecisionID] = row
	}
	assert.Equal(t, "approve", byID[approved.DecisionID].Decision)
	assert.Equal(t, "revoke", byID[revoked.DecisionID].Decision)
	read, err := f.service.ReadDecision(t.Context(), f.f.owner, f.run.ProjectID, approved.DecisionID)
	require.NoError(t, err)
	assert.EqualValues(t, 2, read.CurrentScopeVersion)
	for _, state := range read.EffectiveStates {
		assert.Equal(t, "revoked", state.State)
	}
	lookup, err := f.service.ReadDecisionByIdempotency(t.Context(), f.f.owner, f.run.ProjectID, "directory_approve")
	require.NoError(t, err)
	assert.Equal(t, read, lookup)
}
