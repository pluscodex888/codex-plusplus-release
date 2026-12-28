package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func projectMemoryFileFixture(path, body string) dto.TeamContextFile {
	return dto.TeamContextFile{Path: path, Scope: "project", State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))}
}

func projectMemoryEnvelopeFixture() dto.TeamContextEnvelope {
	e := dto.TeamContextEnvelope{TeamID: "11", ProjectID: "project", ClientInstanceID: "client", WorkspaceID: "workspace", WorkspaceEpoch: "epoch", SessionID: "session", BranchID: "branch"}
	for _, document := range teamProjectMemoryDocuments {
		e.FileContext = append(e.FileContext, projectMemoryFileFixture(document.path, "private-body-for-"+document.kind))
	}
	return e
}

func projectMemoryReceiptFixture(t *testing.T, e dto.TeamContextEnvelope) model.TeamContextReceipt {
	t.Helper()
	body, err := common.Marshal(e)
	require.NoError(t, err)
	return model.TeamContextReceipt{ID: "memory-receipt", Digest: TeamBytesDigest(body), EnvelopeJSON: model.TeamDocument(body)}
}

func TestTeamProjectMemoryProjectionExplicitSourcesOnly(t *testing.T) {
	e := projectMemoryEnvelopeFixture()
	r := projectMemoryReceiptFixture(t, e)
	before := string(r.EnvelopeJSON)
	p := projectTeamProjectMemory(r, e)
	require.NotNil(t, p)
	require.Len(t, p.Entries, 4)
	require.Equal(t, r.ID, p.ReceiptID)
	require.Equal(t, r.Digest, p.ReceiptDigest)
	require.Equal(t, e.SessionID, p.ReceiptScope.SessionID)
	for i, entry := range p.Entries {
		require.Equal(t, e.FileContext[i].Digest, entry.SHA256)
		require.Equal(t, len(e.FileContext[i].Body), entry.Bytes)
		if i < 2 {
			require.Equal(t, "available_as_document", entry.Availability)
			require.Equal(t, "file:"+entry.Path, entry.Ref)
		} else {
			require.Equal(t, "metadata_only", entry.Availability)
			require.Equal(t, "source_scope_unverified", entry.Reason)
			require.Empty(t, entry.Ref)
		}
	}
	body, err := common.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(body), "private-body-for-")
	require.LessOrEqual(t, len(body), teamProjectMemoryIndexByteBudget)
	require.Equal(t, before, string(r.EnvelopeJSON))

	// Neither a claimed current file scope nor another session in its body
	// proves the scope/freshness of records inside the same accepted container.
	e.FileContext[2] = projectMemoryFileFixture(teamProjectMemoryDocuments[2].path, "session_id: other-thread; state: completed")
	e.FileContext[2].Scope = "current-thread-verified"
	e.FileContext[3].Scope = "live-database"
	p = projectTeamProjectMemory(r, e)
	require.Equal(t, "source_scope_unverified", p.Entries[2].Reason)
	require.Equal(t, "source_scope_unverified", p.Entries[3].Reason)

	e.FileContext = []dto.TeamContextFile{projectMemoryFileFixture("nested/项目长期记忆.md", "not selected")}
	require.Nil(t, projectTeamProjectMemory(r, e))
	e.FileContext = nil
	e.Constraints = projectMemoryEnvelopeFixture().FileContext
	require.Nil(t, projectTeamProjectMemory(r, e), "required constraints alone do not opt into optional memory projection")
}

