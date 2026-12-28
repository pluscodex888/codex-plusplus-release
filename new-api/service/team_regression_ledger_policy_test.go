package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func regressionLedgerFixture(body string) dto.TeamContextFile {
	return dto.TeamContextFile{Path: teamRegressionLedgerPath, Scope: "project", State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))}
}

func TestTeamRegressionLedgerProjection(t *testing.T) {
	valid := regressionLedgerFixture("# 团队AI测试\nP2-03.W02 K01 首败；原件 ref-1\n")
	for _, c := range []struct {
		name, state, reason string
		change              func(*dto.TeamContextEnvelope)
	}{
		{"loaded", "loaded", "", func(e *dto.TeamContextEnvelope) {}},
		{"missing", "missing", "not_in_accepted_receipt", func(e *dto.TeamContextEnvelope) { e.FileContext = nil }},
		{"duplicate", "invalid", "ambiguous_in_accepted_receipt", func(e *dto.TeamContextEnvelope) { e.Constraints = append(e.Constraints, valid) }},
		{"unloaded", "missing", "body_not_loaded", func(e *dto.TeamContextEnvelope) {
			e.FileContext[0] = dto.TeamContextFile{Path: teamRegressionLedgerPath, State: "not_loaded"}
		}},
		{"hash", "invalid", "body_or_digest_invalid", func(e *dto.TeamContextEnvelope) { e.FileContext[0].Digest = strings.Repeat("a", 64) }},
		{"utf8", "invalid", "body_or_digest_invalid", func(e *dto.TeamContextEnvelope) {
			e.FileContext[0].Body = string([]byte{0xff})
			e.FileContext[0].Digest = TeamBytesDigest([]byte{0xff})
		}},
		{"scope", "invalid", "project_scope_required", func(e *dto.TeamContextEnvelope) { e.FileContext[0].Scope = "foreign" }},
		{"nested_not_root", "missing", "not_in_accepted_receipt", func(e *dto.TeamContextEnvelope) { e.FileContext[0].Path = "another/" + teamRegressionLedgerPath }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{valid}}
			c.change(&e)
			p := projectTeamRegressionLedger(e)
			require.Equal(t, c.state, p.State)
			require.Equal(t, c.reason, p.Reason)
			if p.State == "loaded" {
				require.Equal(t, &valid, p.File)
			} else {
				require.Nil(t, p.File, "unverified body must not be presented as ledger evidence")
			}
		})
	}
}

func TestTeamRegressionLedgerActualPatrolConstruction(t *testing.T) {
	for _, kind := range []string{"loaded", "missing", "duplicate", "unloaded"} {
		t.Run(kind, func(t *testing.T) {
			file := regressionLedgerFixture("P2-03.W02 K01 failed; K02 blocked, not a second failure")
			s, _, _, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
				if kind != "missing" {
					if kind == "unloaded" {
						file.State, file.Body, file.Digest = "not_loaded", "", ""
					}
					e.FileContext = append(e.FileContext, file)
					if kind == "duplicate" {
						e.Constraints = append(e.Constraints, file)
					}
				}
			})
			_, err := s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			require.Equal(t, teamPatrolExecutionContractPending, report.ExpertQueueState, "ledger gap is not a new whole-patrol admission gate")
			var input teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
			require.Equal(t, teamRegressionReviewPolicyVersion, input.RegressionReviewPolicy)
			want := map[string]string{"loaded": "loaded", "missing": "missing", "duplicate": "invalid", "unloaded": "missing"}[kind]
			require.Equal(t, want, input.Current.RegressionLedger.State)
			require.Equal(t, want, input.Original.RegressionLedger.State)
			require.Len(t, input.Current.Documents, 2, "existing design projection remains unchanged")
			frozen := string(report.ExpertInputJSON)
			_, err = s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
			require.Equal(t, frozen, string(report.ExpertInputJSON), "re-observation does not refresh or rewrite the frozen report")
			for _, row := range []any{&model.TeamModelStep{}, &model.TeamRoleRelayAttempt{}, &model.TeamExpertEscalation{}} {
				var count int64
				require.NoError(t, s.DB.Model(row).Count(&count).Error)
				require.Zero(t, count)
			}
		})
	}
}

