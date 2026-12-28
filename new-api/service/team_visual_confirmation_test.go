package service

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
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

type visualConfirmationFixture struct {
	f         imageOperationEvidenceFixture
	ops       []*model.TeamToolOperation
	candidate *dto.TeamVisualDesignCandidate
	run       model.TeamRun
	service   TeamVisualConfirmationService
	now       time.Time
	key       ed25519.PrivateKey
	request   dto.TeamVisualDisplayRequest
}

func newVisualConfirmationFixture(t *testing.T) *visualConfirmationFixture {
	t.Helper()
	f, ops, candidate, run := visualOperationSourcesFixture(t)
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamVisualDecisionScope{}, &model.TeamVisualDisplayChallenge{}))
	var manifest dto.TeamVisualDesignManifest
	require.NoError(t, common.DecodeJsonStrict([]byte(candidate.ManifestRaw), &manifest))
	fixture := &visualConfirmationFixture{f: f, ops: ops, candidate: candidate, run: run, now: time.Now().UTC().Truncate(time.Second), key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))}
	fixture.service = TeamVisualConfirmationService{DB: f.s.DB, Now: func() time.Time { return fixture.now }}
	fixture.request = dto.TeamVisualDisplayRequest{Schema: dto.TeamVisualDisplayRequestSchema, DisplayRunID: run.ID, StateIDs: []string{}, SurfaceKind: "windows_desktop", SurfaceBindingRef: "surface_fixture_1", IdempotencyKey: "display_fixture_1"}
	for _, state := range manifest.States {
		fixture.request.StateIDs = append(fixture.request.StateIDs, state.StateID)
	}
	return fixture
}

func (f *visualConfirmationFixture) source(raw []byte) dto.TeamVisualGatewayDeviceSource {
	return dto.TeamVisualGatewayDeviceSource{Gateway: dto.TeamVisualGatewaySource{Version: dto.TeamVisualGatewayDeviceVersion, KeyID: "visual-fixture-key", UserID: f.f.owner.UserID, AnswerUserID: f.f.owner.AnswerUserID, BridgeSessionID: "bridge_session_1", BridgeConnectionID: "bridge_connection_1", FrameRequestID: "frame_request_1", FrameMethod: 82, FrameSequence: 7, BodySHA256: TeamBytesDigest(raw), VerifiedAt: f.now.Unix()}, Device: dto.TeamVisualGatewayDeviceBinding{Profile: dto.TeamVisualGatewayDeviceProfile, DeviceID: "device_fixture_1", AuthVersion: "1", OwnershipRevision: "2", CredentialVersion: "3", PublicKeySHA256: TeamBytesDigest(f.key.Public().(ed25519.PublicKey)), TerminalGatewayID: "gateway_fixture_1", TunnelGeneration: "4", DesktopBindID: "bind_fixture_1", ConnectionEpoch: "5", AuthorizationExpiresAtMS: f.now.Add(10 * time.Minute).UnixMilli(), ObservedAtMS: f.now.UnixMilli(), ValidUntilMS: f.now.Add(30 * time.Second).UnixMilli()}}
}

func (f *visualConfirmationFixture) create(t *testing.T) (*dto.TeamVisualDisplayChallengeResponse, dto.TeamVisualDisplayChallengePayload) {
	t.Helper()
	raw := visualDesignJSON(t, f.request)
	response, err := f.service.CreateDisplayChallenge(t.Context(), f.f.owner, f.source(raw), f.run.ID, f.candidate.CandidateID, raw)
	require.NoError(t, err)
	var payload dto.TeamVisualDisplayChallengePayload
	require.NoError(t, common.DecodeJsonStrict([]byte(response.ChallengeRaw), &payload))
	return response, payload
}

