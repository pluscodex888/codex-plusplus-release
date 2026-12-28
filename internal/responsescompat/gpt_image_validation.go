package responsescompat

func validateImageProjectionJSON(body []byte) error { return validateJSONNoDuplicateObjectKeys(body) }
