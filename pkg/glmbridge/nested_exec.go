package glmbridge

import "strings"

// A function-only relay may lift a documented nested tools.* call out of exec.
// Restore that transport shape only from this request's unambiguous exec
// contract. Historical tools and generic examples cannot grant this mapping.
func (c *Codec) installNestedExecTools() {
	if len(c.execDeclarations) != 1 {
		return
	}
	c.nestedExec = map[string]toolRecord{}
	for identity, description := range c.execDeclarations {
		for name, signature := range map[string]string{
			"apply_patch":  "apply_patch(input: string)",
			"exec_command": "exec_command(args:",
			"write_stdin":  "write_stdin(args:",
		} {
			if !strings.Contains(description, "### `"+name+"`") || !strings.Contains(description, signature) {
				continue
			}
			conflict := false
			for current := range c.byOriginal {
				if current.Name == name || current.Name == "tools."+name {
					conflict = true
				}
			}
			if conflict || c.ambiguousProviderAlias[name] {
				continue
			}
			record := c.byOriginal[identity]
			record.nestedExecTool = name
			c.nestedExec[name] = record
			// The declaration itself spells these calls as tools.<name>.
			// Resolve that exact spelling only within this request's exec contract.
			if !c.ambiguousProviderAlias["tools."+name] {
				c.nestedExec["tools."+name] = record
			}
			// Function relays may preserve the same deterministic namespace
			// prefix used for ordinary declared tools. Accept only the wire
			// spelling derived from this request's exec namespace; never strip
			// arbitrary prefixes or borrow declarations from old history.
			namespace := "client"
			if identity.HasNamespace {
				namespace = identity.Namespace
			}
			alias := encodeWireName(namespace, name)
			if !c.ambiguousProviderAlias[alias] {
				c.nestedExec[alias] = record
			}
		}
	}
	// Some function-only responses use a tools dispatcher for the same
	// explicitly declared patch operation. Other dispatcher operations are not
	// inferred, and a real client declaration named tools takes precedence.
	patch, ok := c.nestedExec["apply_patch"]
	if !ok || c.ambiguousProviderAlias["tools"] {
		return
	}
	for current := range c.byOriginal {
		if current.Name == "tools" {
			return
		}
	}
	patch.nestedExecTool = "tools.apply_patch"
	c.nestedExec["tools"] = patch
}

func (c *Codec) responseToolRecord(wire string) (toolRecord, bool) {
	if record, ok := c.byWire[wire]; ok {
		return record, true
	}
	if !c.normalizeGLMControls && !c.ambiguousProviderAlias[wire] {
		if record, ok := c.byProviderAlias[wire]; ok {
			return record, true
		}
	}
	record, ok := c.nestedExec[wire]
	return record, ok
}

func nestedExecInput(name string, args object, original string) (string, error) {
	if name == "tools.apply_patch" {
		selected, ok := stringField(args, "tool_name")
		if !ok || selected != "apply_patch" || len(args) != 2 {
			return "", invalidCall("Nested tools dispatcher requires the declared patch operation")
		}
		args = object{"input": args["input"]}
		name = "apply_patch"
	}
	if name == "apply_patch" {
		input, ok := stringField(args, "input")
		if !ok {
			input, ok = stringField(args, "patch")
		}
		if !ok || len(args) != 1 {
			return "", invalidCall("Nested apply_patch requires one patch string")
		}
		// JSON string encoding keeps commands, Unicode and quoting literal.
		return "text(await tools.apply_patch(" + string(rawString(input)) + "));", nil
	}
	if name == "exec_command" {
		if _, ok := stringField(args, "cmd"); !ok {
			return "", invalidCall("Nested exec_command requires a command string")
		}
	} else if name == "write_stdin" {
		if _, ok := args["session_id"]; !ok {
			return "", invalidCall("Nested write_stdin requires a session ID")
		}
	} else {
		return "", invalidCall("Unknown nested exec tool")
	}
	// Pass a JSON string through JSON.parse: an object literal could change
	// __proto__ semantics. The original argument object is otherwise unchanged.
	return "text(await tools." + name + "(JSON.parse(" + string(rawString(original)) + ")));", nil
}
