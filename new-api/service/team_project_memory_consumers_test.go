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

func projectMemoryConsumerFile(path, body string) dto.TeamContextFile {
	return dto.TeamContextFile{Path: path, Scope: "project", State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))}
}

func TestTeamProjectMemoryPatrolConstructionSeparatesReceiptSources(t *testing.T) {
	for _, currentHasMemory := range []bool{true, false} {
		t.Run(map[bool]string{true: "changed_current", false: "current_absent"}[currentHasMemory], func(t *testing.T) {
			originalLong := projectMemoryConsumerFile("项目长期记忆.md", "original-long-private-body-marker")
			decision := projectMemoryConsumerFile("项目决策记忆.md", "original-decision-private-body-marker")
			thread := projectMemoryConsumerFile("项目线程上下文.md", "other-thread-secret-do-not-promote")
			state := projectMemoryConsumerFile("项目任务状态.md", "old-run-completed-is-not-current-task-state")
			constraint := projectMemoryConsumerFile("CONSTRAINTS.md", "required constraint must remain complete")
			s, contexts, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
				e.FileContext = append(e.FileContext, originalLong, decision, thread, state)
				e.Constraints = append(e.Constraints, constraint)
			})
			previous, err := contexts.Read(t.Context(), owner, run.InputSnapshotID)
			require.NoError(t, err)
			previousBytes, previousDigest := string(previous.EnvelopeJSON), previous.Digest
			var e dto.TeamContextEnvelope
			require.NoError(t, common.DecodeJsonStrict([]byte(previous.EnvelopeJSON), &e))
			files := make([]dto.TeamContextFile, 0, len(e.FileContext))
			for _, file := range e.FileContext {
				if !isTeamProjectMemoryPath(file.Path) {
					files = append(files, file)
				}
			}
			currentLong := projectMemoryConsumerFile(originalLong.Path, "current-long-private-body-marker")
			if currentHasMemory {
				files = append(files, currentLong)
			}
			e.FileContext = files
			e.BaseContextReceiptID, e.BaseDigest = previous.ID, previous.Digest
			e.IdempotencyKey, e.ClientTurnID = "memory-consumer-amendment", "turn2"
			e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: previous.ID}
			current, err := contexts.Submit(t.Context(), owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			_, err = s.Start(t.Context(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: current.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: e.IdempotencyKey, Input: []byte(`"continue under current source"`), MaxModelSteps: 8, MaxCostQuota: 10000})
			require.NoError(t, err)
			_, err = s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			require.Equal(t, teamPatrolExecutionContractPending, report.ExpertQueueState)
			var input teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
			require.Equal(t, teamProjectMemoryIndexPolicy, input.ProjectMemoryPolicy)
			require.NotEqual(t, input.Original.ReceiptID, input.Current.ReceiptID)
			original := input.Original.ProjectMemoryIndex
			require.NotNil(t, original)
			require.Equal(t, input.Original.ReceiptID, original.ReceiptID)
			require.Equal(t, input.Original.Digest, original.ReceiptDigest)
			require.Len(t, original.Entries, 4)
			require.Equal(t, originalLong.Digest, original.Entries[0].SHA256)
			require.Equal(t, decision.Digest, original.Entries[1].SHA256)
			for _, entry := range original.Entries[2:] {
				require.Equal(t, "metadata_only", entry.Availability)
				require.Equal(t, "source_scope_unverified", entry.Reason)
				require.Empty(t, entry.Ref)
			}
			if currentHasMemory {
				index := input.Current.ProjectMemoryIndex
				require.NotNil(t, index)
				require.Equal(t, current.SnapshotID, index.ReceiptID)
				require.Equal(t, current.Digest, index.ReceiptDigest)
				require.Equal(t, currentLong.Digest, index.Entries[0].SHA256)
				require.NotEqual(t, original.Entries[0].SHA256, index.Entries[0].SHA256)
				for _, entry := range index.Entries[1:] {
					require.Equal(t, "missing", entry.Availability)
					require.Empty(t, entry.SHA256, "historical memory cannot fill current missing evidence")
				}
			} else {
				require.Nil(t, input.Current.ProjectMemoryIndex, "no implicit copy from the original receipt")
			}
			for _, source := range []teamPatrolContextSource{input.Original, input.Current} {
				require.Equal(t, []dto.TeamContextFile{constraint}, source.Constraints)
				require.Len(t, source.Documents, 2, "required business and technical design stay complete")
			}
			for _, file := range []dto.TeamContextFile{originalLong, decision, thread, state, currentLong} {
				require.NotContains(t, string(report.ExpertInputJSON), file.Body, "indexed optional bodies must not become expert facts")
			}
			guidance, err := teamProjectMemoryPatrolInstruction(input)
			require.NoError(t, err)
			require.Equal(t, teamProjectMemoryIndexInstruction, guidance)
			frozen, frozenDigest := string(report.ExpertInputJSON), report.ExpertInputDigest
			_, err = s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
			require.Equal(t, frozen, string(report.ExpertInputJSON))
			require.Equal(t, frozenDigest, report.ExpertInputDigest)
			after, err := contexts.Read(t.Context(), owner, previous.ID)
			require.NoError(t, err)
			require.Equal(t, previousBytes, string(after.EnvelopeJSON))
			require.Equal(t, previousDigest, after.Digest)
			for _, row := range []any{&model.TeamModelStep{}, &model.TeamRoleRelayAttempt{}, &model.TeamExpertEscalation{}} {
				var count int64
				require.NoError(t, s.DB.Model(row).Count(&count).Error)
				require.Zero(t, count, "constructing or reobserving an index must not execute paid work")
			}
		})
	}
}

