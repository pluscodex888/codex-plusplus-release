package contextsummary

import (
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrInvalidRecord     = errors.New("context_ledger_invalid_record")
	ErrStaleRevision     = errors.New("context_ledger_stale_revision")
	ErrTerminalRecord    = errors.New("context_ledger_terminal_record")
	ErrInvalidTransition = errors.New("context_ledger_invalid_transition")
	ErrInvalidPlan       = errors.New("context_ledger_invalid_plan")
)

type State string

const (
	Pending   State = "pending"
	Running   State = "running"
	Waiting   State = "waiting"
	Failed    State = "failed"
	Paused    State = "paused"
	Succeeded State = "succeeded"
	Canceled  State = "canceled"
)

type Amendment struct {
	Text      string    `json:"text"`
	SourceRef string    `json:"source_ref"`
	At        time.Time `json:"at"`
}

// WorkItem is an exact service record, never a generated summary field.
// Scope is a server-resolved owner/conversation/epoch namespace.
type WorkItem struct {
	Scope          string      `json:"scope"`
	ID             string      `json:"id"`
	ParentID       string      `json:"parent_id,omitempty"`
	OriginalText   string      `json:"original_text,omitempty"`
	Amendments     []Amendment `json:"amendments,omitempty"`
	SourceRef      string      `json:"source_ref"`
	UserUpdatedAt  time.Time   `json:"user_updated_at"`
	Revision       uint64      `json:"revision"`
	State          State       `json:"state"`
	CheckpointID   string      `json:"checkpoint_id,omitempty"`
	NextAction     string      `json:"next_action,omitempty"`
	EvidenceRefs   []string    `json:"evidence_refs,omitempty"`
	LastControlRef string      `json:"last_control_ref,omitempty"`
}

func NewWorkItem(scope, id, originalText, sourceRef string, userAt time.Time) (WorkItem, error) {
	if strings.TrimSpace(scope) == "" || strings.TrimSpace(id) == "" || strings.TrimSpace(originalText) == "" || strings.TrimSpace(sourceRef) == "" || !utf8.ValidString(originalText) {
		return WorkItem{}, ErrInvalidRecord
	}
	return WorkItem{Scope: scope, ID: id, OriginalText: originalText, SourceRef: sourceRef, UserUpdatedAt: userAt, Revision: 1, State: Pending}, nil
}

// DeriveWorkItem records an accepted decomposition without pretending its
// creation time is a new user instruction. The parent original stays intact.
func DeriveWorkItem(parent WorkItem, id, originalText, sourceRef string) (WorkItem, error) {
	if id == parent.ID || parent.ID == "" || parent.State == Canceled || parent.State == Succeeded {
		return WorkItem{}, ErrInvalidRecord
	}
	child, err := NewWorkItem(parent.Scope, id, originalText, sourceRef, parent.UserUpdatedAt)
	if err != nil {
		return WorkItem{}, err
	}
	child.ParentID = parent.ID
	return child, nil
}

type EventKind string

const (
	Start  EventKind = "start"
	Wait   EventKind = "wait"
	Fail   EventKind = "fail"
	Pause  EventKind = "pause"
	Resume EventKind = "resume"
	Accept EventKind = "accept"
	Cancel EventKind = "cancel"
	Amend  EventKind = "amend"
)

type EventAuthority string

const (
	UserControl        EventAuthority = "user_control"
	ExecutionReceipt   EventAuthority = "execution_receipt"
	VerifiedAcceptance EventAuthority = "verified_acceptance"
)

// ControlEvent must be produced from authenticated user controls or verified
// execution/acceptance facts. Model suggestions are not one of these sources.
type ControlEvent struct {
	Scope            string
	WorkItemID       string
	ExpectedRevision uint64
	SourceRef        string
	Authority        EventAuthority
	Kind             EventKind
	At               time.Time
	Text             string
	CheckpointID     string
	NextAction       string
	EvidenceRefs     []string
}