func TestTeamProjectMemoryProjectionCoverageGaps(t *testing.T) {
	for _, c := range []struct {
		name, state, reason string
		change              func(*dto.TeamContextEnvelope)
	}{
		{"missing", "missing", "not_in_accepted_receipt", func(e *dto.TeamContextEnvelope) { e.FileContext = e.FileContext[1:] }},
		{"duplicate", "invalid", "duplicate_file_context", func(e *dto.TeamContextEnvelope) { e.FileContext = append(e.FileContext, e.FileContext[0]) }},
		{"constraint", "invalid", "constraint_path_conflict", func(e *dto.TeamContextEnvelope) { e.Constraints = []dto.TeamContextFile{e.FileContext[0]} }},
		{"unloaded", "not_loaded", "body_not_loaded", func(e *dto.TeamContextEnvelope) {
			e.FileContext[0].State, e.FileContext[0].Body, e.FileContext[0].Digest = "not_loaded", "", ""
		}},
		{"unloaded_with_body", "invalid", "invalid_file_state", func(e *dto.TeamContextEnvelope) { e.FileContext[0].State = "not_loaded" }},
		{"unknown_state", "invalid", "invalid_file_state", func(e *dto.TeamContextEnvelope) { e.FileContext[0].State = "accepted" }},
		{"wrong_digest", "invalid", "body_or_digest_invalid", func(e *dto.TeamContextEnvelope) { e.FileContext[0].Digest = strings.Repeat("a", 64) }},
		{"empty", "invalid", "body_or_digest_invalid", func(e *dto.TeamContextEnvelope) {
			e.FileContext[0] = projectMemoryFileFixture(e.FileContext[0].Path, "")
		}},
		{"utf8", "invalid", "body_or_digest_invalid", func(e *dto.TeamContextEnvelope) {
			e.FileContext[0] = projectMemoryFileFixture(e.FileContext[0].Path, string([]byte{0xff}))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := projectMemoryEnvelopeFixture()
			c.change(&e)
			p := projectTeamProjectMemory(projectMemoryReceiptFixture(t, e), e)
			require.NotNil(t, p)
			entry := p.Entries[0]
			require.Equal(t, c.state, entry.Availability)
			require.Equal(t, c.reason, entry.Reason)
			require.Empty(t, entry.Ref)
			require.Empty(t, entry.SHA256)
			require.Zero(t, entry.Bytes)
		})
	}
	e := projectMemoryEnvelopeFixture()
	e.ClientInstanceID = strings.Repeat("x", teamProjectMemoryIndexByteBudget)
	require.Nil(t, projectTeamProjectMemory(projectMemoryReceiptFixture(t, e), e), "even source metadata has a finite budget")
}

func TestTeamProjectMemoryProjectionLeavesRequiredConstraints(t *testing.T) {
	e := projectMemoryEnvelopeFixture()
	e.Constraints = []dto.TeamContextFile{e.FileContext[0]}
	other := projectMemoryFileFixture("README.md", "required ordinary file")
	e.FileContext = append(e.FileContext, other)
	r := projectMemoryReceiptFixture(t, e)
	view := map[string]any{"context": e}
	applyTeamProjectMemoryPlannerProjection(view, r, e)
	delivery := view["context"].(dto.TeamContextEnvelope)
	require.Equal(t, e.Constraints, delivery.Constraints)
	require.Equal(t, []dto.TeamContextFile{other}, delivery.FileContext)
	require.Len(t, e.FileContext, 5, "projection must not mutate receipt backing slices")
	p := view["project_memory_index"].(*teamProjectMemoryIndex)
	require.Equal(t, "constraint_path_conflict", p.Entries[0].Reason)
	require.Empty(t, p.Entries[0].Ref)

	empty := dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{other}}
	view = map[string]any{"context": empty}
	before, err := common.Marshal(view)
	require.NoError(t, err)
	applyTeamProjectMemoryPlannerProjection(view, model.TeamContextReceipt{}, empty)
	after, err := common.Marshal(view)
	require.NoError(t, err)
	require.Equal(t, before, after, "no selected memory keeps the prior shape")
}

