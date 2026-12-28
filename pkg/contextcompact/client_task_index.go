package contextcompact

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	ClientTaskStatePending    = "pending"
	ClientTaskStateActive     = "active"
	ClientTaskStateWaiting    = "waiting"
	ClientTaskStateCompleted  = "completed"
	ClientTaskStateCanceled   = "canceled"
	ClientTaskStatePaused     = "paused"
	ClientTaskStateSuperseded = "superseded"

	ClientTaskLoadLoaded    = "loaded"
	ClientTaskLoadPartial   = "partial"
	ClientTaskLoadIndexOnly = "index_only"
)

// ClientTaskIndex is a client-carried projection of one user goal. GoalOriginal
// is kept verbatim; the index and its status are context hints and never grant
// execution or permission. SummaryItems are optional detail records that can be
// loaded when this task becomes active.
type ClientTaskIndex struct {
	TaskID             string   `json:"task_id"`
	GoalOriginal       string   `json:"goal_original"`
	StartedAt          string   `json:"started_at"`
	State              string   `json:"state"`
	CurrentWeight      int      `json:"current_weight"`
	LoadState          string   `json:"load_state"`
	SummaryRef         string   `json:"summary_ref,omitempty"`
	SummaryItems       []Object `json:"summary_items,omitempty"`
	LastUserRelevantAt string   `json:"last_user_relevant_at,omitempty"`
	Revision           uint64   `json:"revision"`
}

// ClientTaskView is the request-local projection selected from a client cycle.
// It contains the selected goal's exact index row, shared context and, when
// available, that goal's detail summary. The original cycle remains unchanged.
type ClientTaskView struct {
	Cycle      ClientCycle     `json:"cycle"`
	Task       ClientTaskIndex `json:"task"`
	Items      []Object        `json:"items"`
	SelectedBy string          `json:"selected_by"`
}

