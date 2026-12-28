package service

import (
	"context"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectRegistrationOwnedIdempotentAndExecutionOff(t *testing.T) {
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	view, _ := teamDashboardFixture(t)
	db := view.DB
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TeamTemplate{}, &model.TeamTemplateRole{}))
	provider, external := model.AnswerIdentityProvider, "38"
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "registered-owner", AffCode: "owner-one", IdentityProvider: &provider, ExternalUserID: &external}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "other-owner", AffCode: "owner-two"}).Error)
	require.NoError(t, db.Create(&model.TeamTemplate{ID: 2, TemplateKey: "project-team", Name: "Project team", Enabled: true, Revision: 1}).Error)
	registry := teamArchiveRegistry(t)
	s := TeamProjectRepositoryService{DB: db, Registry: registry, Now: view.Now}
	input := TeamProjectRegistrationInput{DisplayName: "项目一", TemplateKey: "project-team", RepositoryID: "repo-registered", ConfirmRepositoryAuthorization: true}
	ctx := context.Background()
	first, err := s.Register(ctx, 1, input)
	require.NoError(t, err)
	require.True(t, first.Created)
	var project model.TeamProject
	require.NoError(t, db.First(&project, "id = ?", first.ProjectID).Error)
	assert.Equal(t, "38", project.AnswerUserID)
	assert.Equal(t, teamScopeKey(1, "38"), project.OwnerKey)
	assert.True(t, project.AIEnabled)
	assert.Empty(t, project.ActiveRunID)
	require.NoError(t, db.Create(&model.TeamRole{TeamID: first.TeamID, RoleKey: "assistant", Name: "Assistant"}).Error)
	progress, err := view.Progress(ctx, 1, project.ID, TeamDashboardQuery{DataVersion: "progress-current"})
	require.NoError(t, err, "an empty project must not depend on a task capture or archive worker")
	require.Len(t, progress.Roles, 1)
	assert.Equal(t, "Assistant", progress.Roles[0].DisplayName)
	assert.Empty(t, progress.Roles[0].Tasks)
	assert.Nil(t, progress.Progress.Percent)
	// Lost response and simultaneous retries preserve one project and binding.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			repeated, err := s.Register(ctx, 1, input)
			if assert.NoError(t, err) {
				assert.Equal(t, first.ProjectID, repeated.ProjectID)
				assert.False(t, repeated.Created)
			}
		}()
	}
	wg.Wait()
	var count int64
	require.NoError(t, db.Model(&model.TeamProject{}).Where("source_key = ?", project.SourceKey).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&model.TeamProjectRepositoryBinding{}).Where("project_id = ?", project.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&model.TeamRun{}).Where("project_id = ?", project.ID).Count(&count).Error)
	assert.Zero(t, count)
	// Selecting this registered project in a client must not break the browser's
	// lost-reply retry identity or produce a second project/repository binding.
	_, err = (TeamContextService{DB: db}).BindWorkspace(ctx, TeamOwner{UserID: 1, AnswerUserID: "38"}, project.ID, TeamProjectWorkspaceInput{ClientInstanceID: "client-one", WorkspaceID: "workspace-one", ProjectKey: "existing-local-key", ConfirmBinding: true})
	require.NoError(t, err)
	again, err := s.Register(ctx, 1, input)
	require.NoError(t, err)
	assert.Equal(t, first.ProjectID, again.ProjectID)
	assert.False(t, again.Created)
	_, err = view.project(ctx, 2, project.ID)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	_, err = s.Register(ctx, 2, input)
	assert.Error(t, err)
	input.ConfirmRepositoryAuthorization = false
	_, err = s.Register(ctx, 1, input)
	assert.Error(t, err)
}

func TestTeamProjectRegistrationRollbackAndConflictingRetry(t *testing.T) {
	view, _ := teamDashboardFixture(t)
	require.NoError(t, view.DB.AutoMigrate(&model.User{}, &model.TeamTemplate{}, &model.TeamTemplateRole{}))
	require.NoError(t, view.DB.Create(&model.User{Id: 1, Username: "owner"}).Error)
	s := TeamProjectRepositoryService{DB: view.DB, Registry: teamArchiveRegistry(t)}
	input := TeamProjectRegistrationInput{DisplayName: "Project", TemplateKey: "missing", RepositoryID: "repo-registered", ConfirmRepositoryAuthorization: true}
	_, err := s.Register(context.Background(), 1, input)
	assert.ErrorIs(t, err, model.ErrTeamTemplateNotFound)
	var count int64
	require.NoError(t, view.DB.Model(&model.TeamProject{}).Where("display_name = ?", input.DisplayName).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, view.DB.Create(&model.TeamTemplate{ID: 2, TemplateKey: "template", Name: "Team", Enabled: true, Revision: 1}).Error)
	input.TemplateKey = "template"
	first, err := s.Register(context.Background(), 1, input)
	require.NoError(t, err)
	input.TemplateKey = "different-template"
	_, err = s.Register(context.Background(), 1, input)
	assert.Error(t, err)
	var project model.TeamProject
	require.NoError(t, view.DB.First(&project, "id = ?", first.ProjectID).Error)
	assert.Equal(t, first.TeamID, project.TeamID)
}
