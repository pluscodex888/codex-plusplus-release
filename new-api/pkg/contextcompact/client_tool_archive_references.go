package contextcompact

import (
	"regexp"
	"sort"
)

// These are verbatim invocation references, not generated facts or permission
// to connect. Keep connection destinations and concrete transport/tool names
// visible even when the old invocation's remaining code moves to local disk.
// A conservative match may retain a filename as a hostname; losing a genuine
// destination is worse. The enclosing archive byte bounds still apply.
var toolInvocationReference = regexp.MustCompile("(?i)(?:https?|wss?|ssh|sftp|ftp)://[^\\s\"'<>`\\)\\]}]+|\\[[0-9a-f:]+(?:%[a-z0-9_.-]+)?\\](?::[0-9]{1,5})?|(?:[0-9]{1,3}\\.){3}[0-9]{1,3}(?::[0-9]{1,5})?|(?:[a-z0-9_-]+\\.)+[a-z][a-z0-9_-]*(?::[0-9]{1,5})?(?:/[^\\s\"'<>`\\)\\]}]+)?|(?:tools\\.|functions\\.|mcp__)[a-z0-9_.-]+|\\b(?:ssh|scp|sftp|plink|pscp|sshpass)(?:\\.exe)?\\b|(?:--port|port|端口)\\s*[=:]?\\s*[\"']?[0-9]{1,5}|(?:^|\\s)-[pP]\\s+[0-9]{1,5}")

// These are code members, not destinations. Restrict the exclusion to known
// local variable/builtin member shapes; unknown hosts and transport names stay.
var toolArchiveCodeReference = regexp.MustCompile(`^(?:value|block|args|command|output|owned|suffix|state|first|final|target|pendingReceipts|emittedImages|viewedImages|renderSessions|cooperativePattern|rootProcess|rootProcessHandle|request[0-9]*|result[0-9]*|receipt[0-9]*|identity[0-9]*|Array|Object|Number|String|JSON|Date|IO)\.(?:isError|image_url|content|data|split|replace|cmd|shell|session_id|exit_code|output|pid|ticks|controlPath|nonce|exitCode|session|prefix|suffix|legacySuffix|length|startsWith|endsWith|slice|indexOf|lastIndexOf|delete|add|get|set|has|values|exec|isArray|prototype|isSafeInteger|fromCharCode|parse|now|File|StartTime|HasExited|WaitForExit|Count|Entry|ParentProcessId|CreateDate|ProcessId|ToString)(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`)

func toolArchiveInvocationReferences(call Object) []string {
	seen := map[string]bool{}
	var refs []string
	var visit func(any)
	visit = func(value any) {
		switch value := value.(type) {
		case string:
			for _, ref := range toolInvocationReference.FindAllString(value, -1) {
				if toolArchiveCodeReference.MatchString(ref) {
					continue
				}
				if !seen[ref] {
					seen[ref] = true
					refs = append(refs, ref)
				}
			}
		case []any:
			for _, item := range value {
				visit(item)
			}
		case map[string]any:
			keys := make([]string, 0, len(value))
			for key := range value {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				visit(value[key])
			}
		}
	}
	visit(call["input"])
	visit(call["arguments"])
	return refs
}
