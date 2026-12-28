package waitcompat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// RequestPlan is immutable request-local evidence. Only the authenticated
// negotiation and exact canonical declarations can construct it. It grants no
// dispatch, owner, history, tool-execution or response-normalization authority.
type RequestPlan struct {
	negotiation *negotiation
	sourceSHA   string
	fields      map[toolKey][]string
}

type WireFormat string

const (
	WireResponses WireFormat = "responses"
	WireChat      WireFormat = "chat"
	WireGemini    WireFormat = "gemini"
)

// WireName must come from the actual converter's identity map, never a parsed
// name guessed from a flattened string or a caller-supplied mapping.
type WireName struct{ Namespace, Name, WireName string }

// DeclaredNames returns a copy of only this authenticated plan's tool names.
// The caller must obtain wire names from its actual converter, not infer them.
func (p *RequestPlan) DeclaredNames() []WireName {
	if p == nil {
		return nil
	}
	entries := make([]WireName, 0, len(p.fields))
	for key := range p.fields {
		entries = append(entries, WireName{Namespace: key.namespace, Name: key.name})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Namespace != entries[j].Namespace {
			return entries[i].Namespace < entries[j].Namespace
		}
		return entries[i].Name < entries[j].Name
	})
	return entries
}

// ConvertedNames cannot be manufactured by deserializing caller metadata. The
// constructor checks the converter's exact output; CheckFinalSchema still
// checks the actual final body after later overrides. This is not delivery proof.
type ConvertedNames struct {
	plan    *RequestPlan
	format  WireFormat
	names   map[toolKey]string
	catalog map[toolKey]bool
}

type FinalSchemaCheck struct {
	Version      string     `json:"version"`
	Direction    string     `json:"direction"`
	Format       WireFormat `json:"format"`
	Checked      bool       `json:"checked"`
	Reason       string     `json:"reason"`
	SourceSHA256 string     `json:"source_sha256,omitempty"`
	WireSHA256   string     `json:"wire_sha256"`
	Declarations int        `json:"declarations"`
	Fields       int        `json:"fields"`
}