func TestTeamProjectMemoryProjectionFrozenPolicyRejectsFalseScope(t *testing.T) {
	e := projectMemoryEnvelopeFixture()
	r := projectMemoryReceiptFixture(t, e)
	index := projectTeamProjectMemory(r, e)
	base := teamPatrolCompleteInput{ProjectID: e.ProjectID, SessionID: e.SessionID, WorkspaceEpoch: e.WorkspaceEpoch, ProjectMemoryPolicy: teamProjectMemoryIndexPolicy,
		Original: teamPatrolContextSource{ReceiptID: r.ID, Digest: r.Digest, ProjectMemoryIndex: index},
		Current:  teamPatrolContextSource{ReceiptID: r.ID, Digest: r.Digest, ProjectMemoryIndex: index}}
	raw, err := common.Marshal(base)
	require.NoError(t, err)
	instruction, err := teamProjectMemoryPatrolInstruction(base)
	require.NoError(t, err)
	require.Equal(t, teamProjectMemoryIndexInstruction, instruction)
	for _, c := range []struct {
		name   string
		change func(*teamPatrolCompleteInput)
	}{
		{"unknown_policy", func(p *teamPatrolCompleteInput) { p.ProjectMemoryPolicy = "team-project-memory-index/unknown" }},
		{"missing_policy", func(p *teamPatrolCompleteInput) { p.ProjectMemoryPolicy = "" }},
		{"policy_without_index", func(p *teamPatrolCompleteInput) {
			p.Original.ProjectMemoryIndex, p.Current.ProjectMemoryIndex = nil, nil
		}},
		{"foreign_receipt", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptID = "other" }},
		{"foreign_receipt_digest", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptDigest = strings.Repeat("a", 64) }},
		{"foreign_project", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptScope.ProjectID = "other" }},
		{"foreign_session", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptScope.SessionID = "other" }},
		{"foreign_current_epoch", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptScope.WorkspaceEpoch = "other" }},
		{"foreign_workspace", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptScope.WorkspaceID = "other" }},
		{"empty_client", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.ReceiptScope.ClientInstanceID = "" }},
		{"missing_entry", func(p *teamPatrolCompleteInput) {
			p.Current.ProjectMemoryIndex.Entries = p.Current.ProjectMemoryIndex.Entries[:3]
		}},
		{"unknown_availability", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.Entries[0].Availability = "verified" }},
		{"unknown_reason", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.Entries[0].Reason = "approved_by_model" }},
		{"missing_digest", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.Entries[0].SHA256 = "" }},
		{"missing_ref", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.Entries[0].Ref = "" }},
		{"zero_bytes", func(p *teamPatrolCompleteInput) { p.Current.ProjectMemoryIndex.Entries[0].Bytes = 0 }},
		{"thread_promoted", func(p *teamPatrolCompleteInput) {
			p.Current.ProjectMemoryIndex.Entries[2].Availability = "available_as_document"
		}},
		{"state_ref", func(p *teamPatrolCompleteInput) {
			p.Current.ProjectMemoryIndex.Entries[3].Ref = "file:项目任务状态.md"
		}},
		{"missing_with_digest", func(p *teamPatrolCompleteInput) {
			p.Current.ProjectMemoryIndex.Entries[0].Availability, p.Current.ProjectMemoryIndex.Entries[0].Reason = "missing", "not_in_accepted_receipt"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var changed teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict(raw, &changed))
			c.change(&changed)
			_, err := teamProjectMemoryPatrolInstruction(changed)
			requireTeamContextError(t, err, "team_project_memory_policy_invalid")
		})
	}
	var historicalEpoch teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict(raw, &historicalEpoch))
	historicalEpoch.Original.ProjectMemoryIndex.ReceiptScope.WorkspaceEpoch = "old-epoch"
	_, err = teamProjectMemoryPatrolInstruction(historicalEpoch)
	require.NoError(t, err, "original epoch is historical, not silently rebound to current")
	instruction, err = teamProjectMemoryPatrolInstruction(teamPatrolCompleteInput{})
	require.NoError(t, err)
	require.Empty(t, instruction)
}

func projectMemoryPlannerFixture(t *testing.T, padding int, selected bool) (TeamPlannerService, TeamRunService, TeamContextService, TeamOwner, *model.TeamPlannerAttempt) {
	t.Helper()
	runs, contexts, owner, _, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) {
		e.FileContext = []dto.TeamContextFile{projectMemoryFileFixture("README.md", "ordinary-file-"+strings.Repeat("x", padding))}
		if selected {
			e.FileContext = append(e.FileContext, projectMemoryEnvelopeFixture().FileContext...)
		}
	})
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	run, _ := startTeamRun(t, runs, owner, receipt)
	s := TeamPlannerService{DB: runs.DB, now: func() time.Time { return time.Unix(1792880000, 0) }}
	attempt, _, err := s.Prepare(t.Context(), owner, run.RunID, "memory-planner")
	require.NoError(t, err)
	return s, runs, contexts, owner, attempt
}

func projectMemoryPlannerView(t *testing.T, body []byte) (map[string]json.RawMessage, map[string]json.RawMessage) {
	t.Helper()
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(body, &request))
	var input []struct {
		Content string `json:"content"`
	}
	require.NoError(t, common.Unmarshal(request["input"], &input))
	require.Len(t, input, 1)
	var view map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(input[0].Content), &view))
	return request, view
}