func TestTeamProjectMemoryFrozenExpertConsumerPolicy(t *testing.T) {
	for _, kind := range []string{"known", "historical_without_memory", "unknown_policy", "receipt_mismatch", "thread_promoted"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
				e.FileContext = append(e.FileContext, projectMemoryConsumerFile("项目长期记忆.md", "frozen long-term body"), projectMemoryConsumerFile("项目线程上下文.md", "unverified thread body"))
			})
			_, err := s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			var input teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
			switch kind {
			case "historical_without_memory":
				input.ProjectMemoryPolicy = ""
				input.Original.ProjectMemoryIndex, input.Current.ProjectMemoryIndex = nil, nil
			case "unknown_policy":
				input.ProjectMemoryPolicy = "team-project-memory-index/unknown"
			case "receipt_mismatch":
				input.Current.ProjectMemoryIndex.ReceiptDigest = strings.Repeat("a", 64)
			case "thread_promoted":
				entry := &input.Current.ProjectMemoryIndex.Entries[2]
				entry.Availability, entry.Reason, entry.Ref = "available_as_document", "explicit_binding_required", "file:"+entry.Path
			}
			// These are isolated database fixtures, never a rewrite of a live
			// report. A valid outer digest cannot legitimize an unknown policy.
			raw, err := common.Marshal(input)
			require.NoError(t, err)
			report.ExpertInputJSON, report.ExpertInputDigest = model.TeamDocument(raw), TeamBytesDigest(raw)
			require.NoError(t, s.DB.Save(&report).Error)
			_, err = s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
			require.NoError(t, err)
			bundle, err := s.PrepareRoleBundleFromPlan(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, "memory-consumer-quote", time.Now().Unix()+600)
			if kind != "known" && kind != "historical_without_memory" {
				requireTeamContextError(t, err, "team_project_memory_policy_invalid")
				return
			}
			require.NoError(t, err)
			require.Equal(t, teamRegressionReviewPolicyVersion, bundle.Contract.ProgressPolicyVersion, "independent memory guidance must not replace existing frozen progress policy")
			if kind == "known" {
				require.Contains(t, bundle.Contract.Responsibilities, teamProjectMemoryIndexInstruction)
			} else {
				require.NotContains(t, bundle.Contract.Responsibilities, teamProjectMemoryIndexInstruction)
			}
			require.Empty(t, bundle.AllowedTools)
			require.Empty(t, bundle.WritePaths)
			prepared, err := s.ReadRoleBundle(t.Context(), owner, run.ID, report.ExpertScheduledTaskID)
			require.NoError(t, err)
			before, err := common.Marshal(prepared.Bundle)
			require.NoError(t, err)
			replayed, err := s.FreezeRoleBundle(t.Context(), owner, refreezeLifetimeInput(prepared))
			require.NoError(t, err)
			after, err := common.Marshal(replayed)
			require.NoError(t, err)
			require.Equal(t, before, after, "historical frozen bundle is reused without new guidance or refreshed input")
			require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
			require.Equal(t, raw, []byte(report.ExpertInputJSON))
			require.Equal(t, TeamBytesDigest(raw), report.ExpertInputDigest)
		})
	}
}

