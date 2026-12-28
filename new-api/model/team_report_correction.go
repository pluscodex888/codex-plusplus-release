package model

import "gorm.io/gorm"

// An immutable recovery admission is separate from the original role bundle,
// quote and grant. A separate unique consumption binds the logical correction
// to at most one model step, including all later unsent lease replacements.
type TeamReportCorrection struct {
	ID     string `gorm:"primaryKey;size:64"`
	RunID  string `gorm:"size:64;index;uniqueIndex:idx_team_report_recovery_key,priority:1"`
	TaskID string `gorm:"size:64;uniqueIndex:idx_team_report_task_kind,priority:1"`
	// Empty remains the canonical historical role_result kind. An explicit
	// role_result request is normalized to empty before persistence.
	Kind                string `gorm:"size:40;not null;default:'';uniqueIndex:idx_team_report_task_kind,priority:2"`
	SourceDesignPolicy  string `gorm:"size:80"`
	SourceSubmissionID  string `gorm:"size:64"`
	SourceResultDigest  string `gorm:"size:64"`
	AcceptedReviewID    string `gorm:"size:64"`
	RecoveryKey         string `gorm:"size:128;uniqueIndex:idx_team_report_recovery_key,priority:2"`
	OwnerKey            string `gorm:"size:64"`
	OriginalGrantID     string `gorm:"size:64"`
	OriginalModelStepID string `gorm:"size:64"`
	ReportDigest        string `gorm:"size:64"`
	OriginalReport      TeamDocument
	RejectionCode       string `gorm:"size:64"`
	BundleDigest        string `gorm:"size:64"`
	RequestDigest       string `gorm:"size:64"`
	GrantID             string `gorm:"size:64;uniqueIndex"`
	QuoteID             string `gorm:"size:64"`
	Deadline            int64
	CreatedAt           int64
}

// Run only after AutoMigrate has installed the non-null kind and composite
// unique index. Removing this one obsolete index does not rewrite old reports,
// identity digests, leases or consumption claims.
func MigrateTeamReportCorrectionKinds(db *gorm.DB) error {
	for _, field := range []string{"Kind", "SourceDesignPolicy", "SourceSubmissionID", "SourceResultDigest", "AcceptedReviewID"} {
		if !db.Migrator().HasColumn(&TeamReportCorrection{}, field) {
			if err := db.Migrator().AddColumn(&TeamReportCorrection{}, field); err != nil {
				return err
			}
		}
	}
	if !db.Migrator().HasIndex(&TeamReportCorrection{}, "idx_team_report_task_kind") {
		if err := db.Migrator().CreateIndex(&TeamReportCorrection{}, "idx_team_report_task_kind"); err != nil {
			return err
		}
	}
	if db.Migrator().HasIndex(&TeamReportCorrection{}, "idx_team_report_corrections_task_id") {
		return db.Migrator().DropIndex(&TeamReportCorrection{}, "idx_team_report_corrections_task_id")
	}
	return nil
}

// A new, explicit lease for an expired correction that never reserved a model
// step. The original correction, quote, grant and deadline remain immutable.
// One successor per grant prevents concurrent callers from forking authority.
type TeamReportCorrectionRenewal struct {
	ID              string `gorm:"primaryKey;size:64"`
	CorrectionID    string `gorm:"size:64;index"`
	PreviousGrantID string `gorm:"size:64;uniqueIndex"`
	GrantID         string `gorm:"size:64;uniqueIndex"`
	RequestDigest   string `gorm:"size:64"`
	QuoteID         string `gorm:"size:64"`
	Deadline        int64
	CreatedAt       int64
}

type TeamReportCorrectionConsumption struct {
	ID          string `gorm:"primaryKey;size:64"` // logical correction ID
	ModelStepID string `gorm:"size:64;uniqueIndex"`
	CreatedAt   int64
}
