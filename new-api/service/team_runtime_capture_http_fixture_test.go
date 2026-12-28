package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Export only synthetic test data for the separate production-router test.
// This adds no production fixture endpoint or bypass in authentication.
func TestTeamRuntimeCaptureExportHTTPFixture(t *testing.T) {
	dir := os.Getenv("TEAM_CAPTURE_HTTP_FIXTURE")
	if dir == "" {
		t.Skip("explicit local HTTP composition fixture required")
	}
	abs, err := filepath.Abs(dir)
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(dir) && strings.HasPrefix(strings.ToLower(abs), `D:\team-scratch\`))
	require.NoError(t, os.Mkdir(abs, 0700), "do not overwrite a prior attempt")
	f, _, grant, input := newRuntimePageCaptureServiceFixture(t)
	binding, err := parseTeamRuntimePageCaptureBinding([]byte(input.Body))
	require.NoError(t, err)
	spec, err := parseTeamRuntimeCaptureSpec([]byte(binding.Spec.Body))
	require.NoError(t, err)
	result := runtimePageCaptureResultJSON(t, *spec, binding.Scope, teamRuntimePageCaptureExecution{}, input.Digest, true)
	require.NoError(t, f.s.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.CyberRiskUserState{}))
	owner := model.User{Id: f.owner.UserID, Username: "capture-http-owner", AffCode: "capture1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(f.owner.AnswerUserID)}
	other := model.User{Id: 902, Username: "capture-http-other", AffCode: "capture2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("capture-other-owner")}
	require.NoError(t, f.s.DB.Create(&owner).Error)
	require.NoError(t, f.s.DB.Create(&other).Error)
	for _, token := range []model.Token{{Id: 501, UserId: owner.Id, Key: "syntheticcaptureowner", Status: common.TokenStatusEnabled, RemainQuota: 100, ExpiredTime: -1}, {Id: 502, UserId: other.Id, Key: "syntheticcaptureother", Status: common.TokenStatusEnabled, RemainQuota: 100, ExpiredTime: -1}} {
		require.NoError(t, f.s.DB.Create(&token).Error)
	}
	manifest := map[string]any{"run_id": f.runID, "owner_id": owner.Id, "answer_user_id": f.owner.AnswerUserID, "grant_id": grant.GrantID, "grant_token": grant.Token, "binding_digest": input.Digest, "client_instance_id": "client1", "synthetic": true}
	raw, err := common.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(abs, "fixture.json"), raw, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(abs, "result-template.json"), result, 0600))
	require.NoError(t, f.s.DB.Exec("VACUUM INTO ?", filepath.Join(abs, "fixture.db")).Error)
	t.Log("complete frozen synthetic fixture exported; no model, HTTP request or native capture executed")
}
