package canonical

// DeclaredChatName is exported from the same decoder and name encoder used by
// Encode. It is not reconstructed by splitting a flattened output name.
type DeclaredChatName struct{ Namespace, Name, WireName string }

func DeclaredChatNames(responses []byte) []DeclaredChatName {
	doc, _, err := Decode(FormatResponses, responses)
	if err != nil {
		return nil
	}
	names := make([]DeclaredChatName, 0, len(doc.Tools))
	for _, tool := range doc.Tools {
		names = append(names, DeclaredChatName{tool.Namespace, tool.Name, qualifiedToolName(tool.Namespace, tool.Name)})
	}
	return names
}