func TestTeamRegressionLedgerOriginalAndCurrentRemainSeparate(t *testing.T) {
	s, c, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
		e.FileContext = append(e.FileContext, regressionLedgerFixture("original round failed"))
	})
	receipt, err := c.Read(t.Context(), owner, run.InputSnapshotID)
	require.NoError(t, err)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &e))
	e.FileContext = e.FileContext[:len(e.FileContext)-1]
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey, e.ClientTurnID = receipt.ID, receipt.Digest, "ledger-amendment", "turn2"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.ID}
	current, err := c.Submit(t.Context(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	_, err = s.Start(t.Context(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: current.SnapshotID, ClientTurnID: "turn2", IdempotencyKey: "ledger-amendment", Input: []byte(`"continue without current ledger"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	_, err = s.PatrolTeamGoals(t.Context(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	var input teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
	require.NotEqual(t, input.Original.ReceiptID, input.Current.ReceiptID)
	require.Equal(t, "original round failed", input.Original.RegressionLedger.File.Body)
	require.Equal(t, "missing", input.Current.RegressionLedger.State)
	require.Nil(t, input.Current.RegressionLedger.File, "old ledger must not fill a current missing input")
}

func TestTeamRegressionLedgerOptionalBudgetDoesNotBlockRequiredPatrol(t *testing.T) {
	for _, spare := range []int{1500, 1} {
		input := teamPatrolCompleteInput{Schema: teamPatrolInputV2, ReportID: "budget-report", AuditJSON: ""}
		baseline, err := common.Marshal(input)
		require.NoError(t, err)
		input.AuditJSON = strings.Repeat("x", dto.TeamContextByteBudget-len(baseline)-spare)
		baseline, err = common.Marshal(input)
		require.NoError(t, err)
		require.LessOrEqual(t, len(baseline), dto.TeamContextByteBudget)
		file := regressionLedgerFixture(strings.Repeat("ledger evidence\n", 200))
		input.Original.RegressionLedger = projectTeamRegressionLedger(dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{file}})
		input.Current.RegressionLedger = projectTeamRegressionLedger(dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{file}})
		input.RegressionReviewPolicy = teamRegressionReviewPolicyVersion
		body, err := marshalTeamPatrolRegressionInput(&input)
		require.NoError(t, err)
		require.LessOrEqual(t, len(body), dto.TeamContextByteBudget)
		if spare > 1 {
			require.NotNil(t, input.Current.RegressionLedger)
			require.Equal(t, "missing", input.Current.RegressionLedger.State)
			require.Equal(t, "context_byte_budget", input.Current.RegressionLedger.Reason)
			require.Equal(t, file.Digest, input.Current.RegressionLedger.SHA256)
			require.Equal(t, len(file.Body), input.Current.RegressionLedger.Bytes)
			require.Nil(t, input.Current.RegressionLedger.File)
		} else {
			require.Equal(t, baseline, body, "even optional-gap metadata cannot invalidate formerly legal required input")
			require.Nil(t, input.Current.RegressionLedger)
		}
	}
}

func TestTeamRegressionLedgerActualPatrolBudgetKeepsOtherEvidence(t *testing.T) {
	file := regressionLedgerFixture(strings.Repeat("ledger-evidence\n", 50000))
	s, _, _, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) { e.FileContext = append(e.FileContext, file) })
	// The required result already fits the prior contract. Optional original
	// and current ledger bodies together would exceed the full input budget.
	// Existing task and requirement evidence each carry this same result, so
	// keep their combined required payload under four MiB before adding ledgers.
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND task_key = ?", run.ID, "code").Update("result_json", strings.Repeat("x", 1500<<10)).Error)
	_, err := s.PatrolTeamGoals(t.Context(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	require.Equal(t, teamPatrolExecutionContractPending, report.ExpertQueueState)
	var input teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
	require.Equal(t, "missing", input.Current.RegressionLedger.State)
	require.Equal(t, "context_byte_budget", input.Current.RegressionLedger.Reason)
	require.Equal(t, file.Digest, input.Current.RegressionLedger.SHA256)
	require.Len(t, input.Current.Documents, 2)
	require.NotEmpty(t, input.Requirements)
}

func TestTeamRegressionLedgerActualExpertBundleAndHistoricalInput(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "new_policy", true: "historical_input"}[legacy], func(t *testing.T) {
			s, _, owner, run := newPatrolProducerFixture(t, nil)
			_, err := s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			if legacy {
				var input teamPatrolCompleteInput
				require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
				input.RegressionReviewPolicy = ""
				input.Original.RegressionLedger, input.Current.RegressionLedger = nil, nil
				raw, err := common.Marshal(input)
				require.NoError(t, err)
				report.ExpertInputJSON, report.ExpertInputDigest = model.TeamDocument(raw), TeamBytesDigest(raw)
				require.NoError(t, s.DB.Save(&report).Error)
			}
			original := string(report.ExpertInputJSON)
			_, err = s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
			require.NoError(t, err)
			bundle, err := s.PrepareRoleBundleFromPlan(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, "regression-policy-quote", time.Now().Unix()+600)
			require.NoError(t, err)
			if legacy {
				require.Empty(t, bundle.Contract.ProgressPolicyVersion)
				require.NotContains(t, bundle.Contract.Responsibilities, teamRegressionReviewInstruction)
			} else {
				require.Equal(t, teamRegressionReviewPolicyVersion, bundle.Contract.ProgressPolicyVersion)
				require.Contains(t, bundle.Contract.Responsibilities, teamRegressionReviewInstruction)
			}
			require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
			require.Equal(t, original, string(report.ExpertInputJSON))
		})
	}
}

func TestTeamAssistantRegressionPolicyPreservesPersistedV1Bundle(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	p, err := f.s.ReadRoleBundle(t.Context(), f.owner, f.run.ID, f.source.ID)
	require.NoError(t, err)
	// Persist the exact pre-addition policy shape as a historical fixture. This
	// is an isolated test DB, not a rewrite or replay of a user's saved task.
	p.Bundle.Contract.ProgressPolicyVersion = teamAssistantLinearProgressPolicyV1
	p.Bundle.Contract.ProgressRules = append([]string(nil), teamAssistantLinearProgressRules[:6]...)
	p.Bundle.Digest = ""
	raw, err := common.Marshal(p.Bundle)
	require.NoError(t, err)
	p.Bundle.Digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	raw, err = common.Marshal(p.Bundle)
	require.NoError(t, err)
	p.Record.Content, p.Record.Digest = model.TeamDocument(raw), p.Bundle.Digest
	require.NoError(t, f.s.DB.Save(&p.Record).Error)
	p, err = f.s.ReadRoleBundle(t.Context(), f.owner, f.run.ID, f.source.ID)
	require.NoError(t, err)
	replayed, err := f.s.FreezeRoleBundle(t.Context(), f.owner, refreezeLifetimeInput(p))
	require.NoError(t, err)
	after, err := common.Marshal(replayed)
	require.NoError(t, err)
	require.Equal(t, raw, after)
	require.Equal(t, p.Record.Digest, replayed.Digest)
	instruction, err := teamAssistantFrozenProgressInstruction(replayed.Contract)
	require.NoError(t, err)
	require.Equal(t, teamAssistantLinearProgressInstructionV1, instruction)
	require.NotContains(t, instruction, teamRegressionLedgerPath)
	input := refreezeLifetimeInput(p)
	input.Deadline++
	_, err = f.s.FreezeRoleBundle(t.Context(), f.owner, input)
	require.Error(t, err, "policy compatibility cannot bypass changed actual task inputs")
	for _, contract := range []TeamRoleContract{
		{ProgressPolicyVersion: "assistant-linear-progress/unknown"},
		{ProgressPolicyVersion: teamAssistantLinearProgressPolicyV1, ProgressRules: []string{"invented permission"}},
	} {
		_, err := teamAssistantFrozenProgressInstruction(contract)
		require.Error(t, err)
	}
}
