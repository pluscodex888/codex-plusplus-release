package service

import "github.com/QuantumNous/new-api/dto"

// A review successor reuses the consumed correction's one-successor state
// machine. Its explicit wire type cannot be mistaken for an ordinary role or
// the historical role_result correction, and never restores the old claim.
func reportSuccessorKindAllowed(schema, kind string) bool {
	return schema == dto.TeamReportCorrectionSuccessorSchema && kind == "" ||
		schema == dto.TeamReviewCorrectionSuccessorSchema && kind == teamReviewCorrectionKind
}

func reportSuccessorReceiptSchema(kind string) string {
	if kind == teamReviewCorrectionKind {
		return "team-review-correction-not-forwarded-reconciliation/v1"
	}
	return "team-report-correction-not-forwarded-reconciliation/v1"
}
