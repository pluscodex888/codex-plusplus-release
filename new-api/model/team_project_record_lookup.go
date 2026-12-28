package model

// Derived lookup state, independent of immutable publication/capture state.
type TeamProjectRecordLookup struct {
	HeadID               string `gorm:"primaryKey;size:64"`
	NextSequence         int64
	OpenFirstSequence    int64
	State                string `gorm:"size:32"`
	Revision             int64
	FailureCode          string `gorm:"size:128"`
	FailureCount         int64
	ConsecutiveFailures  int64
	FailedImplementation string `gorm:"size:64"`
	NextRetryAt          int64
}

// A locator is a hint. Consumers must revalidate the exact stored Git plans
// and receipts before reading bytes; it cannot itself grant successful proof.
type TeamProjectRecordObject struct {
	HeadID            string `gorm:"primaryKey;size:64;index:idx_record_object_ref,priority:1;index:idx_record_document,priority:1"`
	FirstSequence     int64  `gorm:"primaryKey;autoIncrement:false"`
	LastSequence      int64
	ObjectRef         string `gorm:"size:64;index:idx_record_object_ref,priority:2"`
	DocumentVersionID string `gorm:"size:64;index:idx_record_document,priority:2"`
	FirstPlanSHA256   string `gorm:"size:64"`
	NextFile          int
	TotalFiles        int
	State             string `gorm:"size:16"`
}

type TeamProjectRecordLookupFailure struct {
	HeadID     string `gorm:"primaryKey;size:64"`
	Revision   int64  `gorm:"primaryKey;autoIncrement:false"`
	Sequence   int64
	Code       string `gorm:"size:128"`
	OccurredAt int64
}