// SelectTaskHistory creates a request-local model window from the authenticated
// task directory. The canonical cycle and its source digest remain unchanged;
// prefix/suffix material from the current request is retained around the
// selected task detail. Callers may use Items for the current model request,
// while FreezeNext and lane capture continue to use the canonical cycle.
func (v ClientHistoryView) SelectTaskHistory(taskID string) (ClientTaskView, error) {
	var empty ClientTaskView
	if v.cycle == nil || v.cycle.Validate() != nil {
		return empty, ErrClientCycleConflict
	}
	selected, err := v.cycle.SelectActiveTask(taskID)
	if err != nil {
		return empty, err
	}
	prefix, material := clientProjectNativeReconstruction(v.cycle, v.prefix.common, selected.Items)
	items := make([]Object, 0, len(prefix)+len(material)+len(v.suffix.common))
	items = append(items, prefix...)
	items = append(items, material...)
	items = append(items, v.suffix.common...)
	raw, err := common.Marshal(items)
	if err != nil || len(raw) > maxCheckpointBytes {
		return empty, ErrClientCycleConflict
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil || !validClientWindow(cloned, false) {
		return empty, ErrClientCycleConflict
	}
	selected.Items = cloned
	return selected, nil
}

func validClientTaskIndex(tasks []ClientTaskIndex, active string, shared []Object) bool {
	if len(tasks) > 128 || len(shared) > 32768 {
		return false
	}
	if len(shared) > 0 && !validClientWindow(shared, false) {
		return false
	}
	if raw, err := common.Marshal(map[string]any{"task_index": tasks, "task_shared_items": shared}); err != nil || len(raw) > maxCheckpointBytes {
		return false
	}
	seen := make(map[string]struct{}, len(tasks))
	activeFound := active == ""
	for _, task := range tasks {
		id := strings.TrimSpace(task.TaskID)
		if id == "" || id != task.TaskID || len(id) > 128 || !utf8.ValidString(id) {
			return false
		}
		if _, exists := seen[id]; exists {
			return false
		}
		seen[id] = struct{}{}
		if active == id {
			activeFound = true
		}
		if task.GoalOriginal == "" || len(task.GoalOriginal) > 1<<20 || !utf8.ValidString(task.GoalOriginal) ||
			task.Revision == 0 || task.CurrentWeight < 0 || task.CurrentWeight > 10000 ||
			!validClientTaskState(task.State) || !validClientTaskLoadState(task.LoadState) {
			return false
		}
		if _, err := time.Parse(time.RFC3339Nano, task.StartedAt); err != nil {
			return false
		}
		if task.LastUserRelevantAt != "" {
			if _, err := time.Parse(time.RFC3339Nano, task.LastUserRelevantAt); err != nil {
				return false
			}
		}
		if len(task.SummaryRef) > 256 || !utf8.ValidString(task.SummaryRef) || len(task.SummaryItems) > 32768 {
			return false
		}
		if task.LoadState == ClientTaskLoadIndexOnly && len(task.SummaryItems) > 0 {
			return false
		}
		if len(task.SummaryItems) > 0 && !validClientWindow(task.SummaryItems, false) {
			return false
		}
	}
	return activeFound
}

func validClientTaskState(state string) bool {
	switch state {
	case ClientTaskStatePending, ClientTaskStateActive, ClientTaskStateWaiting,
		ClientTaskStateCompleted, ClientTaskStateCanceled, ClientTaskStatePaused,
		ClientTaskStateSuperseded:
		return true
	default:
		return false
	}
}

func validClientTaskLoadState(state string) bool {
	switch state {
	case ClientTaskLoadLoaded, ClientTaskLoadPartial, ClientTaskLoadIndexOnly:
		return true
	default:
		return false
	}
}

func cloneClientTaskIndex(task ClientTaskIndex) ClientTaskIndex {
	task.SummaryItems = append([]Object(nil), task.SummaryItems...)
	return task
}

func cloneClientTaskIndexes(tasks []ClientTaskIndex) []ClientTaskIndex {
	if tasks == nil {
		return nil
	}
	out := make([]ClientTaskIndex, len(tasks))
	for i, task := range tasks {
		out[i] = cloneClientTaskIndex(task)
	}
	return out
}

// WithTaskIndex carries the task directory and shared context in the same
// authenticated client packet. It does not change the canonical source digest.
func (s ClientCycle) WithTaskIndex(shared []Object, tasks []ClientTaskIndex, active string) (ClientCycle, error) {
	if s.Validate() != nil || !validClientTaskIndex(tasks, active, shared) {
		return ClientCycle{}, ErrClientCycleConflict
	}
	next := s
	next.TaskSharedItems = append([]Object(nil), shared...)
	next.TaskIndex = cloneClientTaskIndexes(tasks)
	next.ActiveTaskID = active
	if next.Validate() != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	return next, nil
}

// SelectActiveTask chooses an explicit task first, then the carried active task,
// then the highest weighted non-terminal task. Ties use latest user activity,
// latest revision and stable task ID. It returns a request-local view and never
// deletes the detail of another task.
func (s ClientCycle) SelectActiveTask(taskID string) (ClientTaskView, error) {
	var view ClientTaskView
	if s.Validate() != nil || !validClientTaskIndex(s.TaskIndex, s.ActiveTaskID, s.TaskSharedItems) {
		return view, ErrClientCycleConflict
	}
	if len(s.TaskIndex) == 0 {
		if taskID != "" {
			return view, ErrClientCycleConflict
		}
		items := append([]Object(nil), s.Common.Items...)
		view.Cycle, view.Items = s, items
		view.SelectedBy = "current_history"
		return view, nil
	}
	index := -1
	selectedBy := "weight"
	if taskID != "" {
		for i := range s.TaskIndex {
			if s.TaskIndex[i].TaskID == taskID {
				index = i
				selectedBy = "explicit_task"
				break
			}
		}
		if index < 0 {
			return view, ErrClientCycleConflict
		}
	}
	if index < 0 {
		for i := range s.TaskIndex {
			candidate := s.TaskIndex[i]
			if candidate.State == ClientTaskStateCanceled || candidate.State == ClientTaskStateSuperseded || candidate.State == ClientTaskStateCompleted {
				continue
			}
			if index < 0 || clientTaskHigherPriority(candidate, s.TaskIndex[index]) {
				index = i
			}
		}
		if index >= 0 && s.TaskIndex[index].TaskID == s.ActiveTaskID {
			selectedBy = "carried_active_task"
		}
	}
	if index < 0 {
		// A directory containing only terminal tasks still selects the highest
		// row so the user can inspect its exact goal and retained detail.
		index = 0
	}
	selected := cloneClientTaskIndex(s.TaskIndex[index])
	next := s
	next.ActiveTaskID = selected.TaskID
	items := make([]Object, 0, len(s.TaskSharedItems)+len(selected.SummaryItems)+1)
	items = append(items, s.TaskSharedItems...)
	if len(selected.SummaryItems) > 0 {
		items = append(items, selected.SummaryItems...)
	}
	// The original goal is always visible in the selected view, including an
	// index-only task whose detailed summary was evicted or unavailable.
	items = append(items, map[string]any{"type": "message", "role": "user", "content": selected.GoalOriginal})
	raw, err := common.Marshal(items)
	if err != nil || len(raw) > maxCheckpointBytes {
		return view, ErrClientCycleConflict
	}
	var clonedItems []Object
	if common.DecodeJsonStrict(raw, &clonedItems) != nil || !validClientWindow(clonedItems, false) {
		return view, ErrClientCycleConflict
	}
	view.Cycle, view.Task, view.Items, view.SelectedBy = next, selected, clonedItems, selectedBy
	return view, nil
}

func clientTaskHigherPriority(a, b ClientTaskIndex) bool {
	if a.CurrentWeight != b.CurrentWeight {
		return a.CurrentWeight > b.CurrentWeight
	}
	at, _ := time.Parse(time.RFC3339Nano, a.LastUserRelevantAt)
	bt, _ := time.Parse(time.RFC3339Nano, b.LastUserRelevantAt)
	if !at.Equal(bt) {
		return at.After(bt)
	}
	if a.Revision != b.Revision {
		return a.Revision > b.Revision
	}
	return a.TaskID < b.TaskID
}

// TaskIndexSummary returns a compact inspectable directory without detail
// records. It is suitable for UI/state reporting and keeps goal text exact.
func (s ClientCycle) TaskIndexSummary() ([]ClientTaskIndex, error) {
	if s.Validate() != nil || !validClientTaskIndex(s.TaskIndex, s.ActiveTaskID, s.TaskSharedItems) {
		return nil, ErrClientCycleConflict
	}
	out := cloneClientTaskIndexes(s.TaskIndex)
	for i := range out {
		out[i].SummaryItems = nil
	}
	return out, nil
}
