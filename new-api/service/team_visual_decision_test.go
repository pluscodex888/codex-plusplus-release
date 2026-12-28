package service

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func visualDecisionFixture(t *testing.T) *visualConfirmationFixture {
	f := newVisualConfirmationFixture(t)
	require.NoError(t, f.service.DB.AutoMigrate(&model.TeamVisualDecisionRecord{}, &model.TeamVisualStateAuthorization{}))
	return f
}

func visualDecisionSign(t *testing.T, f *visualConfirmationFixture, r *dto.TeamVisualDecisionSubmitRequest) {
	t.Helper()
	var value any = r.RejectPayload
	if r.Decision == "approve" {
		var d dto.TeamVisualDesignDecision
		require.NoError(t, common.DecodeJsonStrict([]byte(r.DecisionRaw), &d))
		value = d
	}
	_, digest, err := teamVisualCanonical(value, "")
	require.NoError(t, err)
	r.NativeEventPayload.DecisionDigest = digest
	_, digest, err = teamVisualCanonical(r.NativeEventPayload, "")
	require.NoError(t, err)
	r.DevicePublicKey = base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))
	r.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.key, []byte(dto.TeamVisualUserEventSchema+"\n"+digest)))
}

func visualDecisionRequest(t *testing.T, f *visualConfirmationFixture, decision, key string, display bool) (dto.TeamVisualDecisionSubmitRequest, dto.TeamVisualDisplayChallengePayload) {
	t.Helper()
	f.request.IdempotencyKey = "challenge_" + key
	response, ch := f.create(t)
	var receipt *dto.TeamVisualDisplayReceiptResponse
	if display {
		proof := f.proof(t, response, ch)
		raw := visualDesignJSON(t, proof)
		var err error
		receipt, err = f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), ch.ChallengeID, raw)
		require.NoError(t, err)
	}
	input := dto.TeamVisualDecisionInput{EventID: "event_" + key, ClientTurnID: "turn_" + key, InputText: "明确选择此设计范围", InputSHA256: TeamBytesDigest([]byte("明确选择此设计范围"))}
	r := dto.TeamVisualDecisionSubmitRequest{Schema: dto.TeamVisualDecisionSubmitSchema, ChallengeID: ch.ChallengeID, Decision: decision, NativeEventPayload: dto.TeamVisualUserEventPayload{Schema: dto.TeamVisualUserEventSchema, ChallengeID: ch.ChallengeID, ChallengeDigest: response.ChallengeDigest, Decision: decision, DisplayRunID: ch.DisplayRunID, ProjectID: ch.ProjectID, SessionID: ch.SessionID, ClientInstanceID: ch.ClientInstanceID, WorkspaceID: ch.WorkspaceID, WorkspaceEpoch: ch.WorkspaceEpoch, DeviceBindingDigest: ch.DeviceBindingDigest, SurfaceKind: ch.SurfaceKind, SurfaceBindingRef: ch.SurfaceBindingRef, OccurredAtMs: f.now.UnixMilli()}}
	if decision == "approve" {
		var manifest dto.TeamVisualDesignManifest
		require.NoError(t, common.DecodeJsonStrict([]byte(f.candidate.ManifestRaw), &manifest))
		rid := common.GetUUID()
		if receipt != nil {
			rid = receipt.DisplayReceiptID
			r.NativeEventPayload.DisplayReceiptID = rid
			r.NativeEventPayload.ReceiptDigest = receipt.ReceiptDigest
		}
		d := dto.TeamVisualDesignDecision{Schema: dto.TeamVisualDesignDecisionSchema, Scope: manifest.Scope, CandidateID: f.candidate.CandidateID, BaselineID: manifest.BaselineID, Revision: manifest.Revision, ManifestDigest: f.candidate.Digest, Decision: "approve", StateIDs: ch.StateIDs, RequirementIDs: ch.RequirementIDs, SourceEvent: dto.TeamVisualDesignUserEvent{EventID: input.EventID, ClientTurnID: input.ClientTurnID, InputText: input.InputText, InputSHA256: input.InputSHA256, DisplayReceiptID: rid, DisplayedManifestDigest: f.candidate.Digest}, ExpectedDecisionVersion: ch.ExpectedDecisionVersion, IdempotencyKey: key}
		r.DecisionRaw = string(visualDesignJSON(t, d))
	} else {
		r.RejectPayload = &dto.TeamVisualRejectPayload{Schema: dto.TeamVisualRejectSchema, CandidateID: f.candidate.CandidateID, ManifestDigest: f.candidate.Digest, StateIDs: ch.StateIDs, RequirementIDs: ch.RequirementIDs, ExpectedDecisionVersion: ch.ExpectedDecisionVersion, IdempotencyKey: key, Event: input}
	}
	visualDecisionSign(t, f, &r)
	return r, ch
}