// Transition returns a new record and never mutates its input. The storage
// layer must CAS ExpectedRevision; an in-memory result is not a durable commit.
func Transition(item WorkItem, event ControlEvent) (WorkItem, error) {
	if item.Scope == "" || item.ID == "" || event.Scope != item.Scope || event.WorkItemID != item.ID || strings.TrimSpace(event.SourceRef) == "" || event.At.IsZero() {
		return WorkItem{}, ErrInvalidRecord
	}
	if item.Revision != event.ExpectedRevision || item.Revision == ^uint64(0) {
		return WorkItem{}, ErrStaleRevision
	}
	if item.State == Canceled || item.State == Succeeded {
		return WorkItem{}, ErrTerminalRecord
	}
	if item.State != Pending && item.State != Running && item.State != Waiting && item.State != Failed && item.State != Paused {
		return WorkItem{}, ErrInvalidRecord
	}
	result := item
	result.Amendments = append([]Amendment(nil), item.Amendments...)
	result.EvidenceRefs = append([]string(nil), item.EvidenceRefs...)
	switch event.Kind {
	case Pause, Resume, Cancel, Amend:
		if event.Authority != UserControl {
			return WorkItem{}, ErrInvalidTransition
		}
		switch event.Kind {
		case Pause:
			result.State = Paused
		case Resume:
			if item.State != Paused {
				return WorkItem{}, ErrInvalidTransition
			}
			result.State = Pending
		case Cancel:
			result.State = Canceled
			// Keep identity/version and the minimal control marker, not a canceled
			// task's text in an active context. External effects remain separate.
			result.OriginalText, result.NextAction = "", ""
			result.Amendments = nil
		case Amend:
			if strings.TrimSpace(event.Text) == "" || !utf8.ValidString(event.Text) || event.At.Before(item.UserUpdatedAt) {
				return WorkItem{}, ErrInvalidRecord
			}
			result.Amendments = append(result.Amendments, Amendment{Text: event.Text, SourceRef: event.SourceRef, At: event.At})
			result.UserUpdatedAt = event.At
		}
	case Accept:
		if event.Authority != VerifiedAcceptance || item.State == Paused || len(event.EvidenceRefs) == 0 {
			return WorkItem{}, ErrInvalidTransition
		}
		for _, ref := range event.EvidenceRefs {
			if strings.TrimSpace(ref) == "" {
				return WorkItem{}, ErrInvalidRecord
			}
		}
		result.State = Succeeded
		result.EvidenceRefs = append([]string(nil), event.EvidenceRefs...)
		result.OriginalText, result.NextAction = "", ""
		result.Amendments = nil
	case Start, Wait, Fail:
		if event.Authority != ExecutionReceipt || item.State == Paused {
			return WorkItem{}, ErrInvalidTransition
		}
		if event.Kind == Start {
			result.State = Running
		} else if event.Kind == Wait {
			result.State = Waiting
		} else {
			result.State = Failed
		}
		result.CheckpointID = event.CheckpointID
		result.NextAction = event.NextAction
	default:
		return WorkItem{}, ErrInvalidTransition
	}
	result.Revision++
	result.LastControlRef = event.SourceRef
	return result, nil
}

// ActiveItems excludes terminal work but preserves paused work explicitly. It
// does not grant dispatch: dependencies and current authorization remain gates.
// Rune count is Unicode scalar-value count; no normalization changes raw bytes.
func ActiveItems(items []WorkItem) []WorkItem {
	active := make([]WorkItem, 0, len(items))
	for _, item := range items {
		if item.State == Canceled || item.State == Succeeded {
			continue
		}
		item.Amendments = append([]Amendment(nil), item.Amendments...)
		item.EvidenceRefs = append([]string(nil), item.EvidenceRefs...)
		active = append(active, item)
	}
	sort.SliceStable(active, func(i, j int) bool {
		left, right := active[i], active[j]
		if !left.UserUpdatedAt.Equal(right.UserUpdatedAt) {
			return left.UserUpdatedAt.After(right.UserUpdatedAt)
		}
		leftCount, rightCount := utf8.RuneCountInString(left.OriginalText), utf8.RuneCountInString(right.OriginalText)
		for _, amendment := range left.Amendments {
			leftCount += utf8.RuneCountInString(amendment.Text)
		}
		for _, amendment := range right.Amendments {
			rightCount += utf8.RuneCountInString(amendment.Text)
		}
		if leftCount != rightCount {
			return leftCount > rightCount
		}
		return left.ID < right.ID
	})
	return active
}

type Allocation struct {
	WorkItemID string `json:"work_item_id"`
	Weight     int64  `json:"weight"`
}

type Plan struct {
	Scope           string       `json:"scope"`
	Version         uint64       `json:"version"`
	ChangeSourceRef string       `json:"change_source_ref"`
	Nodes           []Allocation `json:"nodes"`
}

