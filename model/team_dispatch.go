package model

// TeamDispatchRecord is the durable, server-side admission record for one
// role dispatch.  It intentionally has no HTTP or worker behavior: the
// dispatcher slice can be adopted by the existing grant/relay path without
// changing ordinary direct-model requests.
//
// The immutable binding fields fence a dispatch to the exact owner, run,
// session, run epoch and task revision which produced it. Revision is the
// optimistic-concurrency revision of this record; TaskRevision is the
// immutable revision of TeamTask at admission time.
type TeamDispatchRecord struct {
	ID             string `gorm:"primaryKey;size:64"`
	OwnerKey       string `gorm:"size:64;uniqueIndex:idx_team_dispatch_idem,priority:1;index"`
	UserID         int    `gorm:"index"`
	AnswerUserID   string `gorm:"size:128"`
	TeamID         int64  `gorm:"index"`
	RunID          string `gorm:"size:64;uniqueIndex:idx_team_dispatch_idem,priority:2;index"`
	TaskID         string `gorm:"size:64;uniqueIndex:idx_team_dispatch_idem,priority:3;index"`
	SessionID      string `gorm:"size:128;uniqueIndex:idx_team_dispatch_idem,priority:4;index"`
	DispatchKey    string `gorm:"size:128;uniqueIndex:idx_team_dispatch_idem,priority:5"`
	WorkspaceEpoch string `gorm:"size:128"`
	RunVersion     int64
	WorkerEpoch    int64
	TaskRevision   int64
	Revision       int64  `gorm:"index"`
	State          string `gorm:"size:32;index"`
	RequestDigest  string `gorm:"size:64"`
	RequestJSON    TeamDocument
	ResultDigest   string `gorm:"size:64"`
	ResultJSON     TeamDocument
	ErrorCode      string `gorm:"size:64"`
	CreatedAt      int64
	UpdatedAt      int64
	EventSequence  int64
}

// TeamDispatchEvent is append-only evidence for replay.  The payload is
// server-owned JSON and is never used as authorization input.
type TeamDispatchEvent struct {
	ID         int64  `gorm:"primaryKey"`
	DispatchID string `gorm:"size:64;uniqueIndex:idx_team_dispatch_event_sequence,priority:1;index"`
	Sequence   int64  `gorm:"uniqueIndex:idx_team_dispatch_event_sequence,priority:2"`
	State      string `gorm:"size:32;index"`
	Payload    TeamDocument
	Digest     string `gorm:"size:64"`
	CreatedAt  int64
}

// TeamDispatchModels is deliberately separate from the global migration list.
// A later integration can opt into this table without changing ordinary
// direct-model startup or enabling the team route.
func TeamDispatchModels() []any {
	return []any{&TeamDispatchRecord{}, &TeamDispatchEvent{}}
}
