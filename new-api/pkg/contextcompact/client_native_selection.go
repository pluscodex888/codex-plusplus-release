package contextcompact

import "github.com/QuantumNous/new-api/common"

// NativeDomains lists at most the original and the one settled derivative.
// These are cache keys only. The host must compare the actual final account
// domain, after routing, and must still honor its GPT/administrator switches.
func (v ClientHistoryView) NativeDomains() []string {
	domains := []string{}
	if domain, ok := v.NativeDomain(); ok {
		domains = append(domains, domain)
	}
	if v.cycle == nil || v.cycle.Scope != v.scope || v.cycle.Validate() != nil {
		return domains
	}
	slot := v.cycle.NativeRebind
	if slot != nil && slot.Status == "ready" && slot.Result != nil && slot.ValidateFor(*v.cycle) == nil {
		domains = append(domains, slot.Result.Native.NativeDomain)
	}
	return domains
}

// HistoryForNativeDomain selects one complete canonical native window. It
// never joins two provider checkpoints or drops the current prefix/suffix.
// A miss is explicitly common history, including after a third account change.
func (v ClientHistoryView) HistoryForNativeDomain(domain string) ([]Object, bool, error) {
	if original, ok := v.NativeDomain(); ok && original == domain {
		history, err := v.History(true, true)
		return history, err == nil, err
	}
	if v.cycle != nil && v.cycle.Scope == v.scope && v.cycle.Validate() == nil {
		slot := v.cycle.NativeRebind
		if slot != nil && slot.Status == "ready" && slot.Result != nil && slot.ValidateFor(*v.cycle) == nil &&
			slot.Result.Native.NativeDomain == domain {
			prefix, material := clientProjectNativeReconstruction(v.cycle, v.prefix.native, slot.Result.Native.Items)
			items := append(append(append([]Object{}, prefix...), material...), v.suffix.native...)
			raw, err := common.Marshal(items)
			if err != nil || len(items) == 0 || len(items) > 32768 || len(raw) > maxCheckpointBytes {
				return nil, false, ErrClientCycleConflict
			}
			var cloned []Object
			if common.DecodeJsonStrict(raw, &cloned) != nil {
				return nil, false, ErrClientCycleConflict
			}
			return cloned, true, nil
		}
	}
	history, err := v.History(false, false)
	return history, false, err
}