func schemaSHA(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// CaptureRequestPlan does not replace the request. Callers keep both original
// and projected bytes and retain the exact original for every later attempt.
func CaptureRequestPlan(ctx context.Context, owner int, original []byte) (*RequestPlan, WaitRequestProjection) {
	if !Matches(ctx, owner) {
		return nil, WaitRequestProjection{Body: original, Reason: "not_negotiated"}
	}
	projection := ProjectWaitRequest(original)
	if !projection.Accepted {
		return nil, projection
	}
	root, _ := object(original)
	_, planned := planWaitTools(root["tools"].raw)
	declarations, reason := wireDeclarations(original, WireResponses)
	if reason != "" {
		return nil, WaitRequestProjection{Body: original, Reason: "canonical_declaration_ambiguous"}
	}
	fields := make(map[toolKey][]string)
	for key, names := range planned.fields {
		if planned.counts[key] != 1 || len(names) == 0 {
			continue
		}
		parameters, _ := object(declarations[key])
		properties, _ := object(parameters["properties"].raw)
		for _, name := range knownWaitFields(key) {
			if _, declared := properties[name]; declared && !names[name] {
				// The projection helper can observe a supported subset. A final
				// acceptance plan must cover every declared wait numeric field.
				return nil, WaitRequestProjection{Body: original, Reason: "unsupported_known_wait_property"}
			}
		}
		for name := range names {
			fields[key] = append(fields[key], name)
		}
		sort.Strings(fields[key])
	}
	n, _ := ctx.Value(contextKey{}).(*negotiation)
	return &RequestPlan{negotiation: n, sourceSHA: schemaSHA(original), fields: fields}, projection
}

func knownWaitFields(key toolKey) []string {
	if key.namespace == "collaboration" && key.name == "wait_agent" {
		return []string{"timeout_ms"}
	}
	return []string{"yield_time_ms", "max_tokens"}
}

func (p *RequestPlan) matches(ctx context.Context, owner int) bool {
	if p == nil || p.negotiation == nil || !Matches(ctx, owner) {
		return false
	}
	n, _ := ctx.Value(contextKey{}).(*negotiation)
	return p.negotiation == n && len(p.fields) != 0
}

// BindConvertedNames accepts a read-only mapping exported by the real converter.
// Every planned declaration must occur exactly once, with a distinct wire name.
// A body with the right name alone is not enough to create a source plan.
func BindConvertedNames(ctx context.Context, owner int, plan *RequestPlan, format WireFormat, converted []byte, entries []WireName) (*ConvertedNames, string) {
	if !plan.matches(ctx, owner) {
		return nil, "request_binding_mismatch"
	}
	if format != WireResponses && format != WireChat && format != WireGemini {
		return nil, "unsupported_wire_format"
	}
	if len(entries) != len(plan.fields) {
		return nil, "converter_mapping_incomplete"
	}
	mapping := &ConvertedNames{plan: plan, format: format, names: make(map[toolKey]string)}
	catalog, reason := wireDeclarations(converted, format)
	if reason != "" {
		return nil, reason
	}
	mapping.catalog = make(map[toolKey]bool, len(catalog))
	for key := range catalog {
		mapping.catalog[key] = true
	}
	used := make(map[string]bool)
	for _, entry := range entries {
		key := toolKey{namespace: entry.Namespace, name: entry.Name}
		if len(entry.WireName) == 0 || len(entry.WireName) > 256 || strings.ContainsAny(entry.WireName, "\r\n\x00") ||
			len(plan.fields[key]) == 0 || mapping.names[key] != "" || used[entry.WireName] {
			return nil, "converter_mapping_ambiguous"
		}
		mapping.names[key], used[entry.WireName] = entry.WireName, true
	}
	check := CheckFinalSchema(ctx, owner, plan, converted, format, mapping)
	if !check.Checked {
		return nil, check.Reason
	}
	return mapping, "converter_mapping_checked"
}

// CheckFinalSchema is a pure final-body check, not an outward acceptance ACK.
// A runtime must call it at the actual send boundary and bind that fact to its
// existing attempt ledger before claiming any delivery. No body is rewritten.
func CheckFinalSchema(ctx context.Context, owner int, plan *RequestPlan, finalBody []byte, format WireFormat, mapping *ConvertedNames) FinalSchemaCheck {
	result := FinalSchemaCheck{Version: "aiot.wait-request-final-schema.v1", Direction: "request", Format: format,
		WireSHA256: schemaSHA(finalBody), Reason: "request_binding_mismatch"}
	if !plan.matches(ctx, owner) {
		return result
	}
	result.SourceSHA256 = plan.sourceSHA
	if mapping != nil && (mapping.plan != plan || mapping.format != format) {
		result.Reason = "converter_mapping_binding_mismatch"
		return result
	}
	if format != WireResponses && mapping == nil {
		result.Reason = "converter_mapping_required"
		return result
	}
	declarations, reason := wireDeclarations(finalBody, format)
	if reason != "" {
		result.Reason = reason
		return result
	}
	if mapping != nil {
		if len(declarations) != len(mapping.catalog) {
			result.Reason = "final_declaration_catalog_changed"
			return result
		}
		for key := range declarations {
			if !mapping.catalog[key] {
				result.Reason = "final_declaration_catalog_changed"
				return result
			}
		}
	} else {
		for key := range declarations {
			if (key.namespace == "collaboration" && key.name == "wait_agent") ||
				((key.namespace == "" || key.namespace == "functions") && key.name == "wait") {
				if len(plan.fields[key]) == 0 {
					result.Reason = "final_wait_declarations_changed"
					return result
				}
			}
		}
	}
	keys := make([]toolKey, 0, len(plan.fields))
	for key := range plan.fields {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].namespace != keys[j].namespace {
			return keys[i].namespace < keys[j].namespace
		}
		return keys[i].name < keys[j].name
	})
	fieldCount := 0
	for _, key := range keys {
		fields := plan.fields[key]
		wireKey := key
		if mapping != nil {
			wireKey = toolKey{name: mapping.names[key]}
			if wireKey.name == "" {
				result.Reason = "converter_mapping_incomplete"
				return result
			}
		}
		parameterBytes, found := declarations[wireKey]
		if !found {
			result.Reason = "final_declaration_missing"
			return result
		}
		parameters, valid := object(parameterBytes)
		if !valid {
			result.Reason = "final_parameters_invalid"
			return result
		}
		kind, valid := text(parameters["type"])
		if !valid || (kind != "object" && !(format == WireGemini && kind == "OBJECT")) {
			result.Reason = "final_parameters_invalid"
			return result
		}
		properties, valid := object(parameters["properties"].raw)
		if !valid {
			result.Reason = "final_parameters_invalid"
			return result
		}
		for _, name := range knownWaitFields(key) {
			if _, declared := properties[name]; declared {
				index := sort.SearchStrings(fields, name)
				if index == len(fields) || fields[index] != name {
					result.Reason = "final_wait_field_set_changed"
					return result
				}
			}
		}
		for _, field := range fields {
			property, valid := object(properties[field].raw)
			kind, typed := text(property["type"])
			if !valid || !typed || (kind != "integer" && !(format == WireGemini && kind == "INTEGER")) {
				result.Reason = "final_integer_schema_missing"
				return result
			}
			fieldCount++
		}
	}
	result.Declarations, result.Fields = len(keys), fieldCount
	result.Checked, result.Reason = true, "final_schema_checked"
	return result
}