// Recreate the pre-M0 request representation from an isolated fixture; it is
// used as a stored historical request, not a mutation of production evidence.
func projectMemoryPlannerWithoutIndex(t *testing.T, raw []byte, original *dto.TeamContextEnvelope) []byte {
	t.Helper()
	request, view := projectMemoryPlannerView(t, raw)
	delete(view, "project_memory_index")
	delete(view, "project_memory_policy")
	delete(view, "context_delivery_projection")
	if original != nil {
		view["context"] = encodeTeamContext(t, *original)
	}
	var instructions string
	require.NoError(t, common.Unmarshal(request["instructions"], &instructions))
	instructions = strings.TrimSuffix(instructions, "\n"+teamProjectMemoryIndexInstruction)
	var err error
	request["instructions"], err = common.Marshal(instructions)
	require.NoError(t, err)
	viewBody, err := common.Marshal(view)
	require.NoError(t, err)
	request["input"], err = common.Marshal([]map[string]any{{"role": "user", "content": string(viewBody)}})
	require.NoError(t, err)
	body, err := common.Marshal(request)
	require.NoError(t, err)
	return body
}

func TestTeamProjectMemoryPlannerActualDeliveryAndFrozenReplay(t *testing.T) {
	for _, selected := range []bool{false, true} {
		t.Run(map[bool]string{false: "no_memory", true: "explicit_memory"}[selected], func(t *testing.T) {
			s, runs, contexts, owner, attempt := projectMemoryPlannerFixture(t, 0, selected)
			request, view := projectMemoryPlannerView(t, []byte(attempt.RequestJSON))
			var e dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal(view["context"], &e))
			require.Len(t, e.FileContext, 1)
			require.Equal(t, "ordinary-file-", e.FileContext[0].Body)
			require.NotContains(t, string(attempt.RequestJSON), "private-body-for-")
			if selected {
				var index teamProjectMemoryIndex
				require.NoError(t, common.DecodeJsonStrict(view["project_memory_index"], &index))
				require.Len(t, index.Entries, 4)
				require.Equal(t, attempt.InputSnapshotID, index.ReceiptID)
				require.Contains(t, string(request["instructions"]), teamProjectMemoryIndexPolicy)
			} else {
				require.NotContains(t, view, "project_memory_index")
				require.NotContains(t, view, "project_memory_policy")
				require.NotContains(t, view, "context_delivery_projection")
				require.NotContains(t, string(request["instructions"]), teamProjectMemoryIndexPolicy)
			}
			receipt, err := contexts.Read(t.Context(), owner, attempt.InputSnapshotID)
			require.NoError(t, err)
			var original dto.TeamContextEnvelope
			require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &original))
			require.NoError(t, verifyTeamContextMirror(*receipt))
			if selected {
				require.Len(t, original.FileContext, 5)
				require.Contains(t, string(receipt.EnvelopeJSON), "private-body-for-thread_context")
			}
			again, step, err := s.Prepare(t.Context(), owner, attempt.RunID, attempt.IdempotencyKey)
			require.NoError(t, err)
			require.Equal(t, attempt.RequestJSON, again.RequestJSON)
			require.Equal(t, attempt.RequestDigest, again.RequestDigest)
			require.Equal(t, attempt.RequestJSON, step.RequestJSON)
			_, _, err = s.Prepare(t.Context(), TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, attempt.RunID, attempt.IdempotencyKey)
			require.Error(t, err)
			run, err := runs.Read(t.Context(), owner, attempt.RunID)
			require.NoError(t, err)
			require.Zero(t, run.StartedModelSteps)
			require.Zero(t, run.ReservedQuota)
			var operations int64
			require.NoError(t, runs.DB.Model(&model.TeamToolOperation{}).Count(&operations).Error)
			require.Zero(t, operations)

			if selected {
				legacy := projectMemoryPlannerWithoutIndex(t, []byte(attempt.RequestJSON), &original)
				digest, err := TeamJSONDigest(legacy)
				require.NoError(t, err)
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(legacy), "request_digest": digest}).Error)
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(legacy), "request_digest": digest}).Error)
				again, step, err = s.Prepare(t.Context(), owner, attempt.RunID, attempt.IdempotencyKey)
				require.NoError(t, err)
				require.Equal(t, string(legacy), string(again.RequestJSON), "historical frozen full-body request is not reconstructed under M0")
				require.Equal(t, digest, again.RequestDigest)
				require.Equal(t, again.RequestJSON, step.RequestJSON)
			}
		})
	}
}