func (f *visualConfirmationFixture) proof(t *testing.T, response *dto.TeamVisualDisplayChallengeResponse, challenge dto.TeamVisualDisplayChallengePayload) dto.TeamVisualDisplayProofRequest {
	t.Helper()
	payload := dto.TeamVisualDisplayPayload{Schema: dto.TeamVisualDisplayEventSchema, ChallengeID: response.ChallengeID, ChallengeDigest: response.ChallengeDigest, DeviceBindingDigest: challenge.DeviceBindingDigest, SurfaceKind: challenge.SurfaceKind, SurfaceBindingRef: challenge.SurfaceBindingRef, ManifestDigest: challenge.ManifestDigest, GalleryDigest: challenge.GalleryDigest, StateIDs: challenge.StateIDs, RequirementIDs: challenge.RequirementIDs, PresentationID: "presentation_fixture_1", DisplayGeneration: 1, Images: []dto.TeamVisualDisplayedImage{}, DisplayedAtMs: f.now.UnixMilli(), DisplayReceiptID: common.GetUUID()}
	for i, image := range challenge.Images {
		payload.Images = append(payload.Images, dto.TeamVisualDisplayedImage{ImageID: image.ImageID, SHA256: image.SHA256, WidthPX: image.WidthPX, HeightPX: image.HeightPX, DisplayEventID: fmt.Sprintf("display_image_%d", i)})
	}
	proof := dto.TeamVisualDisplayProofRequest{Schema: dto.TeamVisualDisplayProofSchema, DisplayPayload: payload, DevicePublicKey: base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))}
	f.sign(t, &proof)
	return proof
}

func (f *visualConfirmationFixture) sign(t *testing.T, proof *dto.TeamVisualDisplayProofRequest) {
	t.Helper()
	_, digest, err := teamVisualCanonical(proof.DisplayPayload, "")
	require.NoError(t, err)
	proof.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.key, []byte(dto.TeamVisualDisplayEventSchema+"\n"+digest)))
}

func TestTeamVisualConfirmationHistoricalChallengeAndCompleteDisplayReceipt(t *testing.T) {
	f := newVisualConfirmationFixture(t)
	response, challenge := f.create(t)
	require.False(t, response.Replayed)
	require.Len(t, challenge.Images, 2)
	require.Equal(t, f.run.ID, challenge.SourceRunID)
	require.Equal(t, f.run.ID, challenge.DisplayRunID)
	require.Equal(t, f.run.SessionID, challenge.SessionID)
	require.NotEqual(t, f.source(nil).Gateway.BridgeSessionID, challenge.SessionID, "different identity domains")
	require.Equal(t, int64(300000), challenge.ExpiresAtMs-challenge.IssuedAtMs)
	nonce, err := base64.RawURLEncoding.DecodeString(challenge.Nonce)
	require.NoError(t, err)
	require.Len(t, nonce, 32)
	var stored model.TeamVisualDisplayChallenge
	require.NoError(t, f.service.DB.First(&stored, "id = ?", challenge.ChallengeID).Error)
	require.Nil(t, stored.DisplayReceiptID)
	var sources dto.TeamVisualDesignSources
	require.NoError(t, common.DecodeJsonStrict([]byte(stored.SourcesJSON), &sources))
	require.Equal(t, f.f.grant.RunID, sources.Images[0].Producer.RunID, "old completed/retired producer remains historical")
	require.NotEqual(t, challenge.DisplayRunID, sources.Images[0].Producer.RunID)
	replay, _ := f.create(t)
	require.True(t, replay.Replayed)
	require.Equal(t, response.ChallengeRaw, replay.ChallengeRaw)
	proof := f.proof(t, response, challenge)
	raw := visualDesignJSON(t, proof)
	receipt, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), challenge.ChallengeID, raw)
	require.NoError(t, err)
	require.False(t, receipt.Replayed)
	require.Equal(t, proof.DisplayPayload.DisplayReceiptID, receipt.DisplayReceiptID)
	require.NoError(t, f.service.DB.First(&stored, "id = ?", challenge.ChallengeID).Error)
	require.Equal(t, "displayed", stored.State)
	require.Equal(t, string(raw), string(stored.DisplayRequestJSON))
	require.Equal(t, TeamBytesDigest(raw), stored.DisplayRequestRawSHA256)
	require.Equal(t, proof.DeviceSignature, stored.DeviceSignature)
	t.Logf("VISUAL_DISPLAY_GOLDEN=%s", visualDesignJSON(t, map[string]any{"note": "Synthetic authenticated journal metadata and public test key; not a real screen/human approval", "device_source": f.source(raw), "device_binding_domain": "team-visual-device-binding/v1", "challenge_response": response, "display_proof_request": proof, "receipt_response": receipt, "signing_message": dto.TeamVisualDisplayEventSchema + "\n" + stored.DisplayPayloadDigest}))
	var scope model.TeamVisualDecisionScope
	require.NoError(t, f.service.DB.First(&scope, "id = ?", stored.ScopeID).Error)
	require.Zero(t, scope.Version)
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		var count int64
		require.NoError(t, f.service.DB.Model(table).Where("run_id = ?", f.run.ID).Count(&count).Error)
		require.Zero(t, count)
	}
	// Replays return the original result without refreshing it or advancing an
	// approval head, even after the challenge expires and run has stopped.
	require.NoError(t, f.f.s.Cancel(t.Context(), f.f.owner, f.run.ID))
	f.now = f.now.Add(6 * time.Minute)
	again, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), challenge.ChallengeID, raw)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, receipt.ReceiptDigest, again.ReceiptDigest)
}

