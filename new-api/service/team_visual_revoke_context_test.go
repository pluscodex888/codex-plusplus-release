package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualRevokeContextCurrentDeviceAndReadOnlyProjection(t *testing.T) {
	f := visualDecisionFixture(t)
	r, _ := visualDecisionRequest(t, f, "approve", "context_target", true)
	approved, err := visualDecide(t, f, r)
	require.NoError(t, err)
	raw := []byte(`{"schema":"team-visual-revoke-context/v1"}`)
	original := f.source(raw)
	current := original
	current.Gateway.BridgeSessionID = "new_bridge_session"
	current.Gateway.BridgeConnectionID = "new_bridge_connection"
	current.Device.DeviceID = "new_desktop_device"
	current.Device.DesktopBindID = "new_desktop_bind"
	current.Device.ConnectionEpoch = "6"
	current.Device.PublicKeySHA256 = strings.Repeat("f", 64)
	// Availability of the old display/run is not a prerequisite for revocation.
	require.NoError(t, f.service.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "canceled"}).Error)
	oldDigest, err := teamVisualDeviceBindingDigest(original)
	require.NoError(t, err)
	newDigest, err := teamVisualDeviceBindingDigest(current)
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		got, err := f.service.ReadRevokeContext(t.Context(), f.f.owner, current, f.run.ProjectID, approved.DecisionID, raw)
		require.NoError(t, err)
		require.Equal(t, dto.TeamVisualRevokeContextSchema, got.Schema)
		require.Equal(t, f.run.ProjectID, got.ProjectID)
		require.Equal(t, r.NativeEventPayload.SessionID, got.SessionID)
		require.Equal(t, newDigest, got.DeviceBindingDigest)
		require.NotEqual(t, oldDigest, got.DeviceBindingDigest)
		require.Equal(t, approved, got.Decision)
		require.Equal(t, f.now.UnixMilli(), got.IssuedAtMs)
		require.Equal(t, current.Device.ValidUntilMS, got.ExpiresAtMs)
	}
	// Existing signed Revoke remains the only authority-changing operation.
	revoke := visualRevokeRequest(t, f, approved, approved.StateIDs[:1], "context_revoke", approved.CurrentScopeVersion)
	_, err = visualRevoke(t, f, revoke)
	require.NoError(t, err)
	got, err := f.service.ReadRevokeContext(t.Context(), f.f.owner, current, f.run.ProjectID, approved.DecisionID, raw)
	require.NoError(t, err)
	require.Equal(t, approved.DecisionID, got.Decision.DecisionID)
	require.Equal(t, "approve", got.Decision.Decision)
	require.EqualValues(t, 2, got.Decision.CurrentScopeVersion)
	require.Equal(t, "revoked", got.Decision.EffectiveStates[0].State)
	require.Equal(t, "approved", got.Decision.EffectiveStates[1].State)
	var count int64
	require.NoError(t, f.service.DB.Model(&model.TeamVisualDecisionRecord{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	for _, table := range []any{&model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		require.NoError(t, f.service.DB.Model(table).Where("run_id = ?", f.run.ID).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestTeamVisualRevokeContextStrictBodyScopeAndExpiry(t *testing.T) {
	f := visualDecisionFixture(t)
	r, _ := visualDecisionRequest(t, f, "approve", "context_target", true)
	approved, err := visualDecide(t, f, r)
	require.NoError(t, err)
	raw := []byte(`{"schema":"team-visual-revoke-context/v1"}`)
	for _, bad := range []string{`{}`, `null`, `{"schema":null}`, `{"schema":"team-visual-revoke-context/v1","ttl":60}`, `{"schema":"team-visual-revoke-context/v1","schema":"team-visual-revoke-context/v1"}`, `{"schema":"wrong"}`, strings.Repeat(" ", dto.TeamVisualGatewayBodyLimit+1)} {
		t.Run("body_"+string(rune('a'+len(bad)%26))+"_"+strings.TrimSpace(bad[:min(len(bad), 12)]), func(t *testing.T) {
			b := []byte(bad)
			got, err := f.service.ReadRevokeContext(t.Context(), f.f.owner, f.source(b), f.run.ProjectID, approved.DecisionID, b)
			require.Error(t, err)
			require.Nil(t, got)
		})
	}
	for name, change := range map[string]func(*dto.TeamVisualGatewayDeviceSource){
		"owner":                 func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.UserID++ },
		"answer_owner":          func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.AnswerUserID = "foreign" },
		"body_sha":              func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.BodySHA256 = strings.Repeat("0", 64) },
		"old_version":           func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.Version = dto.TeamVisualGatewayVersion },
		"expired":               func(s *dto.TeamVisualGatewayDeviceSource) { s.Device.ValidUntilMS = f.now.UnixMilli() },
		"revoked_authorization": func(s *dto.TeamVisualGatewayDeviceSource) { s.Device.AuthorizationExpiresAtMS = f.now.UnixMilli() },
		"stale_observation": func(s *dto.TeamVisualGatewayDeviceSource) {
			s.Device.ObservedAtMS = f.now.Add(-61 * time.Second).UnixMilli()
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := f.source(raw)
			change(&s)
			got, err := f.service.ReadRevokeContext(t.Context(), f.f.owner, s, f.run.ProjectID, approved.DecisionID, raw)
			require.Error(t, err)
			require.Nil(t, got)
		})
	}
	for _, project := range []string{"../project", strings.Repeat("f", 32)} {
		got, err := f.service.ReadRevokeContext(t.Context(), f.f.owner, f.source(raw), project, approved.DecisionID, raw)
		require.Error(t, err)
		require.Nil(t, got)
	}
	other := f.f.owner
	other.UserID++
	source := f.source(raw)
	source.Gateway.UserID = other.UserID
	got, err := f.service.ReadRevokeContext(t.Context(), other, source, f.run.ProjectID, approved.DecisionID, raw)
	require.Error(t, err)
	require.Nil(t, got)
	source = f.source(raw)
	source.Device.ValidUntilMS = f.now.Add(2 * time.Minute).UnixMilli()
	got, err = f.service.ReadRevokeContext(t.Context(), f.f.owner, source, f.run.ProjectID, approved.DecisionID, raw)
	require.NoError(t, err)
	require.Equal(t, f.now.Add(time.Minute).UnixMilli(), got.ExpiresAtMs)
	// Time advances while scope/current-state locks are obtained: no stale lease.
	source = f.source(raw)
	calls := 0
	service := f.service
	service.Now = func() time.Time {
		calls++
		if calls > 1 {
			return f.now.Add(time.Minute)
		}
		return f.now
	}
	got, err = service.ReadRevokeContext(t.Context(), f.f.owner, source, f.run.ProjectID, approved.DecisionID, raw)
	require.Error(t, err)
	require.Nil(t, got)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err = f.service.ReadRevokeContext(ctx, f.f.owner, source, f.run.ProjectID, approved.DecisionID, raw)
	require.Error(t, err)
	require.Nil(t, got)
}

func TestTeamVisualRevokeContextRejectIsNotAnApprovalTarget(t *testing.T) {
	f := visualDecisionFixture(t)
	r, _ := visualDecisionRequest(t, f, "reject", "context_rejected", false)
	rejected, err := visualDecide(t, f, r)
	require.NoError(t, err)
	raw := []byte(`{"schema":"team-visual-revoke-context/v1"}`)
	got, err := f.service.ReadRevokeContext(t.Context(), f.f.owner, f.source(raw), f.run.ProjectID, rejected.DecisionID, raw)
	require.Error(t, err)
	require.Nil(t, got)
}