func wireDeclarations(body []byte, format WireFormat) (map[toolKey][]byte, string) {
	if !uniqueJSON(body) {
		return nil, "final_document_invalid"
	}
	root, ok := object(body)
	if !ok {
		return nil, "final_document_invalid"
	}
	_, input := root["input"]
	_, previous := root["previous_response_id"]
	_, chat := root["messages"]
	_, gemini := root["contents"]
	if (format == WireResponses && ((!input && !previous) || chat || gemini)) ||
		(format == WireChat && (!chat || input || previous || gemini)) ||
		(format == WireGemini && (!gemini || input || previous || chat)) {
		return nil, "final_wire_shape_mismatch"
	}
	if format != WireResponses && format != WireChat && format != WireGemini {
		return nil, "unsupported_wire_format"
	}
	tools, ok := array(root["tools"].raw)
	if !ok {
		return nil, "final_tools_missing"
	}
	result := make(map[toolKey][]byte)
	seen := make(map[toolKey]bool)
	namespaces := make(map[string]bool)
	add := func(raw []byte, namespace string) bool {
		tool, ok := object(raw)
		name, named := text(tool["name"])
		if !ok || !named || name == "" {
			return false
		}
		key := toolKey{namespace: namespace, name: name}
		if seen[key] {
			return false
		}
		seen[key] = true
		result[key] = tool["parameters"].raw
		return true
	}
	for _, item := range tools {
		tool, ok := object(item.raw)
		if !ok {
			return nil, "final_tools_invalid"
		}
		switch format {
		case WireResponses:
			if isText(tool["type"], "namespace") {
				namespace, named := text(tool["name"])
				children, valid := array(tool["tools"].raw)
				if !named || namespace == "" || !valid || namespaces[namespace] {
					return nil, "final_tools_invalid"
				}
				namespaces[namespace] = true
				for _, child := range children {
					value, valid := object(child.raw)
					if !valid || !isText(value["type"], "function") || !add(child.raw, namespace) {
						return nil, "final_tools_ambiguous"
					}
				}
			} else if isText(tool["type"], "function") && !add(item.raw, "") {
				return nil, "final_tools_ambiguous"
			} else if !isText(tool["type"], "function") {
				// A custom declaration with the same name cannot make a function
				// receipt unambiguous merely by omitting its parameters.
				if name, named := text(tool["name"]); named {
					key := toolKey{name: name}
					if seen[key] {
						return nil, "final_tools_ambiguous"
					}
					seen[key] = true
				}
			}
		case WireChat:
			if !isText(tool["type"], "function") || !add(tool["function"].raw, "") {
				return nil, "final_tools_ambiguous"
			}
		case WireGemini:
			if functions, present := tool["functionDeclarations"]; present {
				children, valid := array(functions.raw)
				if !valid {
					return nil, "final_tools_invalid"
				}
				for _, child := range children {
					if !add(child.raw, "") {
						return nil, "final_tools_ambiguous"
					}
				}
			}
		}
	}
	return result, ""
}
