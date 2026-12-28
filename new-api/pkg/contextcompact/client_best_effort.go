package contextcompact

import "github.com/QuantumNous/new-api/common"

// NewBestEffortClientHistoryView builds a view from the current client-owned
// readable window after an authenticated supplemental checkpoint has been
// discarded. It is deliberately narrower than ReadClientHistory: callers may
// use it only after OpenClientHistoryPacket and RecoverClientHistoryInput have
// authenticated the packet. The current wire items remain authoritative when
// the server cannot project an older summary or a provider-specific item.
//
// This does not accept a checkpoint, decrypt anything, or weaken packet
// authorization. It only prevents a server-side projection gap from turning a
// valid current client request into a history rejection.
func NewBestEffortClientHistoryView(scope ClientHistoryScope, input []Object) (ClientHistoryView, error) {
	var empty ClientHistoryView
	if !validClientScope(scope) || len(input) == 0 || len(input) > 32768 {
		return empty, ErrClientCycleConflict
	}
	raw, err := common.Marshal(input)
	if err != nil || len(raw) > maxCheckpointBytes {
		return empty, ErrClientCycleConflict
	}
	var items []Object
	if common.DecodeJsonStrict(raw, &items) != nil {
		return empty, ErrClientCycleConflict
	}
	view := ClientHistoryView{scope: scope}
	if items[len(items)-1]["type"] == "compaction_trigger" {
		if len(items[len(items)-1]) != 1 {
			return empty, ErrClientCycleConflict
		}
		view.trigger = true
		items = items[:len(items)-1]
	}
	items, err = clientHistoryDataItems(items)
	if err != nil || len(items) == 0 {
		return empty, ErrClientCycleConflict
	}
	for _, item := range items {
		if IsClientCycle(item) || item["type"] == "compaction" || item["type"] == "compaction_trigger" {
			return empty, ErrClientCycleConflict
		}
		if replayPrefixItem(item) {
			view.wireReplay = append(view.wireReplay, item)
		}
	}

	projected, projectErr := projectClientHistorySuffix(items)
	if projectErr != nil {
		// A current client item may be provider-specific or contain a readable
		// shape the server does not know yet. Preserve it in both projections;
		// destination adapters still decide whether they can consume that item.
		cloned, cloneErr := cloneClientHistoryItems(items)
		if cloneErr != nil {
			return empty, cloneErr
		}
		projected = clientSuffixProjection{common: cloned, native: append([]Object(nil), cloned...)}
	}
	view.suffix = projected
	return view, nil
}

func cloneClientHistoryItems(items []Object) ([]Object, error) {
	raw, err := common.Marshal(items)
	if err != nil || len(raw) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return nil, ErrClientCycleConflict
	}
	return cloned, nil
}
