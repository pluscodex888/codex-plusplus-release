package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func loopReviewObservation(id string, at int64) TeamLoopObservation {
	return TeamLoopObservation{EventID: id, ParentStage: "team-release", Node: "S4", NodeOrdinal: 4,
		AttemptID: id, Action: "prepare_program", Outcome: "failed", FailureCode: "fixed_runtime_hash_mismatch",
		RelevantInputDigest: strings.Repeat("a", 64), OccurredAt: at, EvidenceRefs: []string{"evidence:" + id}}
}

func TestTeamLoopReviewFindsPreparationLoopAcrossVersionChanges(t *testing.T) {
	a, b := loopReviewObservation("program-prepare", 100), loopReviewObservation("final-prepare", 200)
	a.VersionDiagnostic, b.VersionDiagnostic = "9301c829", "3c2888be"
	r, err := ReviewTeamWorkflowLoops("owner", "answer", "current-version-closeout", []TeamLoopObservation{a, b})
	require.NoError(t, err)
	require.Equal(t, 2, r.ActualFailureCount)
	require.Len(t, r.Findings, 2)
	codes := []string{r.Findings[0].Code, r.Findings[1].Code}
	require.ElementsMatch(t, []string{"repeated_node_failure", "unchanged_failed_action_repeated"}, codes)
	require.False(t, r.ExecutionAuthority)
	for _, f := range r.Findings {
		require.Equal(t, "none", f.AuthorityEffect)
		require.Len(t, f.EvidenceRefs, 2)
	}
	// Different task-related input means a changed-input attempt, even though
	// repeated concentration remains a reason for an upper-layer diagnosis.
	b.RelevantInputDigest = strings.Repeat("b", 64)
	r, err = ReviewTeamWorkflowLoops("owner", "answer", "current-version-closeout", []TeamLoopObservation{a, b})
	require.NoError(t, err)
	require.Len(t, r.Findings, 1)
	require.Equal(t, "repeated_node_failure", r.Findings[0].Code)
}

func TestTeamLoopReviewDeduplicatesEventsAndPropagatedStops(t *testing.T) {
	a := loopReviewObservation("physical", 100)
	blocked := a
	blocked.EventID, blocked.Node, blocked.Outcome = "blocked-child", "S5", "blocked"
	propagated := a
	propagated.EventID, propagated.Node, propagated.NodeOrdinal, propagated.OccurredAt = "wrapper", "S3", 3, 102
	r, err := ReviewTeamWorkflowLoops("owner", "project", "workflow", []TeamLoopObservation{a, a, blocked, propagated})
	require.NoError(t, err)
	require.Equal(t, 3, r.ObservationCount)
	require.Equal(t, 1, r.ActualFailureCount)
	require.Equal(t, 1, r.BlockedCount)
	require.Empty(t, r.Findings)
	conflict := a
	conflict.Outcome = "passed"
	_, err = ReviewTeamWorkflowLoops("owner", "project", "workflow", []TeamLoopObservation{a, conflict})
	require.ErrorContains(t, err, "conflicting content")
}

func TestTeamLoopReviewBoundsRecentWindowAndKeepsStableFindingIdentity(t *testing.T) {
	a, b, c := loopReviewObservation("a", 100), loopReviewObservation("b", 200), loopReviewObservation("c", 300)
	b.Node, b.NodeOrdinal = "S3", 3
	c.Node, c.NodeOrdinal = "S5", 5
	r, err := ReviewTeamWorkflowLoops("o", "p", "w", []TeamLoopObservation{a, b, c})
	require.NoError(t, err)
	require.Len(t, r.Findings, 1)
	require.Equal(t, "adjacent_failure_concentration", r.Findings[0].Code)
	reordered, err := ReviewTeamWorkflowLoops("o", "p", "w", []TeamLoopObservation{c, a, b})
	require.NoError(t, err)
	require.Equal(t, r, reordered)
	other, err := ReviewTeamWorkflowLoops("different-owner", "p", "w", []TeamLoopObservation{a, b, c})
	require.NoError(t, err)
	require.NotEqual(t, r.Findings[0].ID, other.Findings[0].ID)
	rows := []TeamLoopObservation{a, b, c}
	for i := 0; i < 5; i++ {
		row := loopReviewObservation(string(rune('d'+i)), int64(400+i))
		row.Outcome = "passed"
		rows = append(rows, row)
	}
	r, err = ReviewTeamWorkflowLoops("o", "p", "w", rows)
	require.NoError(t, err)
	require.Empty(t, r.Findings)
}

func TestTeamLoopReviewMissingEvidenceIsUnknownNotSuccess(t *testing.T) {
	a := loopReviewObservation("a", 100)
	a.EvidenceRefs = nil
	_, err := ReviewTeamWorkflowLoops("o", "p", "w", []TeamLoopObservation{a})
	require.Error(t, err)
	a = loopReviewObservation("a", 100)
	a.RelevantInputDigest = "version-only"
	_, err = ReviewTeamWorkflowLoops("o", "p", "w", []TeamLoopObservation{a})
	require.ErrorContains(t, err, "version is not input identity")
}
