package service

import (
	"context"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectWorkspaceBindingPreservesProjectAndSubmitsContext(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	ctx := context.Background()
	registration := teamScopeKey("dashboard-registration/v1", teamScopeKey(owner.UserID, owner.AnswerUserID), "Owned project")
	project := model.TeamProject{ID: "dashboard-project", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, SourceKey: registration, ProjectKey: "dashboard-original", DisplayName: "Owned project", RepositoryBindingID: "original-repository", AIEnabled: true, Version: 2}
	require.NoError(t, s.DB.Create(&project).Error) // Legacy registration has no RegistrationKey.
	input := TeamProjectWorkspaceInput{ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, ProjectKey: envelope.ProjectKey, ConfirmBinding: true}
	first, err := s.BindWorkspace(ctx, owner, project.ID, input)
	require.NoError(t, err)
	assert.Equal(t, project.ID, first.ProjectID)
	assert.Equal(t, "11", first.TeamID)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			repeated, err := s.BindWorkspace(ctx, owner, project.ID, input)
			if assert.NoError(t, err) {
				assert.Equal(t, first, repeated)
			}
		}()
	}
	wg.Wait()
	envelope.ProjectID = first.ProjectID
	receipt, err := s.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err, "original context validator accepts the explicitly bound physical workspace")
	assert.Equal(t, project.ID, receipt.ProjectID)
	stored, err := s.Read(ctx, owner, receipt.ContextReceiptID)
	require.NoError(t, err)
	assert.Equal(t, project.ID, stored.ProjectID)
	require.NoError(t, s.DB.First(&project, "id = ?", project.ID).Error)
	assert.Equal(t, registration, project.RegistrationKey)
	assert.Equal(t, "original-repository", project.RepositoryBindingID)
	assert.Equal(t, "Owned project", project.DisplayName)
	assert.True(t, project.AIEnabled)
	assert.Empty(t, project.ActiveRunID)
	assert.EqualValues(t, 3, project.Version, "retries do not advance binding version")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProject{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamRun{}), "metadata/context operations need no execution tables")
	input.WorkspaceID = "another-workspace"
	_, err = s.BindWorkspace(ctx, owner, project.ID, input)
	requireTeamContextError(t, err, "team_workspace_mismatch")
	envelope.WorkspaceID = input.WorkspaceID
	_, err = s.Submit(ctx, owner, encodeTeamContext(t, envelope))
	requireTeamContextError(t, err, "team_workspace_mismatch")
}

func TestTeamProjectWorkspaceBindingRejectsUnconfirmedCrossOwnerAndExistingSource(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	ctx := context.Background()
	registration := teamScopeKey("dashboard-registration/v1", teamScopeKey(owner.UserID, owner.AnswerUserID), "Owned project")
	project := model.TeamProject{ID: "dashboard-project", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, SourceKey: registration, RegistrationKey: registration, ProjectKey: "dashboard-original", DisplayName: "Owned project"}
	require.NoError(t, s.DB.Create(&project).Error)
	input := TeamProjectWorkspaceInput{ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, ProjectKey: envelope.ProjectKey}
	_, err := s.BindWorkspace(ctx, owner, project.ID, input)
	requireTeamContextError(t, err, "team_workspace_binding_invalid")
	input.ConfirmBinding = true
	_, err = s.BindWorkspace(ctx, TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, project.ID, input)
	requireTeamContextError(t, err, "team_project_not_found")
	_, err = s.BindWorkspace(ctx, TeamOwner{UserID: owner.UserID, AnswerUserID: "another-account"}, project.ID, input)
	requireTeamContextError(t, err, "team_project_not_found")
	adopted, err := s.Adopt(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	_, err = s.BindWorkspace(ctx, owner, project.ID, input)
	requireTeamContextError(t, err, "team_workspace_already_adopted")
	_, err = s.BindWorkspace(ctx, owner, adopted.ProjectID, input)
	requireTeamContextError(t, err, "team_workspace_binding_invalid")
	var unchanged model.TeamProject
	require.NoError(t, s.DB.First(&unchanged, "id = ?", project.ID).Error)
	assert.Equal(t, project, unchanged, "all rejected bindings preserve the original project")
}

func TestTeamProjectWorkspaceBindingConcurrentFirstSelectionHasOneWinner(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	registration := teamScopeKey("dashboard-registration/v1", ownerKey, "Selected project")
	project := model.TeamProject{ID: "selected-project", OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, SourceKey: registration, RegistrationKey: registration, ProjectKey: "dashboard-original", DisplayName: "Selected project"}
	require.NoError(t, s.DB.Create(&project).Error)
	start := make(chan struct{})
	type outcome struct {
		workspace string
		err       error
	}
	results := make(chan outcome, 2)
	for _, workspace := range []string{"workspace-one", "workspace-two"} {
		go func(workspace string) {
			<-start
			_, err := s.BindWorkspace(context.Background(), owner, project.ID, TeamProjectWorkspaceInput{ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: workspace, ProjectKey: envelope.ProjectKey, ConfirmBinding: true})
			results <- outcome{workspace, err}
		}(workspace)
	}
	close(start)
	winner := ""
	for range 2 {
		result := <-results
		if result.err == nil {
			assert.Empty(t, winner, "only one physical workspace may win")
			winner = result.workspace
		} else {
			requireTeamContextError(t, result.err, "team_workspace_mismatch")
		}
	}
	require.NotEmpty(t, winner)
	require.NoError(t, s.DB.First(&project, "id = ?", project.ID).Error)
	assert.Equal(t, teamScopeKey(ownerKey, int64(11), envelope.ClientInstanceID, winner, envelope.ProjectKey), project.SourceKey)
	assert.EqualValues(t, 1, project.Version)
}