func visualDecide(t *testing.T, f *visualConfirmationFixture, r dto.TeamVisualDecisionSubmitRequest) (*dto.TeamVisualDecisionResponse, error) {
	t.Helper()
	raw := visualDesignJSON(t, r)
	return f.service.RecordUserDecision(t.Context(), f.f.owner, f.source(raw), f.run.ID, f.candidate.CandidateID, raw)
}

func visualRevokeRequest(t *testing.T, f *visualConfirmationFixture, target *dto.TeamVisualDecisionResponse, ids []string, key string, version int64) dto.TeamVisualRevokeRequest {
	t.Helper()
	binding, err := teamVisualDeviceBindingDigest(f.source(nil))
	require.NoError(t, err)
	p := dto.TeamVisualRevokePayload{Schema: dto.TeamVisualRevokeEventSchema, ProjectID: f.run.ProjectID, DecisionID: target.DecisionID, SessionID: f.request.DisplayRunID, StateIDs: ids, ExpectedDecisionVersion: version, IdempotencyKey: key, Event: dto.TeamVisualDecisionInput{EventID: "event_" + key, ClientTurnID: "turn_" + key, InputText: "撤回选定范围", InputSHA256: TeamBytesDigest([]byte("撤回选定范围"))}, DeviceBindingDigest: binding, SurfaceKind: "windows_desktop", SurfaceBindingRef: "another_trusted_surface", OccurredAtMs: f.now.UnixMilli()}
	var row model.TeamVisualDecisionRecord
	require.NoError(t, f.service.DB.First(&row, "id = ?", target.DecisionID).Error)
	p.SessionID = row.SessionID
	r := dto.TeamVisualRevokeRequest{Schema: dto.TeamVisualRevokeSchema, Payload: p, DevicePublicKey: base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))}
	visualRevokeSign(t, f, &r)
	return r
}

func visualRevokeSign(t *testing.T, f *visualConfirmationFixture, r *dto.TeamVisualRevokeRequest) {
	t.Helper()
	_, digest, err := teamVisualCanonical(r.Payload, "")
	require.NoError(t, err)
	r.DevicePublicKey = base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))
	r.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.key, []byte(dto.TeamVisualRevokeEventSchema+"\n"+digest)))
}
func visualRevoke(t *testing.T, f *visualConfirmationFixture, r dto.TeamVisualRevokeRequest) (*dto.TeamVisualDecisionResponse, error) {
	t.Helper()
	raw := visualDesignJSON(t, r)
	return f.service.RevokeDecision(t.Context(), f.f.owner, f.source(raw), r.Payload.ProjectID, r.Payload.DecisionID, raw)
}

func TestTeamVisualDecisionApprovePersistsOriginalAndRecoversLostACK(t *testing.T) {
	f := visualDecisionFixture(t)
	r, ch := visualDecisionRequest(t, f, "approve", "approve_initial", true)
	got, err := visualDecide(t, f, r)
	require.NoError(t, err)
	require.EqualValues(t, 1, got.RecordedVersion)
	require.Len(t, got.EffectiveStates, 2)
	require.False(t, got.Replayed)
	for _, state := range got.EffectiveStates {
		require.Equal(t, "approved", state.State)
		require.Equal(t, got.DecisionID, state.DecisionID)
	}
	var row model.TeamVisualDecisionRecord
	require.NoError(t, f.service.DB.First(&row, "id = ?", got.DecisionID).Error)
	require.Equal(t, string(visualDesignJSON(t, r)), string(row.RequestJSON))
	require.Equal(t, r.DeviceSignature, row.DeviceSignature)
	require.NotNil(t, row.ReceiptID)
	var challenge model.TeamVisualDisplayChallenge
	require.NoError(t, f.service.DB.First(&challenge, "id = ?", ch.ChallengeID).Error)
	require.Equal(t, "consumed", challenge.State)
	recovered, err := f.service.ReadDecisionByIdempotency(t.Context(), f.f.owner, f.run.ProjectID, "approve_initial")
	require.NoError(t, err)
	require.Equal(t, got, recovered)
	replay, err := visualDecide(t, f, r)
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	require.Equal(t, got.DecisionID, replay.DecisionID)
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		var count int64
		require.NoError(t, f.service.DB.Model(table).Where("run_id = ?", f.run.ID).Count(&count).Error)
		require.Zero(t, count)
	}
	require.ErrorIs(t, f.service.DB.Model(&row).Update("decision", "reject").Error, model.ErrTeamVisualAuthorityRetained)
	require.ErrorIs(t, f.service.DB.Delete(&row).Error, model.ErrTeamVisualAuthorityRetained)
	t.Logf("VISUAL_DECISION_GOLDEN=%s", visualDesignJSON(t, map[string]any{"note": "synthetic authenticated evidence, not a real human event or execution grant", "submit": r, "response": got}))
}

