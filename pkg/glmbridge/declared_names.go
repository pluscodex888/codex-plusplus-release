package glmbridge

// AdvertisedFunctionWireName is a read-only lookup in this request's actual
// converted catalog. History-only identities and custom wrappers cannot grant
// a function-schema observation. No naming algorithm is duplicated by callers.
func (c *Codec) AdvertisedFunctionWireName(namespace, name string) (string, bool) {
	if c == nil {
		return "", false
	}
	record, found := c.byOriginal[toolIdentity{Name: name, Namespace: namespace, HasNamespace: namespace != ""}]
	return record.Wire, found && record.Kind == "function" && record.Wire != ""
}
