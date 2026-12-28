package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamFactIsCopyBudgetCode(code string) bool {
	return code == "team_fact_copy_rows_budget_exceeded" || code == "team_fact_copy_bytes_budget_exceeded"
}

// currentCopyBudgetCode reads only scalar count/length aggregates in the same
// consistent transaction as a possible copy. A failed copy's exact header may
// have rolled back, but its project-slot guard survives. Time and ForceCheck
// never authorize another identical over-budget INSERT SELECT.
func (s TeamProjectFactCaptureService) currentCopyBudgetCode(ctx context.Context, db *gorm.DB, p model.TeamProject) (string, error) {
	if s.MaxRows == 0 && s.MaxBytes == 0 {
		return "", nil
	}
	var rows, bytes int64
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		from, args, err := teamFactCurrentSourceSelection(db, spec, p)
		if err != nil {
			return "", err
		}
		lengths := []string{}
		if s.MaxBytes > 0 {
			for _, column := range spec.Columns {
				field := "s." + teamFactMustQuote(db, column)
				switch db.Dialector.Name() {
				case "sqlite":
					lengths = append(lengths, "COALESCE(LENGTH(CAST("+field+" AS BLOB)),0)")
				case "postgres":
					lengths = append(lengths, "COALESCE(OCTET_LENGTH(CAST("+field+" AS TEXT)),0)")
				case "mysql":
					lengths = append(lengths, "COALESCE(OCTET_LENGTH("+field+"),0)")
				default:
					return "", errors.New("team_fact_current_dialect_unsupported")
				}
			}
		}
		byteSum := "0"
		if len(lengths) > 0 {
			byteSum = "COALESCE(SUM(" + strings.Join(lengths, " + ") + "),0)"
		}
		var measured struct{ Rows, Bytes int64 }
		query := "SELECT COUNT(*) AS " + teamFactMustQuote(db, "rows") + ", " + byteSum + " AS " + teamFactMustQuote(db, "bytes") + from
		if err = db.WithContext(ctx).Raw(query, args...).Scan(&measured).Error; err != nil {
			return "", &teamFactCopyStageError{Source: spec.Kind, Stage: "budget_recheck", Cause: err}
		}
		if measured.Rows < 0 || measured.Bytes < 0 || measured.Rows > int64(^uint64(0)>>1)-rows || measured.Bytes > int64(^uint64(0)>>1)-bytes {
			return "", errors.New("team_fact_copy_measure_overflow")
		}
		rows += measured.Rows
		bytes += measured.Bytes
		if s.MaxRows > 0 && rows > s.MaxRows {
			return "team_fact_copy_rows_budget_exceeded", nil
		}
		if s.MaxBytes > 0 && bytes > s.MaxBytes {
			return "team_fact_copy_bytes_budget_exceeded", nil
		}
	}
	return "", nil
}
