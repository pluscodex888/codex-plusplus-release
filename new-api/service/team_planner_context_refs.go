package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/dto"
)

// Call only for the frozen policy that opts into current-context diagnostics.
// A previous receipt remains history, never an alias for the current snapshot.
// This does not rewrite references or grant permission to use another input.
func teamPlannerContextRefDiagnostics(plan dto.TeamPlan, inputSnapshotID string) []teamPlannerDiagnostic {
	diagnostics := []teamPlannerDiagnostic{}
	expected := "context:" + inputSnapshotID
	for i, task := range plan.Tasks {
		for _, ref := range task.InputRefs {
			if strings.HasPrefix(ref, "context:") && ref != expected {
				diagnostics = append(diagnostics, teamPlannerDiagnostic{
					Path: fmt.Sprintf("$.tasks[%d].input_refs", i), Reason: "context_ref_must_match_input_snapshot",
				})
				break
			}
		}
		if len(diagnostics) == 8 {
			break
		}
	}
	return diagnostics
}