func TestTeamVisualDecisionRejectBeforeDisplayAndStrictUnion(t *testing.T) {
	f := visualDecisionFixture(t)
	r, ch := visualDecisionRequest(t, f, "reject", "reject_before_display", false)
	raw := visualDesignJSON(t, r)
	for name, bad := range map[string][]byte{"unknown": append(append([]byte(nil), raw[:len(raw)-1]...), []byte(`,"human":true}`)...), "null event": bytes.Replace(raw, []byte(`"event_id":"event_reject_before_display"`), []byte(`"event_id":null`), 1), "alias": bytes.Replace(raw, []byte(`"schema"`), []byte(`"Schema"`), 1), "missing payload": bytes.Replace(raw, []byte(`"reject_payload":`), []byte(`"unexpected":`), 1), "duplicate": bytes.Replace(raw, []byte(`"decision":"reject"`), []byte(`"decision":"reject","decision":"reject"`), 1)} {
		t.Run(name, func(t *testing.T) {
			_, err := f.service.RecordUserDecision(t.Context(), f.f.owner, f.source(bad), f.run.ID, f.candidate.CandidateID, bad)
			requireTeamContextError(t, err, "team_visual_decision_invalid")
		})
	}
	got, err := visualDecide(t, f, r)
	require.NoError(t, err)
	require.Equal(t, "reject", got.Decision)
	require.Equal(t, "rejected", got.EffectiveStates[0].State)
	var row model.TeamVisualDecisionRecord
	require.NoError(t, f.service.DB.First(&row, "id = ?", got.DecisionID).Error)
	require.Nil(t, row.ReceiptID)
	var c model.TeamVisualDisplayChallenge
	require.NoError(t, f.service.DB.First(&c, "id = ?", ch.ChallengeID).Error)
	require.Equal(t, "consumed", c.State)
	require.Nil(t, c.DisplayReceiptID)
}

