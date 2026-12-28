package relay

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// Only a scoped, successfully restored import may supply this attempt's input
// for later completion persistence. The original admission and body storage
// remain unchanged. Imported text is input, not a completed-source witness.
func bindClientCheckpointCompletionInput(c *gin.Context, scope model.ContextSummaryScope, epoch int64, input []byte) {
	if c == nil || len(input) == 0 {
		return
	}
	value, exists := c.Get(contextSummaryAdmissionKey)
	admission, ok := value.(*contextSummaryAdmission)
	if !exists || !ok || admission == nil || admission.collector == nil || admission.completionWitnessOnly ||
		admission.scope != scope || admission.branch != contextSummaryBranch ||
		admission.epoch != epoch || admission.responseAttemptID == "" {
		return
	}
	admission.completionInput = append([]byte(nil), input...)
	admission.completionAttemptID = admission.responseAttemptID
}

func resetClientCheckpointCompletionInput(admission *contextSummaryAdmission) {
	admission.responseAttemptID = ""
	admission.completionAttemptID = ""
	admission.completionInput = nil
}