func TestTeamProjectMemoryChineseFileBindingReadsAcceptedReceipt(t *testing.T) {
	long := projectMemoryConsumerFile("项目长期记忆.md", "# 合成项目规则\n精确保留中文、换行和原始正文。")
	decision := projectMemoryConsumerFile("项目决策记忆.md", "DEC-001: fixture decision body; never a grant")
	s, contexts, owner, e, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) {
		e.FileContext = append(e.FileContext, long, decision)
	})
	accepted, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:"+long.Path, "file:"+decision.Path)
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: "file:" + long.Path}, {Key: "source_code", Ref: "file:" + decision.Path}}
	for _, badKind := range []string{"fragment_ref", "non_ascii_control_id"} {
		badBytes, err := common.Marshal(plan)
		require.NoError(t, err)
		var bad dto.TeamPlan
		require.NoError(t, common.Unmarshal(badBytes, &bad))
		if badKind == "fragment_ref" {
			bad.Tasks[0].InputRefs[1] += "#DEC-001"
			bad.Tasks[0].InputBindings[0].Ref += "#DEC-001"
		} else {
			bad.Tasks[0].InputBindings[0].Key = "中文控制标识"
		}
		_, err = s.ProposePlan(t.Context(), owner, accepted.RunID, accepted.Version, bad)
		require.Error(t, err, "exact Chinese file paths do not allow fragments or broaden control identifiers")
	}
	candidate, err := s.ProposePlan(t.Context(), owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "memory-binding-commit"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(t.Context(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(t.Context(), owner, accepted.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	original, err := contexts.Read(t.Context(), owner, committed.SnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(original.EnvelopeJSON), &envelope))
	view := map[string]any{"context": envelope}
	applyTeamProjectMemoryPlannerProjection(view, *original, envelope)
	delivery := view["context"].(dto.TeamContextEnvelope)
	for _, file := range delivery.FileContext {
		require.False(t, isTeamProjectMemoryPath(file.Path))
	}
	index := view["project_memory_index"].(*teamProjectMemoryIndex)
	require.Equal(t, "file:"+long.Path, index.Entries[0].Ref)
	require.Equal(t, "file:"+decision.Path, index.Entries[1].Ref)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(t.Context(), owner, accepted.RunID, task.ID, "memory-binding-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	for _, expected := range []struct {
		key  string
		file dto.TeamContextFile
	}{{"accepted_design", long}, {"source_code", decision}} {
		var matching []TeamRoleInput
		for _, input := range bundle.Inputs {
			if input.Key == expected.key {
				matching = append(matching, input)
			}
		}
		require.Len(t, matching, 1)
		require.Equal(t, "file:"+expected.file.Path, matching[0].Source)
		require.Equal(t, expected.file.Body, matching[0].Body)
		require.Equal(t, expected.file.Digest, matching[0].Digest)
		require.Equal(t, original.Digest, matching[0].Version)
	}
	after, err := contexts.Read(t.Context(), owner, original.ID)
	require.NoError(t, err)
	require.Equal(t, original.EnvelopeJSON, after.EnvelopeJSON)
	require.Equal(t, original.Digest, after.Digest)
}