func TestTeamVisualDecisionRejectsMissingDisplayAndSignedIdentityChanges(t *testing.T) {
	f := visualDecisionFixture(t)
	missing, _ := visualDecisionRequest(t, f, "approve", "missing_display", false)
	_, err := visualDecide(t, f, missing)
	require.Error(t, err)
	r, _ := visualDecisionRequest(t, f, "approve", "signed_identity", true)
	for name, change := range map[string]func(*dto.TeamVisualDecisionSubmitRequest){
		"other current session":   func(r *dto.TeamVisualDecisionSubmitRequest) { r.NativeEventPayload.SessionID = "forged" },
		"other current workspace": func(r *dto.TeamVisualDecisionSubmitRequest) { r.NativeEventPayload.WorkspaceID = "forged" },
		"old display generation receipt": func(r *dto.TeamVisualDecisionSubmitRequest) {
			r.NativeEventPayload.ReceiptDigest = strings.Repeat("a", 64)
		},
		"wrong challenge": func(r *dto.TeamVisualDecisionSubmitRequest) {
			r.NativeEventPayload.ChallengeDigest = strings.Repeat("a", 64)
		},
		"wrong surface": func(r *dto.TeamVisualDecisionSubmitRequest) {
			r.NativeEventPayload.SurfaceBindingRef = "another_surface"
		},
		"future click": func(r *dto.TeamVisualDecisionSubmitRequest) {
			r.NativeEventPayload.OccurredAtMs = f.now.Add(61 * time.Second).UnixMilli()
		},
		"null approve union": func(r *dto.TeamVisualDecisionSubmitRequest) { r.RejectPayload = &dto.TeamVisualRejectPayload{} },
	} {
		t.Run(name, func(t *testing.T) {
			copy := r
			change(&copy)
			visualDecisionSign(t, f, &copy)
			_, err := visualDecide(t, f, copy)
			requireTeamContextError(t, err, "team_visual_decision_invalid")
		})
	}
	raw := visualDesignJSON(t, r)
	source := f.source(raw)
	source.Device.ConnectionEpoch = "99"
	_, err = f.service.RecordUserDecision(t.Context(), f.f.owner, source, f.run.ID, f.candidate.CandidateID, raw)
	require.Error(t, err)
	badSig := r
	badSig.DeviceSignature = base64.StdEncoding.EncodeToString(make([]byte, 64))
	_, err = visualDecide(t, f, badSig)
	requireTeamContextError(t, err, "team_visual_decision_invalid")
	var n int64
	require.NoError(t, f.service.DB.Model(&model.TeamVisualDecisionRecord{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestTeamVisualDecisionPartialRevokeAndReplayNeverResurrect(t *testing.T) {
	f := visualDecisionFixture(t)
	r, _ := visualDecisionRequest(t, f, "approve", "original_all", true)
	original, err := visualDecide(t, f, r)
	require.NoError(t, err)
	// Another accepted device may narrow permissions after the old run stops.
	require.NoError(t, f.f.s.Cancel(t.Context(), f.f.owner, f.run.ID))
	f.now = f.now.Add(6 * time.Minute)
	f.key = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	revoke := visualRevokeRequest(t, f, original, original.StateIDs[:1], "partial_revoke", 1)
	revoked, err := visualRevoke(t, f, revoke)
	require.NoError(t, err)
	require.EqualValues(t, 2, revoked.CurrentScopeVersion)
	require.Len(t, revoked.EffectiveStates, 1)
	require.Equal(t, "revoked", revoked.EffectiveStates[0].State)
	current, err := f.service.ReadDecision(t.Context(), f.f.owner, f.run.ProjectID, original.DecisionID)
	require.NoError(t, err)
	require.Equal(t, "revoked", current.EffectiveStates[0].State)
	require.Equal(t, "approved", current.EffectiveStates[1].State)
	oldReplay, err := visualDecide(t, f, r)
	require.NoError(t, err)
	require.True(t, oldReplay.Replayed)
	require.EqualValues(t, 1, oldReplay.RecordedVersion)
	require.EqualValues(t, 2, oldReplay.CurrentScopeVersion)
	require.Equal(t, current.EffectiveStates, oldReplay.EffectiveStates)
	again, err := visualRevoke(t, f, revoke)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, revoked.DecisionID, again.DecisionID)
	revoke.Payload.IdempotencyKey = "new_attempt"
	revoke.Payload.Event.EventID = "new_event"
	revoke.Payload.ExpectedDecisionVersion = 2
	visualRevokeSign(t, f, &revoke)
	_, err = visualRevoke(t, f, revoke)
	requireTeamContextError(t, err, "team_visual_decision_conflict")
}

func TestTeamVisualDecisionSharedCASAndOlderRevokeCannotRemoveNewApproval(t *testing.T) {
	f := visualDecisionFixture(t)
	r1, _ := visualDecisionRequest(t, f, "approve", "first", true)
	stale, _ := visualDecisionRequest(t, f, "reject", "stale", false)
	first, err := visualDecide(t, f, r1)
	require.NoError(t, err)
	_, err = visualDecide(t, f, stale)
	requireTeamContextError(t, err, "team_visual_decision_conflict")
	f.request.StateIDs = first.StateIDs[:1]
	r2, _ := visualDecisionRequest(t, f, "approve", "new_selection", true)
	second, err := visualDecide(t, f, r2)
	require.NoError(t, err)
	require.EqualValues(t, 2, second.RecordedVersion)
	revoke := visualRevokeRequest(t, f, first, first.StateIDs, "stale_target", 2)
	_, err = visualRevoke(t, f, revoke)
	requireTeamContextError(t, err, "team_visual_decision_conflict")
	current, err := f.service.ReadDecision(t.Context(), f.f.owner, f.run.ProjectID, first.DecisionID)
	require.NoError(t, err)
	require.Equal(t, second.DecisionID, current.EffectiveStates[0].DecisionID)
	require.Equal(t, first.DecisionID, current.EffectiveStates[1].DecisionID)
	revoke = visualRevokeRequest(t, f, first, first.StateIDs[1:], "remaining_old_state", 2)
	got, err := visualRevoke(t, f, revoke)
	require.NoError(t, err)
	require.EqualValues(t, 3, got.RecordedVersion)
}

func TestTeamVisualDecisionIdempotencyEventAndOwnerPartitions(t *testing.T) {
	f := visualDecisionFixture(t)
	r, _ := visualDecisionRequest(t, f, "approve", "one_event", true)
	got, err := visualDecide(t, f, r)
	require.NoError(t, err)
	changed := r
	changed.NativeEventPayload.OccurredAtMs++
	visualDecisionSign(t, f, &changed)
	_, err = visualDecide(t, f, changed)
	requireTeamContextError(t, err, "team_visual_decision_conflict")
	other := f.f.owner
	other.AnswerUserID = "other_owner"
	_, err = f.service.ReadDecision(t.Context(), other, f.run.ProjectID, got.DecisionID)
	requireTeamContextError(t, err, "team_visual_decision_not_found")
	_, err = f.service.ReadDecisionByIdempotency(t.Context(), other, f.run.ProjectID, "one_event")
	requireTeamContextError(t, err, "team_visual_decision_not_found")
	_, err = f.service.ReadDecision(t.Context(), f.f.owner, strings.Repeat("f", 32), got.DecisionID)
	requireTeamContextError(t, err, "team_visual_decision_not_found")
	next, _ := visualDecisionRequest(t, f, "reject", "different_key", false)
	next.RejectPayload.Event.EventID = "event_one_event"
	visualDecisionSign(t, f, &next)
	_, err = visualDecide(t, f, next)
	requireTeamContextError(t, err, "team_visual_decision_conflict")
	current, err := f.service.ReadDecision(t.Context(), f.f.owner, f.run.ProjectID, got.DecisionID)
	require.NoError(t, err)
	require.EqualValues(t, 1, current.CurrentScopeVersion)
	revoke := visualRevokeRequest(t, f, got, got.StateIDs, "wrong_session", 1)
	revoke.Payload.SessionID = "free_namespace"
	visualRevokeSign(t, f, &revoke)
	_, err = visualRevoke(t, f, revoke)
	requireTeamContextError(t, err, "team_visual_decision_conflict")
}

func TestTeamVisualDecisionFinalExpiryRollsBackAllWrites(t *testing.T) {
	for _, kind := range []string{"approve", "reject"} {
		t.Run(kind, func(t *testing.T) {
			f := visualDecisionFixture(t)
			r, ch := visualDecisionRequest(t, f, kind, "expiry_"+kind, kind == "approve")
			raw := visualDesignJSON(t, r)
			source := f.source(raw)
			calls := 0
			f.service.Now = func() time.Time {
				calls++
				if calls >= 4 {
					return f.now.Add(31 * time.Second)
				}
				return f.now
			}
			_, err := f.service.RecordUserDecision(t.Context(), f.f.owner, source, f.run.ID, f.candidate.CandidateID, raw)
			requireTeamContextError(t, err, "team_visual_display_expired")
			var n int64
			require.NoError(t, f.service.DB.Model(&model.TeamVisualDecisionRecord{}).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, f.service.DB.Model(&model.TeamVisualStateAuthorization{}).Count(&n).Error)
			require.Zero(t, n)
			var scope model.TeamVisualDecisionScope
			require.NoError(t, f.service.DB.First(&scope, "id = ?", ch.ScopeID).Error)
			require.Zero(t, scope.Version)
		})
	}
}

func TestTeamVisualDecisionIndependentConnectionsCASAndIdempotentReplay(t *testing.T) {
	for _, same := range []bool{true, false} {
		name := "competing decisions"
		if same {
			name = "same event retry"
		}
		t.Run(name, func(t *testing.T) {
			f := visualDecisionFixture(t)
			r, _ := visualDecisionRequest(t, f, "approve", "concurrent_a", true)
			requests := []dto.TeamVisualDecisionSubmitRequest{r, r}
			if !same {
				requests[1], _ = visualDecisionRequest(t, f, "reject", "concurrent_b", false)
			}
			path := filepath.Join(t.TempDir(), "visual-decisions.db")
			require.NoError(t, f.service.DB.Exec("VACUUM INTO ?", path).Error)
			services := []TeamVisualConfirmationService{}
			for i := 0; i < 2; i++ {
				db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				sqlDB.SetMaxOpenConns(1)
				require.NoError(t, db.Exec("PRAGMA busy_timeout=5000").Error)
				t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
				services = append(services, TeamVisualConfirmationService{DB: db, Now: f.service.Now})
			}
			type result struct {
				response *dto.TeamVisualDecisionResponse
				err      error
			}
			results := make(chan result, 2)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i, svc := range services {
				raw := visualDesignJSON(t, requests[i])
				source := f.source(raw)
				wg.Add(1)
				go func(s TeamVisualConfirmationService) {
					defer wg.Done()
					<-start
					got, err := s.RecordUserDecision(t.Context(), f.f.owner, source, f.run.ID, f.candidate.CandidateID, raw)
					results <- result{got, err}
				}(svc)
			}
			close(start)
			wg.Wait()
			close(results)
			success, replays, conflicts := 0, 0, 0
			for result := range results {
				if result.err != nil {
					requireTeamContextError(t, result.err, "team_visual_decision_conflict")
					conflicts++
					continue
				}
				success++
				if result.response.Replayed {
					replays++
				}
				require.EqualValues(t, 1, result.response.CurrentScopeVersion)
			}
			if same {
				require.Equal(t, 2, success)
				require.Equal(t, 1, replays)
				require.Zero(t, conflicts)
			} else {
				require.Equal(t, 1, success)
				require.Equal(t, 1, conflicts)
			}
			var count int64
			require.NoError(t, services[0].DB.Model(&model.TeamVisualDecisionRecord{}).Count(&count).Error)
			require.EqualValues(t, 1, count)
		})
	}
}

func TestTeamVisualDecisionOriginalCandidateAndNewDisplayRunStaySeparate(t *testing.T) {
	f := visualDecisionFixture(t)
	require.NoError(t, f.f.s.Cancel(t.Context(), f.f.owner, f.run.ID))
	require.NoError(t, f.f.s.ReconcileQuiescence(t.Context(), f.f.owner, f.run.ID, f.run.ClientInstanceID))
	var binding model.TeamWorkspaceBinding
	require.NoError(t, f.service.DB.First(&binding, "id = ?", f.run.BindingID).Error)
	var receipt model.TeamContextReceipt
	require.NoError(t, f.service.DB.First(&receipt, "id = ?", binding.LatestReceiptID).Error)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.ID, receipt.Digest
	envelope.ClientTurnID, envelope.IdempotencyKey = "new_decision_display_turn", "new_decision_display_context"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.ID}
	updated, err := (TeamContextService{DB: f.service.DB}).Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err := f.f.s.Start(t.Context(), f.f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: updated.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "new_decision_display_run", Input: []byte(`"确认历史设计"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	f.request.DisplayRunID = accepted.RunID
	r, _ := visualDecisionRequest(t, f, "approve", "history_approval", true)
	got, err := visualDecide(t, f, r)
	require.NoError(t, err)
	var stored model.TeamVisualDecisionRecord
	require.NoError(t, f.service.DB.First(&stored, "id = ?", got.DecisionID).Error)
	require.Equal(t, f.run.ID, stored.SourceRunID)
	require.Equal(t, accepted.RunID, stored.DisplayRunID)
	require.NotEqual(t, stored.SourceRunID, stored.DisplayRunID)
	var oldDecision dto.TeamVisualDesignDecision
	require.NoError(t, common.DecodeJsonStrict([]byte(r.DecisionRaw), &oldDecision))
	require.Equal(t, f.run.ID, oldDecision.Scope.RunID)
	require.Equal(t, accepted.RunID, r.NativeEventPayload.DisplayRunID)
}

func TestTeamVisualDecisionStateInputsBindOriginalImageBytes(t *testing.T) {
	manifest, _, _ := visualDesignFixture(t)
	state := manifest.States[0]
	first, err := teamVisualStateInputsDigest(manifest, state)
	require.NoError(t, err)
	manifest.Images = append([]dto.TeamVisualDesignImage(nil), manifest.Images...)
	manifest.Images[0].SHA256 = strings.Repeat("e", 64)
	changed, err := teamVisualStateInputsDigest(manifest, state)
	require.NoError(t, err)
	require.NotEqual(t, first, changed)
	manifest.Images[0].WidthPX++
	resized, err := teamVisualStateInputsDigest(manifest, state)
	require.NoError(t, err)
	require.NotEqual(t, changed, resized)
	manifest.Images[1].SHA256 = strings.Repeat("d", 64)
	unrelated, err := teamVisualStateInputsDigest(manifest, state)
	require.NoError(t, err)
	require.Equal(t, resized, unrelated, "unrelated state must not invalidate this state's exact inputs")
}
