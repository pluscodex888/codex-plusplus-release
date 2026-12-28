package contextcompact

// CarriedCycle returns only the authenticated packet already carried by this
// request, without folding in new suffix items or creating another paid cycle.
// The clone is a history value, not a permission or native-compatibility proof.
func (v ClientHistoryView) CarriedCycle() (ClientCycle, bool, error) {
	if v.cycle == nil {
		return ClientCycle{}, false, nil
	}
	if v.cycle.Scope != v.scope {
		return ClientCycle{}, false, ErrClientCycleConflict
	}
	cloned, err := cloneClientCycle(*v.cycle)
	if err != nil {
		return ClientCycle{}, false, err
	}
	return cloned, true, nil
}