func TestTeamProjectMemoryPlannerFinalRequestBudget(t *testing.T) {
	_, _, _, _, small := projectMemoryPlannerFixture(t, 0, true)
	baseline := projectMemoryPlannerWithoutIndex(t, []byte(small.RequestJSON), nil)
	// The request serializes the view as a JSON string. Leave room for the
	// required request only, not for optional metadata or its instruction.
	padding := dto.TeamContextByteBudget - len(baseline) - 64
	require.Positive(t, padding)
	_, _, _, _, large := projectMemoryPlannerFixture(t, padding, true)
	require.LessOrEqual(t, len(large.RequestJSON), dto.TeamContextByteBudget)
	require.Greater(t, len(large.RequestJSON), dto.TeamContextByteBudget-256)
	request, view := projectMemoryPlannerView(t, []byte(large.RequestJSON))
	require.NotContains(t, view, "project_memory_index")
	require.NotContains(t, view, "project_memory_policy")
	require.NotContains(t, string(request["instructions"]), teamProjectMemoryIndexPolicy)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal(view["context"], &e))
	require.Len(t, e.FileContext, 1)
	require.Equal(t, padding+len("ordinary-file-"), len(e.FileContext[0].Body), "required file is never truncated to accommodate an index")
}

func TestTeamProjectMemoryPatrolBudgetComposesWithRegressionLedger(t *testing.T) {
	for _, spare := range []int{2000, 1} {
		input := teamPatrolCompleteInput{Schema: teamPatrolInputV2, ReportID: "budget-report"}
		baseline, err := common.Marshal(input)
		require.NoError(t, err)
		input.AuditJSON = strings.Repeat("x", dto.TeamContextByteBudget-len(baseline)-spare)
		baseline, err = common.Marshal(input)
		require.NoError(t, err)
		e := projectMemoryEnvelopeFixture()
		index := projectTeamProjectMemory(projectMemoryReceiptFixture(t, e), e)
		input.Original.ProjectMemoryIndex, input.Current.ProjectMemoryIndex = index, index
		input.ProjectMemoryPolicy = teamProjectMemoryIndexPolicy
		ledger := projectTeamRegressionLedger(dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{regressionLedgerFixture(strings.Repeat("ledger-evidence\n", 1000))}})
		input.Original.RegressionLedger, input.Current.RegressionLedger = ledger, ledger
		input.RegressionReviewPolicy = teamRegressionReviewPolicyVersion
		body, err := marshalTeamProjectMemoryPatrolInput(&input)
		require.NoError(t, err)
		require.LessOrEqual(t, len(body), dto.TeamContextByteBudget)
		require.Empty(t, input.ProjectMemoryPolicy)
		require.Nil(t, input.Original.ProjectMemoryIndex)
		require.Nil(t, input.Current.ProjectMemoryIndex)
		if spare == 1 {
			require.Equal(t, baseline, body, "both optional metadata layers yield to the unchanged required payload")
		} else {
			require.NotNil(t, input.Current.RegressionLedger)
			require.Equal(t, "context_byte_budget", input.Current.RegressionLedger.Reason)
			require.Nil(t, input.Current.RegressionLedger.File)
		}
	}
}