func TestTeamVisualConfirmationReusesHistoricalCandidateWithNewDisplayRun(t *testing.T) {
	f := newVisualConfirmationFixture(t)
	require.NoError(t, f.f.s.Cancel(t.Context(), f.f.owner, f.run.ID))
	require.NoError(t, f.f.s.ReconcileQuiescence(t.Context(), f.f.owner, f.run.ID, f.run.ClientInstanceID))
	var binding model.TeamWorkspaceBinding
	require.NoError(t, f.service.DB.First(&binding, "id = ?", f.run.BindingID).Error)
	var receipt model.TeamContextReceipt
	require.NoError(t, f.service.DB.First(&receipt, "id = ?", binding.LatestReceiptID).Error)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.ID, receipt.Digest
	envelope.ClientTurnID, envelope.IdempotencyKey = "later_display_turn", "later_display_context"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.ID}
	updated, err := (TeamContextService{DB: f.service.DB}).Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err := f.f.s.Start(t.Context(), f.f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: updated.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "later_display_start", Input: []byte(`"重新查看历史设计"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	require.NotEqual(t, f.run.ID, accepted.RunID)
	f.request.DisplayRunID = accepted.RunID
	response, challenge := f.create(t)
	require.Equal(t, f.run.ID, challenge.SourceRunID)
	require.Equal(t, accepted.RunID, challenge.DisplayRunID)
	proof := f.proof(t, response, challenge)
	raw := visualDesignJSON(t, proof)
	_, err = f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), challenge.ChallengeID, raw)
	require.NoError(t, err)
	original, err := (TeamVisualDesignCandidateService{DB: f.service.DB}).Read(t.Context(), f.f.owner, f.run.ID, f.candidate.CandidateID)
	require.NoError(t, err)
	require.Equal(t, f.candidate.ManifestRaw, original.ManifestRaw)
}

func TestTeamVisualConfirmationRejectsRequestIdentityAndPartialReports(t *testing.T) {
	f := newVisualConfirmationFixture(t)
	raw := visualDesignJSON(t, f.request)
	for name, mutate := range map[string]func(*dto.TeamVisualGatewayDeviceSource){
		"v1":    func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.Version = dto.TeamVisualGatewayVersion },
		"owner": func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.AnswerUserID = "other" },
		"body":  func(s *dto.TeamVisualGatewayDeviceSource) { s.Gateway.BodySHA256 = strings.Repeat("f", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			source := f.source(raw)
			mutate(&source)
			_, err := f.service.CreateDisplayChallenge(t.Context(), f.f.owner, source, f.run.ID, f.candidate.CandidateID, raw)
			requireTeamContextError(t, err, "team_visual_gateway_required")
		})
	}
	for _, invalid := range []string{`{}`, string(raw[:len(raw)-1]) + `,"approved":true}`, strings.Replace(string(raw), `"schema"`, `"Schema"`, 1), strings.Replace(string(raw), `"schema":`, `"schema":"duplicate","schema":`, 1)} {
		body := []byte(invalid)
		_, err := f.service.CreateDisplayChallenge(t.Context(), f.f.owner, f.source(body), f.run.ID, f.candidate.CandidateID, body)
		requireTeamContextError(t, err, "team_visual_display_invalid")
	}
	for name, change := range map[string]func(*dto.TeamVisualDisplayRequest){"state": func(r *dto.TeamVisualDisplayRequest) { r.StateIDs = []string{"unrelated"} }, "surface": func(r *dto.TeamVisualDisplayRequest) { r.SurfaceKind = "model_tool" }, "displayrun": func(r *dto.TeamVisualDisplayRequest) { r.DisplayRunID = strings.Repeat("1", 32) }} {
		t.Run(name, func(t *testing.T) {
			r := f.request
			change(&r)
			body := visualDesignJSON(t, r)
			_, err := f.service.CreateDisplayChallenge(t.Context(), f.f.owner, f.source(body), f.run.ID, f.candidate.CandidateID, body)
			require.Error(t, err)
		})
	}
	response, challenge := f.create(t)
	for name, mutate := range map[string]func(*dto.TeamVisualDisplayProofRequest){
		"partial gallery": func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.Images = p.DisplayPayload.Images[:1] },
		"wrong image sha": func(p *dto.TeamVisualDisplayProofRequest) {
			p.DisplayPayload.Images[0].SHA256 = strings.Repeat("f", 64)
		},
		"wrong decoded dimensions": func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.Images[0].WidthPX++ },
		"reordered gallery": func(p *dto.TeamVisualDisplayProofRequest) {
			p.DisplayPayload.Images[0], p.DisplayPayload.Images[1] = p.DisplayPayload.Images[1], p.DisplayPayload.Images[0]
		},
		"event reuse": func(p *dto.TeamVisualDisplayProofRequest) {
			p.DisplayPayload.Images[1].DisplayEventID = p.DisplayPayload.Images[0].DisplayEventID
		},
		"manifest":     func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.ManifestDigest = strings.Repeat("f", 64) },
		"gallery":      func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.GalleryDigest = strings.Repeat("f", 64) },
		"scope":        func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.StateIDs = []string{"unrelated"} },
		"requirements": func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.RequirementIDs = []string{"unrelated"} },
		"surface":      func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.SurfaceBindingRef = "new_surface" },
		"generation":   func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.DisplayGeneration = 0 },
		"too future": func(p *dto.TeamVisualDisplayProofRequest) {
			p.DisplayPayload.DisplayedAtMs = f.now.Add(61 * time.Second).UnixMilli()
		},
		"prior to challenge": func(p *dto.TeamVisualDisplayProofRequest) { p.DisplayPayload.DisplayedAtMs = challenge.IssuedAtMs - 1 },
		"unknown public key": func(p *dto.TeamVisualDisplayProofRequest) {
			p.DevicePublicKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0}, 32))
		},
	} {
		t.Run(name, func(t *testing.T) {
			proof := f.proof(t, response, challenge)
			mutate(&proof)
			f.sign(t, &proof)
			body := visualDesignJSON(t, proof)
			_, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(body), challenge.ChallengeID, body)
			requireTeamContextError(t, err, "team_visual_display_invalid")
		})
	}
	t.Run("bad signature", func(t *testing.T) {
		proof := f.proof(t, response, challenge)
		proof.DeviceSignature = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0}, 64))
		body := visualDesignJSON(t, proof)
		_, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(body), challenge.ChallengeID, body)
		requireTeamContextError(t, err, "team_visual_display_invalid")
	})
	t.Run("new device cannot replay old unsubmitted display", func(t *testing.T) {
		proof := f.proof(t, response, challenge)
		body := visualDesignJSON(t, proof)
		source := f.source(body)
		source.Device.ConnectionEpoch = "6"
		_, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, source, challenge.ChallengeID, body)
		requireTeamContextError(t, err, "team_visual_display_invalid")
	})
	var row model.TeamVisualDisplayChallenge
	require.NoError(t, f.service.DB.First(&row, "id = ?", challenge.ChallengeID).Error)
	require.Equal(t, "issued", row.State)
	require.Nil(t, row.DisplayReceiptID)
}

func TestTeamVisualConfirmationCurrentBindingAndSourceChangesFenceReceipt(t *testing.T) {
	for _, change := range []string{"workspace", "binding", "mirror", "source", "valid_but_replaced_source", "head_version", "expired", "device_expired_after_lock", "expiry_after_update", "storage"} {
		t.Run(change, func(t *testing.T) {
			f := newVisualConfirmationFixture(t)
			response, challenge := f.create(t)
			proof := f.proof(t, response, challenge)
			raw := visualDesignJSON(t, proof)
			source := f.source(raw)
			expected := "team_visual_display_conflict"
			switch change {
			case "workspace":
				require.NoError(t, f.service.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("workspace_epoch", "changed").Error)
			case "binding":
				require.NoError(t, f.service.DB.Model(&model.TeamWorkspaceBinding{}).Where("id = ?", f.run.BindingID).Update("client_instance_id", "changed").Error)
			case "mirror":
				require.NoError(t, f.service.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", f.run.InputSnapshotID).Update("digest", strings.Repeat("f", 64)).Error)
			case "source":
				require.NoError(t, f.service.DB.Model(f.ops[0]).Update("result_digest", strings.Repeat("f", 64)).Error)
				expected = "team_visual_design_source_unavailable"
			case "valid_but_replaced_source":
				var result map[string]any
				require.NoError(t, common.Unmarshal([]byte(f.ops[1].ResultJSON), &result))
				result["facts"].(map[string]any)["source"].(map[string]any)["size_bytes"] = 101
				replaced := visualDesignJSON(t, result)
				digest, err := TeamJSONDigest(replaced)
				require.NoError(t, err)
				require.NoError(t, f.service.DB.Model(f.ops[1]).Updates(map[string]any{"result_json": model.TeamDocument(replaced), "result_digest": digest}).Error)
				_, err = (TeamVisualDesignCandidateService{DB: f.service.DB}).ReadSources(t.Context(), f.f.owner, f.run.ID, f.candidate.CandidateID)
				require.NoError(t, err, "individually valid source still must match frozen challenge snapshot")
			case "head_version":
				require.NoError(t, f.service.DB.Model(&model.TeamVisualDecisionScope{}).Where("id = ?", challenge.ScopeID).Update("version", 1).Error)
			case "expired":
				f.now = f.now.Add(5 * time.Minute)
				source = f.source(raw)
				expected = "team_visual_display_expired"
			case "device_expired_after_lock":
				require.NoError(t, f.service.DB.Callback().Query().After("gorm:query").Register("advance_device_clock", func(db *gorm.DB) {
					if db.Statement.Table == "team_visual_decision_scopes" {
						f.now = f.now.Add(31 * time.Second)
					}
				}))
				t.Cleanup(func() { _ = f.service.DB.Callback().Query().Remove("advance_device_clock") })
				expected = "team_visual_display_expired"
			case "expiry_after_update":
				require.NoError(t, f.service.DB.Callback().Update().After("gorm:update").Register("advance_final_clock", func(db *gorm.DB) {
					if db.Statement.Table == "team_visual_display_challenges" {
						f.now = f.now.Add(31 * time.Second)
					}
				}))
				t.Cleanup(func() { _ = f.service.DB.Callback().Update().Remove("advance_final_clock") })
				expected = "team_visual_display_expired"
			case "storage":
				require.NoError(t, f.service.DB.Callback().Query().Before("gorm:query").Register("visual_display_storage", func(db *gorm.DB) {
					if db.Statement.Table == "team_visual_decision_scopes" {
						db.AddError(errors.New("private storage fixture"))
					}
				}))
				t.Cleanup(func() { _ = f.service.DB.Callback().Query().Remove("visual_display_storage") })
			}
			_, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, source, challenge.ChallengeID, raw)
			if change == "storage" {
				require.ErrorContains(t, err, "private storage fixture")
			} else {
				requireTeamContextError(t, err, expected)
			}
			var row model.TeamVisualDisplayChallenge
			require.NoError(t, f.service.DB.First(&row, "id = ?", challenge.ChallengeID).Error)
			require.Equal(t, "issued", row.State)
			require.Nil(t, row.DisplayReceiptID)
		})
	}
}

func TestTeamVisualConfirmationParallelReplayAndImmutableReceipt(t *testing.T) {
	f := newVisualConfirmationFixture(t)
	response, challenge := f.create(t)
	proof := f.proof(t, response, challenge)
	raw := visualDesignJSON(t, proof)
	var wg sync.WaitGroup
	results := make(chan *dto.TeamVisualDisplayReceiptResponse, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(raw), challenge.ChallengeID, raw)
			results <- result
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	replayed := 0
	for result := range results {
		if result.Replayed {
			replayed++
		}
	}
	require.Equal(t, 1, replayed)
	changed := f.proof(t, response, challenge)
	changedRaw := visualDesignJSON(t, changed)
	_, err := f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(changedRaw), challenge.ChallengeID, changedRaw)
	requireTeamContextError(t, err, "team_visual_display_conflict")
	f.request.IdempotencyKey = "second_challenge"
	second, secondChallenge := f.create(t)
	secondProof := f.proof(t, second, secondChallenge)
	secondProof.DisplayPayload.DisplayReceiptID = proof.DisplayPayload.DisplayReceiptID
	f.sign(t, &secondProof)
	secondRaw := visualDesignJSON(t, secondProof)
	_, err = f.service.RecordDisplayReceipt(t.Context(), f.f.owner, f.source(secondRaw), second.ChallengeID, secondRaw)
	requireTeamContextError(t, err, "team_visual_display_conflict")
	var row model.TeamVisualDisplayChallenge
	require.NoError(t, f.service.DB.First(&row, "id = ?", second.ChallengeID).Error)
	require.Nil(t, row.DisplayReceiptID)
	var scopeCount int64
	require.NoError(t, f.service.DB.Model(&model.TeamVisualDecisionScope{}).Count(&scopeCount).Error)
	require.Equal(t, int64(1), scopeCount)
}

func TestTeamVisualConfirmationIndependentDBConnections(t *testing.T) {
	// Existing production fixtures write authentic journal/service records.
	// Move only the already populated SQLite fixture to a D-only test file so
	// independent connection pools exercise actual DB uniqueness/locking.
	f := newVisualConfirmationFixture(t)
	path := filepath.Join(t.TempDir(), "visual-confirmation.db")
	require.NoError(t, f.service.DB.Exec("VACUUM INTO ?", path).Error)
	a, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	b, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	for _, db := range []*gorm.DB{a, b} {
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		require.NoError(t, db.Exec("PRAGMA busy_timeout=5000").Error)
		t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	}
	services := []TeamVisualConfirmationService{{DB: a, Now: f.service.Now}, {DB: b, Now: f.service.Now}}
	raw := visualDesignJSON(t, f.request)
	source := f.source(raw)
	var wg sync.WaitGroup
	results := make(chan *dto.TeamVisualDisplayChallengeResponse, 2)
	errs := make(chan error, 2)
	for _, svc := range services {
		wg.Add(1)
		go func(s TeamVisualConfirmationService) {
			defer wg.Done()
			result, err := s.CreateDisplayChallenge(t.Context(), f.f.owner, source, f.run.ID, f.candidate.CandidateID, raw)
			results <- result
			errs <- err
		}(svc)
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	id := ""
	replayed := 0
	for result := range results {
		if id == "" {
			id = result.ChallengeID
		}
		require.Equal(t, id, result.ChallengeID)
		if result.Replayed {
			replayed++
		}
	}
	require.Equal(t, 1, replayed)
}