type Progress struct {
	PlanVersion    uint64  `json:"plan_version"`
	TotalWeight    int64   `json:"total_weight"`
	AcceptedWeight int64   `json:"accepted_weight"`
	CanceledWeight int64   `json:"canceled_weight"`
	AcceptedNodes  int     `json:"accepted_nodes"`
	Percent        float64 `json:"percent"`
}

// MeasureProgress counts only accepted leaf allocations of a fixed baseline.
// Canceled work does not inflate completion or silently reduce the denominator.
// A scope change requires a new versioned Plan, retaining the old plan in storage.
func MeasureProgress(plan Plan, items []WorkItem) (Progress, error) {
	if plan.Scope == "" || plan.Version == 0 || plan.ChangeSourceRef == "" || len(plan.Nodes) == 0 {
		return Progress{}, ErrInvalidPlan
	}
	byID := make(map[string]WorkItem, len(items))
	parents := make(map[string]bool)
	for _, item := range items {
		if item.Scope != plan.Scope || item.ID == "" {
			return Progress{}, ErrInvalidPlan
		}
		if _, duplicate := byID[item.ID]; duplicate {
			return Progress{}, ErrInvalidPlan
		}
		byID[item.ID] = item
		if item.ParentID != "" {
			parents[item.ParentID] = true
		}
	}
	// Broken/cyclic ancestry cannot define a valid fixed-weight baseline.
	for _, item := range items {
		visited := map[string]bool{item.ID: true}
		for parentID := item.ParentID; parentID != ""; {
			parent, ok := byID[parentID]
			if !ok || visited[parentID] {
				return Progress{}, ErrInvalidPlan
			}
			visited[parentID] = true
			parentID = parent.ParentID
		}
	}
	result := Progress{PlanVersion: plan.Version}
	seen := make(map[string]bool, len(plan.Nodes))
	const maxTotalWeight int64 = 1_000_000_000
	for _, allocation := range plan.Nodes {
		item, ok := byID[allocation.WorkItemID]
		if !ok || seen[item.ID] || parents[item.ID] || allocation.Weight <= 0 || allocation.Weight > maxTotalWeight-result.TotalWeight {
			return Progress{}, ErrInvalidPlan
		}
		seen[item.ID] = true
		result.TotalWeight += allocation.Weight
		if item.State == Succeeded {
			if len(item.EvidenceRefs) == 0 {
				return Progress{}, ErrInvalidPlan
			}
			for _, ref := range item.EvidenceRefs {
				if strings.TrimSpace(ref) == "" {
					return Progress{}, ErrInvalidPlan
				}
			}
			result.AcceptedWeight += allocation.Weight
			result.AcceptedNodes++
		} else if item.State == Canceled {
			result.CanceledWeight += allocation.Weight
		}
	}
	result.Percent = float64(result.AcceptedWeight) * 100 / float64(result.TotalWeight)
	return result, nil
}

// SplitAllocation conserves the parent's weight; adding finer checkpoints is
// never progress. The caller creates exact child records with the parent's
// user priority time, then validates the resulting plan via MeasureProgress.
func SplitAllocation(plan Plan, parentID, sourceRef string, children []Allocation) (Plan, error) {
	if sourceRef == "" || len(children) == 0 || plan.Version == 0 || plan.Version == ^uint64(0) {
		return Plan{}, ErrInvalidPlan
	}
	var parentWeight int64
	found := false
	newNodes := make([]Allocation, 0, len(plan.Nodes)+len(children))
	seen := make(map[string]bool)
	for _, node := range plan.Nodes {
		if seen[node.WorkItemID] || node.Weight <= 0 || node.Weight > 1_000_000_000 {
			return Plan{}, ErrInvalidPlan
		}
		seen[node.WorkItemID] = true
		if node.WorkItemID == parentID {
			parentWeight, found = node.Weight, true
		} else {
			newNodes = append(newNodes, node)
		}
	}
	if !found {
		return Plan{}, ErrInvalidPlan
	}
	remaining := parentWeight
	for _, child := range children {
		if child.WorkItemID == "" || seen[child.WorkItemID] || child.Weight <= 0 || child.Weight > remaining {
			return Plan{}, ErrInvalidPlan
		}
		seen[child.WorkItemID] = true
		remaining -= child.Weight
		newNodes = append(newNodes, child)
	}
	if remaining != 0 {
		return Plan{}, ErrInvalidPlan
	}
	plan.Nodes, plan.ChangeSourceRef, plan.Version = newNodes, sourceRef, plan.Version+1
	return plan, nil
}