func projectMemoryPatrolBundleFixture(t *testing.T, padding int) (TeamRunService, TeamContextService, TeamOwner, *model.TeamRun, model.TeamGoalPatrolReport, *TeamRoleBundle) {
	t.Helper()
	s, contexts, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
		e.FileContext = append(e.FileContext, projectMemoryEnvelopeFixture().FileContext...)
	})
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND task_key = ?", run.ID, "code").Update("result_json", "memory-consumer-budget-marker:"+strings.Repeat("x", padding)).Error)
	_, err := s.PatrolTeamGoals(t.Context(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	require.Equal(t, teamPatrolExecutionContractPending, report.ExpertQueueState)
	_, err = s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	bundle, err := s.PrepareRoleBundleFromPlan(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, "memory-budget-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	return s, contexts, owner, run, report, bundle
}

func projectMemoryBundleSizeFixture(t *testing.T, source *TeamRoleBundle, input teamPatrolCompleteInput, memory bool) []byte {
	t.Helper()
	raw, err := common.Marshal(source)
	require.NoError(t, err)
	var bundle TeamRoleBundle
	require.NoError(t, common.Unmarshal(raw, &bundle))
	bundle.Digest = "" // BuildRoleBundle checks size before computing its digest.
	responsibilities := []string{}
	for _, instruction := range bundle.Contract.Responsibilities {
		if instruction != teamProjectMemoryIndexInstruction {
			responsibilities = append(responsibilities, instruction)
		}
	}
	if memory {
		responsibilities = append(responsibilities, teamProjectMemoryIndexInstruction)
	} else {
		input.Original.ProjectMemoryIndex, input.Current.ProjectMemoryIndex, input.ProjectMemoryPolicy = nil, nil, ""
	}
	bundle.Contract.Responsibilities = responsibilities
	body, err := common.Marshal(input)
	require.NoError(t, err)
	for i := range bundle.Inputs {
		if bundle.Inputs[i].Key == "escalation_evidence" {
			bundle.Inputs[i].Body, bundle.Inputs[i].Digest, bundle.Inputs[i].Version = string(body), TeamBytesDigest(body), TeamBytesDigest(body)
		}
	}
	raw, err = common.Marshal(bundle)
	require.NoError(t, err)
	return raw
}

func TestTeamProjectMemoryPatrolConsumerEnvelopeBudgetActualBundle(t *testing.T) {
	_, _, _, _, smallReport, smallBundle := projectMemoryPatrolBundleFixture(t, 0)
	var smallInput teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(smallReport.ExpertInputJSON), &smallInput))
	require.Equal(t, teamProjectMemoryIndexPolicy, smallInput.ProjectMemoryPolicy)
	legacy := projectMemoryBundleSizeFixture(t, smallBundle, smallInput, false)
	occurrences := strings.Count(string(legacy), "memory-consumer-budget-marker:")
	require.Positive(t, occurrences, "measure the actual number of task/requirement result projections")
	padding := (dto.TeamContextByteBudget - len(legacy) - 2048) / occurrences
	s, contexts, owner, run, report, bundle := projectMemoryPatrolBundleFixture(t, padding)
	var input teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
	require.Empty(t, input.ProjectMemoryPolicy, "omit optional metadata before the report is frozen")
	require.Nil(t, input.Current.ProjectMemoryIndex)
	require.NotContains(t, bundle.Contract.Responsibilities, teamProjectMemoryIndexInstruction)
	actual, err := common.Marshal(bundle)
	require.NoError(t, err)
	require.LessOrEqual(t, len(actual), dto.TeamContextByteBudget)
	require.Greater(t, len(actual), dto.TeamContextByteBudget-4096)
	current, err := contexts.Read(t.Context(), owner, report.InputSnapshotID)
	require.NoError(t, err)
	require.LessOrEqual(t, len(report.ExpertInputJSON)+len(current.EnvelopeJSON)+len(report.ExpertTaskSpecJSON)+8192, dto.TeamContextByteBudget, "retain the existing flow consumer's independent capacity check")

	// Reconstruct only the optional addition as a counterfactual byte count;
	// never save it over the real frozen report or attempt another execution.
	for _, source := range []*teamPatrolContextSource{&input.Original, &input.Current} {
		receipt, err := contexts.Read(t.Context(), owner, source.ReceiptID)
		require.NoError(t, err)
		var e dto.TeamContextEnvelope
		require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &e))
		source.ProjectMemoryIndex = projectTeamProjectMemory(*receipt, e)
	}
	input.ProjectMemoryPolicy = teamProjectMemoryIndexPolicy
	require.Greater(t, len(projectMemoryBundleSizeFixture(t, bundle, input, true)), dto.TeamContextByteBudget, "without the pre-freeze reserve, optional M0 evidence would invalidate this previously legal bundle")
	stored, err := s.ReadRoleBundle(t.Context(), owner, run.ID, report.ExpertScheduledTaskID)
	require.NoError(t, err)
	replayed, err := s.FreezeRoleBundle(t.Context(), owner, refreezeLifetimeInput(stored))
	require.NoError(t, err)
	require.Equal(t, bundle.Digest, replayed.Digest)
}
