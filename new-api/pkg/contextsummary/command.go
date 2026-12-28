package contextsummary

import "time"

type CommandState string

const (
	CommandPrepared        CommandState = "prepared"
	CommandSent            CommandState = "sent"
	CommandUnknown         CommandState = "unknown"
	CommandSucceeded       CommandState = "succeeded"
	CommandFailed          CommandState = "failed"
	CommandCancelRequested CommandState = "cancel_requested"
	CommandCanceled        CommandState = "canceled"
	CommandExpired         CommandState = "expired"
)

// Command records a single explicitly authorized operation. Summary text and
// relation edges cannot create one. A permission reference is not a grant.
type Command struct {
	Scope                 string       `json:"scope"`
	ID                    string       `json:"id"`
	GoalID                string       `json:"goal_id,omitempty"`
	OriginalText          string       `json:"original_text,omitempty"`
	SourceRef             string       `json:"source_ref"`
	AuthorizationRef      string       `json:"authorization_ref"`
	AuthorizationRevision uint64       `json:"authorization_revision"`
	ValidUntil            time.Time    `json:"valid_until"`
	Revision              uint64       `json:"revision"`
	State                 CommandState `json:"state"`
	OperationID           string       `json:"operation_id,omitempty"`
	ResultRefs            []string     `json:"result_refs,omitempty"`
	LastControlRef        string       `json:"last_control_ref,omitempty"`
}

// DispatchCommand must be durably committed before network dispatch, with the
// expected revision and a fencing token from storage. It never resends an
// operation, including unknown, failed, or cancel-requested operations.
// authorized must reflect the current scope/resource/action authorization.
func DispatchCommand(command Command, expectedRevision uint64, operationID string, currentAuthRevision uint64, authorized bool, now time.Time) (Command, error) {
	if command.Scope == "" || command.ID == "" || command.SourceRef == "" || command.AuthorizationRef == "" || operationID == "" || now.IsZero() {
		return Command{}, ErrInvalidRecord
	}
	if command.Revision != expectedRevision || command.Revision == 0 || command.Revision == ^uint64(0) {
		return Command{}, ErrStaleRevision
	}
	if command.State != CommandPrepared || command.OperationID != "" {
		return Command{}, ErrInvalidTransition
	}
	if !authorized || currentAuthRevision == 0 || currentAuthRevision != command.AuthorizationRevision || command.ValidUntil.IsZero() || !now.Before(command.ValidUntil) {
		return Command{}, ErrInvalidTransition
	}
	command.State, command.OperationID, command.Revision = CommandSent, operationID, command.Revision+1
	return command, nil
}

// RecordCommandResult reconciles the original operation only. A late successful
// effect may be recorded after a cancel request, but cannot revive a goal or
// authorize another operation. Definite failures also require an explicit,
// separately authorized retry policy outside this package.
func RecordCommandResult(command Command, expectedRevision uint64, operationID string, state CommandState, resultRefs []string) (Command, error) {
	if command.Revision != expectedRevision || command.Revision == 0 || command.Revision == ^uint64(0) {
		return Command{}, ErrStaleRevision
	}
	if operationID == "" || operationID != command.OperationID || (command.State != CommandSent && command.State != CommandUnknown && command.State != CommandCancelRequested) {
		return Command{}, ErrInvalidTransition
	}
	if state != CommandUnknown && state != CommandSucceeded && state != CommandFailed && state != CommandCanceled {
		return Command{}, ErrInvalidTransition
	}
	if state != CommandUnknown && len(resultRefs) == 0 {
		return Command{}, ErrInvalidRecord
	}
	for _, ref := range resultRefs {
		if ref == "" {
			return Command{}, ErrInvalidRecord
		}
	}
	// Unknown does not erase an outstanding cancellation request.
	if command.State != CommandCancelRequested || state != CommandUnknown {
		command.State = state
	}
	command.ResultRefs = append([]string(nil), resultRefs...)
	command.Revision++
	return command, nil
}

// CancelCommand consumes a verified user control; canceling a sent operation
// requests cancellation but does not assert that external effects were undone.
func CancelCommand(command Command, expectedRevision uint64, sourceRef string) (Command, error) {
	if sourceRef == "" {
		return Command{}, ErrInvalidRecord
	}
	if command.Revision != expectedRevision || command.Revision == 0 || command.Revision == ^uint64(0) {
		return Command{}, ErrStaleRevision
	}
	switch command.State {
	case CommandPrepared:
		command.State = CommandCanceled
	case CommandSent, CommandUnknown:
		command.State = CommandCancelRequested
	default:
		return Command{}, ErrTerminalRecord
	}
	command.OriginalText = ""
	command.LastControlRef = sourceRef
	command.Revision++
	return command, nil
}

type Relation struct {
	Scope     string `json:"scope"`
	ID        string `json:"id"`
	FromRef   string `json:"from_ref"`
	Type      string `json:"type"`
	ToRef     string `json:"to_ref"`
	SourceRef string `json:"source_ref"`
	Revision  uint64 `json:"revision"`
}

// ValidateRelations validates a projection, not authorization. Executable
// containment/dependency edges must be acyclic and use known scoped records.
func ValidateRelations(scope string, relations []Relation, allowedRefs map[string]struct{}) error {
	if scope == "" {
		return ErrInvalidRecord
	}
	edges := make(map[string][]string)
	ids := make(map[string]bool)
	for _, relation := range relations {
		if relation.Scope != scope || relation.ID == "" || ids[relation.ID] || relation.SourceRef == "" || relation.Revision == 0 || relation.FromRef == relation.ToRef {
			return ErrInvalidRecord
		}
		if _, exists := allowedRefs[relation.FromRef]; !exists {
			return ErrUntrustedSource
		}
		if _, exists := allowedRefs[relation.ToRef]; !exists {
			return ErrUntrustedSource
		}
		ids[relation.ID] = true
		switch relation.Type {
		case "contains", "depends_on":
			edges[relation.FromRef] = append(edges[relation.FromRef], relation.ToRef)
		case "supersedes", "produces", "evidenced_by":
		default:
			return ErrInvalidRecord
		}
	}
	// Kahn traversal avoids recursive stack growth on large valid plans.
	indegree := make(map[string]int)
	for from, children := range edges {
		if _, ok := indegree[from]; !ok {
			indegree[from] = 0
		}
		for _, child := range children {
			indegree[child]++
		}
	}
	ready := make([]string, 0, len(indegree))
	for ref, degree := range indegree {
		if degree == 0 {
			ready = append(ready, ref)
		}
	}
	visited := 0
	for i := 0; i < len(ready); i++ {
		visited++
		for _, child := range edges[ready[i]] {
			indegree[child]--
			if indegree[child] == 0 {
				ready = append(ready, child)
			}
		}
	}
	if visited != len(indegree) {
		return ErrInvalidPlan
	}
	return nil
}
