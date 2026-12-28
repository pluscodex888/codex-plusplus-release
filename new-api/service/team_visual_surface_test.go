package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualSurfacesPreserveDisplayDecisionAndWithdrawal(t *testing.T) {
	for _, surface := range []string{"windows_desktop", "windows_mobile", "linux_mobile"} {
		t.Run(surface, func(t *testing.T) {
			f := visualDecisionFixture(t)
			f.request.SurfaceKind = surface
			request, challenge := visualDecisionRequest(t, f, "approve", "surface-approve", true)
			require.Equal(t, surface, challenge.SurfaceKind)
			require.Equal(t, surface, request.NativeEventPayload.SurfaceKind)
			decision, err := visualDecide(t, f, request)
			require.NoError(t, err)
			require.Equal(t, "approve", decision.Decision)
			withdraw := visualRevokeRequest(t, f, decision, f.request.StateIDs, "surface-withdraw", decision.CurrentScopeVersion)
			withdraw.Payload.SurfaceKind = surface
			visualRevokeSign(t, f, &withdraw)
			got, err := visualRevoke(t, f, withdraw)
			require.NoError(t, err)
			require.Equal(t, "revoke", got.Decision)
			var stored model.TeamVisualDecisionRecord
			require.NoError(t, f.service.DB.First(&stored, "id = ?", got.DecisionID).Error)
			require.Equal(t, decision.DecisionID, stored.TargetDecisionID)
			replay, err := visualRevoke(t, f, withdraw)
			require.NoError(t, err)
			require.True(t, replay.Replayed)
			require.Equal(t, got.DecisionID, replay.DecisionID)
		})
	}
}

func TestTeamVisualMobileSurfaceCannotSubstituteDesktopObservation(t *testing.T) {
	f := visualDecisionFixture(t)
	f.request.SurfaceKind = "windows_mobile"
	response, challenge := f.create(t)
	proof := f.proof(t, response, challenge)
	proof.DisplayPayload.SurfaceKind = "windows_desktop"
	f.sign(t, &proof)
	raw := visualDesignJSON(t, proof)
	_, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), challenge.ChallengeID, raw)
	require.Error(t, err, "a valid device signature cannot turn a desktop event into phone display")
	var stored model.TeamVisualDisplayChallenge
	require.NoError(t, f.service.DB.First(&stored, "id = ?", challenge.ChallengeID).Error)
	require.Nil(t, stored.DisplayReceiptID)
	proof.DisplayPayload.SurfaceKind = "windows_mobile"
	f.sign(t, &proof)
	raw = visualDesignJSON(t, proof)
	_, err = f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), challenge.ChallengeID, raw)
	require.NoError(t, err)
}

func TestTeamVisualUnknownSurfaceCannotCreateChallengeOrWithdraw(t *testing.T) {
	f := visualDecisionFixture(t)
	f.request.SurfaceKind = "windows_mobile"
	request, _ := visualDecisionRequest(t, f, "approve", "known-surface", true)
	decision, err := visualDecide(t, f, request)
	require.NoError(t, err)
	for _, surface := range []string{"mobile_ui", "model_tool", "", "Windows_Mobile"} {
		t.Run(surface, func(t *testing.T) {
			r := f.request
			r.SurfaceKind = surface
			raw := visualDesignJSON(t, r)
			_, err := f.service.CreateDisplayChallenge(t.Context(), f.f.owner, f.source(raw), f.run.ID, f.candidate.CandidateID, raw)
			requireTeamContextError(t, err, "team_visual_display_invalid")
			rv := visualRevokeRequest(t, f, decision, f.request.StateIDs, "unknown-surface-withdraw", decision.CurrentScopeVersion)
			rv.Payload.SurfaceKind = surface
			visualRevokeSign(t, f, &rv)
			_, err = visualRevoke(t, f, rv)
			require.Error(t, err)
		})
	}
	var count int64
	require.NoError(t, f.service.DB.Model(&model.TeamVisualDecisionRecord{}).Where("target_decision_id = ? AND decision = ?", decision.DecisionID, "revoke").Count(&count).Error)
	require.Zero(t, count)
}
