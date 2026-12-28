// Package glmbridge preserves client-owned Responses tools on GLM function-only
// upstreams. A Codec belongs to one request and never executes a tool.
package glmbridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

type object map[string]json.RawMessage

// Error describes a protocol failure without including request arguments.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func invalidRequest(message string) error { return &Error{Code: "invalid_request", Message: message} }
func invalidCall(message string) error    { return &Error{Code: "invalid_tool_call", Message: message} }

var (
	execDeclaration    = regexp.MustCompile(`(?s)\b(?:const|let|var)\s+([^;\n]+)`)
	execControlCall    = regexp.MustCompile(`(?i)\b(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*String\.fromCharCode\s*\(([^()]*)\)`)
	execWriteStdinCall = regexp.MustCompile(`\b(?:tools\.)?write_stdin\s*\(`)
)

// Windows ConPTY does not turn ASCII 0x1a/0x1c into CTRL_BREAK_EVENT. The
// client-owned exec tool uses write_stdin for cancellation, so normalize only
// the chars value in write_stdin calls before the desktop evaluator runs it.
// This is deliberately a tiny, non-executing JavaScript expression parser. It
// accepts the same numeric bindings as the desktop adapter (BASE/OFFSET and
// String.fromCharCode aliases) and never evaluates model supplied code.
type execNumericBindings map[string]int64
type execControlBindings map[string]int64

type execExpressionParser struct {
	source   string
	position int
	bindings execNumericBindings
}

func (p *execExpressionParser) skipSpace() {
	for p.position < len(p.source) && (p.source[p.position] == ' ' || p.source[p.position] == '\t' || p.source[p.position] == '\r' || p.source[p.position] == '\n') {
		p.position++
	}
}

func (p *execExpressionParser) consume(char byte) bool {
	p.skipSpace()
	if p.position < len(p.source) && p.source[p.position] == char {
		p.position++
		return true
	}
	return false
}

func (p *execExpressionParser) primary() (int64, bool) {
	p.skipSpace()
	if p.consume('(') {
		value, ok := p.addSub()
		if !ok || !p.consume(')') {
			return 0, false
		}
		return value, true
	}
	if p.position >= len(p.source) {
		return 0, false
	}
	start := p.position
	if p.source[p.position] == '+' || p.source[p.position] == '-' {
		p.position++
		value, ok := p.primary()
		if !ok {
			return 0, false
		}
		if p.source[start] == '-' {
			value = -value
		}
		return value, true
	}
	if p.position+2 <= len(p.source) && (p.source[p.position:p.position+2] == "0x" || p.source[p.position:p.position+2] == "0X") {
		p.position += 2
		digitStart := p.position
		for p.position < len(p.source) && ((p.source[p.position] >= '0' && p.source[p.position] <= '9') || (p.source[p.position] >= 'a' && p.source[p.position] <= 'f') || (p.source[p.position] >= 'A' && p.source[p.position] <= 'F')) {
			p.position++
		}
		if digitStart == p.position {
			return 0, false
		}
		value, err := strconv.ParseInt(p.source[digitStart:p.position], 16, 64)
		return value, err == nil
	}
	if p.source[p.position] >= '0' && p.source[p.position] <= '9' {
		for p.position < len(p.source) && p.source[p.position] >= '0' && p.source[p.position] <= '9' {
			p.position++
		}
		value, err := strconv.ParseInt(p.source[start:p.position], 10, 64)
		return value, err == nil
	}
	if !isExecIdentifierStart(p.source[p.position]) {
		return 0, false
	}
	p.position++
	for p.position < len(p.source) && isExecIdentifierPart(p.source[p.position]) {
		p.position++
	}
	value, ok := p.bindings[p.source[start:p.position]]
	return value, ok
}

func (p *execExpressionParser) mulDiv() (int64, bool) {
	value, ok := p.primary()
	if !ok {
		return 0, false
	}
	for {
		p.skipSpace()
		if p.position >= len(p.source) || p.source[p.position] != '*' && p.source[p.position] != '/' {
			return value, true
		}
		op := p.source[p.position]
		p.position++
		right, rightOK := p.primary()
		if !rightOK || op == '/' && right == 0 {
			return 0, false
		}
		if op == '*' {
			value *= right
		} else {
			value /= right
		}
	}
}

func (p *execExpressionParser) addSub() (int64, bool) {
	value, ok := p.mulDiv()
	if !ok {
		return 0, false
	}
	for {
		p.skipSpace()
		if p.position >= len(p.source) || p.source[p.position] != '+' && p.source[p.position] != '-' {
			return value, true
		}
		op := p.source[p.position]
		p.position++
		right, rightOK := p.mulDiv()
		if !rightOK {
			return 0, false
		}
		if op == '+' {
			value += right
		} else {
			value -= right
		}
	}
}

func execNumericExpression(source string, bindings execNumericBindings) (int64, bool) {
	parser := &execExpressionParser{source: source, bindings: bindings}
	value, ok := parser.addSub()
	parser.skipSpace()
	return value, ok && parser.position == len(source)
}

func isExecIdentifierStart(char byte) bool {
	return char == '_' || char == '$' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'
}

func isExecIdentifierPart(char byte) bool {
	return isExecIdentifierStart(char) || char >= '0' && char <= '9'
}

func splitExecDeclaration(source string) []string {
	parts := []string{}
	start, depth := 0, 0
	var quote byte
	escaped := false
	for index := 0; index < len(source); index++ {
		char := source[index]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == quote {
				quote = 0
			}
			continue
		}
		if char == '\'' || char == '"' || char == '`' {
			quote = char
		} else if char == '(' {
			depth++
		} else if char == ')' && depth > 0 {
			depth--
		} else if char == ',' && depth == 0 {
			parts = append(parts, source[start:index])
			start = index + 1
		}
	}
	return append(parts, source[start:])
}

func execAssignment(part string) (string, string, bool) {
	depth, equal := 0, -1
	for index := 0; index < len(part); index++ {
		switch part[index] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '=':
			if depth == 0 {
				equal = index
				index = len(part)
			}
		}
	}
	if equal < 0 {
		return "", "", false
	}
	left, right := strings.TrimSpace(part[:equal]), strings.TrimSpace(part[equal+1:])
	if left == "" || right == "" || !isExecIdentifierStart(left[0]) {
		return "", "", false
	}
	for index := 1; index < len(left); index++ {
		if !isExecIdentifierPart(left[index]) {
			return "", "", false
		}
	}
	return left, right, true
}

func collectExecNumericBindings(source string) execNumericBindings {
	bindings := execNumericBindings{}
	for pass := 0; pass < 3; pass++ {
		for _, match := range execDeclaration.FindAllStringSubmatch(source, -1) {
			for _, part := range splitExecDeclaration(match[1]) {
				name, expression, ok := execAssignment(part)
				if !ok {
					continue
				}
				if value, valueOK := execNumericExpression(expression, bindings); valueOK {
					bindings[name] = value
				}
			}
		}
	}
	return bindings
}

func collectExecControlBindings(source string, numeric execNumericBindings) execControlBindings {
	bindings := execControlBindings{}
	for pass := 0; pass < 3; pass++ {
		for _, match := range execControlCall.FindAllStringSubmatch(source, -1) {
			expression := strings.TrimSpace(match[2])
			if value, ok := execNumericExpression(expression, numeric); ok {
				bindings[match[1]] = value
				continue
			}
			if value, ok := bindings[expression]; ok {
				bindings[match[1]] = value
			}
		}
	}
	return bindings
}

func execCallEnd(source string, open int) int {
	depth := 0
	var quote byte
	escaped, lineComment, blockComment := false, false, false
	for index := open; index < len(source); index++ {
		char := source[index]
		next := byte(0)
		if index+1 < len(source) {
			next = source[index+1]
		}
		if lineComment {
			if char == '\n' || char == '\r' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if char == '*' && next == '/' {
				blockComment = false
				index++
			}
			continue
		}
		if quote != 0 {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == quote {
				quote = 0
			}
			continue
		}
		if char == '\'' || char == '"' || char == '`' {
			quote = char
		} else if char == '/' && next == '/' {
			lineComment = true
			index++
		} else if char == '/' && next == '*' {
			blockComment = true
			index++
		} else if char == '(' {
			depth++
		} else if char == ')' {
			depth--
			if depth == 0 {
				return index + 1
			}
		}
	}
	return len(source)
}

func execCharsProperty(source string, from int) (int, int, bool) {
	var quote byte
	escaped, lineComment, blockComment := false, false, false
	for index := from; index < len(source); index++ {
		char := source[index]
		next := byte(0)
		if index+1 < len(source) {
			next = source[index+1]
		}
		if lineComment {
			if char == '\n' || char == '\r' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if char == '*' && next == '/' {
				blockComment = false
				index++
			}
			continue
		}
		if quote != 0 {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == quote {
				quote = 0
			}
			continue
		}
		if char == '\'' || char == '"' || char == '`' {
			quote = char
			continue
		}
		if char == '/' && next == '/' {
			lineComment = true
			index++
			continue
		}
		if char == '/' && next == '*' {
			blockComment = true
			index++
			continue
		}
		if index+5 <= len(source) && source[index:index+5] == "chars" && (index == 0 || !isExecIdentifierPart(source[index-1])) && (index+5 == len(source) || !isExecIdentifierPart(source[index+5])) {
			keyEnd := index + 5
			for keyEnd < len(source) && (source[keyEnd] == ' ' || source[keyEnd] == '\t' || source[keyEnd] == '\r' || source[keyEnd] == '\n') {
				keyEnd++
			}
			if keyEnd < len(source) && source[keyEnd] == ':' {
				return keyEnd + 1, keyEnd + 1, true
			}
		}
	}
	return 0, 0, false
}

func execCharsValueEnd(source string, start int) int {
	index := start
	for index < len(source) && (source[index] == ' ' || source[index] == '\t' || source[index] == '\r' || source[index] == '\n') {
		index++
	}
	if index >= len(source) {
		return index
	}
	if source[index] == '\'' || source[index] == '"' {
		quote := source[index]
		index++
		escaped := false
		for index < len(source) {
			if escaped {
				escaped = false
			} else if source[index] == '\\' {
				escaped = true
			} else if source[index] == quote {
				return index + 1
			}
			index++
		}
		return len(source)
	}
	if strings.HasPrefix(strings.ToLower(source[index:]), "string.fromcharcode") {
		open := strings.Index(source[index:], "(")
		if open >= 0 {
			return execCallEnd(source, index+open)
		}
	}
	if !isExecIdentifierStart(source[index]) {
		return index
	}
	index++
	for index < len(source) && isExecIdentifierPart(source[index]) {
		index++
	}
	return index
}

func normalizeExecCharsValue(value string, numeric execNumericBindings, controls execControlBindings) string {
	if len(value) < 2 {
		return value
	}
	if value[0] == '\'' || value[0] == '"' {
		content := value[1 : len(value)-1]
		code := int64(-1)
		if len(content) == 6 && content[0:2] == "\\u" {
			parsed, err := strconv.ParseInt(content[2:], 16, 64)
			if err == nil {
				code = parsed
			}
		} else if len(content) == 4 && content[0:2] == "\\x" {
			parsed, err := strconv.ParseInt(content[2:], 16, 64)
			if err == nil {
				code = parsed
			}
		} else if len([]rune(content)) == 1 {
			code = int64([]rune(content)[0])
		}
		if code == 3 || code == 26 || code == 28 {
			return "String.fromCharCode(0x03)"
		}
		return value
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "string.fromcharcode") {
		open := strings.Index(value, "(")
		if open >= 0 && strings.HasSuffix(value, ")") {
			if code, ok := execNumericExpression(value[open+1:len(value)-1], numeric); ok && (code == 3 || code == 26 || code == 28) {
				return "String.fromCharCode(0x03)"
			}
		}
		return value
	}
	if code, ok := controls[value]; ok && (code == 3 || code == 26 || code == 28) {
		return "String.fromCharCode(0x03)"
	}
	return value
}

func normalizeExecWriteStdinCall(call string, numeric execNumericBindings, controls execControlBindings) string {
	output, cursor := "", 0
	for {
		_, valueStart, found := execCharsProperty(call, cursor)
		if !found {
			return output + call[cursor:]
		}
		valueEnd := execCharsValueEnd(call, valueStart)
		if valueEnd <= valueStart {
			return output + call[cursor:]
		}
		rawValue := call[valueStart:valueEnd]
		leading := rawValue[:len(rawValue)-len(strings.TrimLeft(rawValue, " \t\r\n"))]
		value := strings.TrimLeft(rawValue, " \t\r\n")
		replacement := normalizeExecCharsValue(value, numeric, controls)
		output += call[cursor:valueStart] + leading + replacement
		cursor = valueEnd
	}
}

func normalizeExecToolInput(input string) string {
	numeric := collectExecNumericBindings(input)
	controls := collectExecControlBindings(input, numeric)
	output, cursor := "", 0
	for _, match := range execWriteStdinCall.FindAllStringIndex(input, -1) {
		start := match[0]
		if start < cursor {
			continue
		}
		open := strings.Index(input[start:match[1]], "(") + start
		end := execCallEnd(input, open)
		output += input[cursor:start] + normalizeExecWriteStdinCall(input[start:end], numeric, controls)
		cursor = end
	}
	return output + input[cursor:]
}

type toolIdentity struct {
	Name         string
	Namespace    string
	HasNamespace bool
}

type toolRecord struct {
	toolIdentity
	Kind             string
	Wire             string
	integerArguments *integerArgumentPlan
	nestedExecTool   string
}

// Codec translates only the current request's advertised client tools. Historical
// tools get stable wire names but are never added to the authorized catalog.
type Codec struct {
	byWire                 map[string]toolRecord
	byProviderAlias        map[string]toolRecord
	ambiguousProviderAlias map[string]bool
	byOriginal             map[toolIdentity]toolRecord
	wireIdentity           map[string]toolIdentity
	nativeTypes            map[string]bool
	choice                 string
	selected               *toolIdentity
	parallel               bool
	normalizeGLMControls   bool
	responseItemIDs        map[string]string
	usedResponseItemIDs    map[string]bool
	execDeclarations       map[toolIdentity]string
	nestedExec             map[string]toolRecord
}

// NewCodec translates an original Responses body exactly once at the NewAPI
// boundary. Opaque fields, explicit false/zero/null and numeric lexemes survive.
func NewCodec(body []byte) (*Codec, []byte, error) {
	return newCodec(body, true)
}

// NewFunctionToolCodec preserves custom and namespaced tools without applying
// GLM-specific execution compatibility to other providers.
func NewFunctionToolCodec(body []byte) (*Codec, []byte, error) {
	return newCodec(body, false)
}

// ProjectHistory applies this request's tool encoding to an authenticated
// history alternative without changing the advertised tools or live codec.
func (c *Codec) ProjectHistory(body []byte) ([]byte, error) {
	request, err := parseObject(body)
	if err != nil || c == nil {
		return nil, invalidRequest("Invalid history projection")
	}
	var items []json.RawMessage
	if common.Unmarshal(request["input"], &items) != nil || len(items) == 0 {
		return nil, invalidRequest("History projection needs an input array")
	}
	copyCodec := *c
	copyCodec.wireIdentity = make(map[string]toolIdentity, len(c.wireIdentity))
	for wire, identity := range c.wireIdentity {
		copyCodec.wireIdentity[wire] = identity
	}
	for index, item := range items {
		items[index], err = copyCodec.translateHistory(item)
		if err != nil {
			return nil, err
		}
	}
	request["input"], err = common.Marshal(items)
	if err != nil {
		return nil, err
	}
	out, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	return responsescompat.NormalizeRequestToolIDs(out)
}

func newCodec(body []byte, normalizeGLMControls bool) (*Codec, []byte, error) {
	request, err := parseObject(body)
	if err != nil {
		return nil, nil, invalidRequest("Responses request must be a JSON object")
	}
	codec := &Codec{byWire: map[string]toolRecord{}, byProviderAlias: map[string]toolRecord{}, ambiguousProviderAlias: map[string]bool{}, byOriginal: map[toolIdentity]toolRecord{},
		wireIdentity: map[string]toolIdentity{}, nativeTypes: map[string]bool{}, parallel: true, normalizeGLMControls: normalizeGLMControls,
		responseItemIDs: map[string]string{}, usedResponseItemIDs: map[string]bool{}}
	codec.execDeclarations = map[toolIdentity]string{}
	if value, exists := request["parallel_tool_calls"]; exists {
		if common.Unmarshal(value, &codec.parallel) != nil || isNull(value) {
			return nil, nil, invalidRequest("parallel_tool_calls must be a boolean")
		}
	}
	var tools []json.RawMessage
	if value, exists := request["tools"]; exists {
		if !isArray(value) || common.Unmarshal(value, &tools) != nil {
			return nil, nil, invalidRequest("tools must be an array")
		}
	}
	wireTools := make([]json.RawMessage, 0, len(tools))
	for _, raw := range tools {
		translated, visitErr := codec.translateTool(raw, toolIdentity{}, "")
		if visitErr != nil {
			return nil, nil, visitErr
		}
		wireTools = append(wireTools, translated...)
	}
	codec.installNestedExecTools()
	request["tools"], err = common.Marshal(wireTools)
	if err != nil {
		return nil, nil, err
	}
	if input, exists := request["input"]; exists && isArray(input) {
		var history []json.RawMessage
		if common.Unmarshal(input, &history) != nil {
			return nil, nil, invalidRequest("Invalid Responses history")
		}
		for index, item := range history {
			history[index], err = codec.translateHistory(item)
			if err != nil {
				return nil, nil, err
			}
		}
		request["input"], err = common.Marshal(history)
		if err != nil {
			return nil, nil, err
		}
	}
	if choice, exists := request["tool_choice"]; exists && !isNull(choice) {
		if common.GetJsonType(choice) == "string" {
			_ = common.Unmarshal(choice, &codec.choice)
			if codec.choice != "auto" && codec.choice != "none" && codec.choice != "required" {
				return nil, nil, invalidRequest("Invalid tool_choice")
			}
		} else {
			selector, choiceErr := parseObject(choice)
			if choiceErr != nil {
				return nil, nil, invalidRequest("Invalid tool_choice")
			}
			kind, _ := stringField(selector, "type")
			if kind == "function" || kind == "custom" {
				identity, identityErr := originalIdentity(selector)
				record, found := codec.byOriginal[identity]
				if identityErr != nil || !found || record.Kind != kind {
					return nil, nil, invalidRequest("tool_choice must identify an advertised tool")
				}
				codec.selected = &identity
				request["tool_choice"], err = common.Marshal(object{"type": rawString("function"), "name": rawString(record.Wire)})
				if err != nil {
					return nil, nil, err
				}
			} else if !codec.nativeTypes[kind] {
				return nil, nil, invalidRequest("tool_choice must identify an advertised tool")
			}
		}
	}
	outgoing, err := common.Marshal(request)
	if err == nil {
		outgoing, err = responsescompat.NormalizeRequestToolIDs(outgoing)
	}
	return codec, outgoing, err
}

func (c *Codec) translateTool(raw json.RawMessage, namespace toolIdentity, namespaceDescription string) ([]json.RawMessage, error) {
	tool, err := parseObject(raw)
	if err != nil {
		return nil, invalidRequest("Tool declaration must be an object")
	}
	kind, ok := stringField(tool, "type")
	if !ok || kind == "" {
		return nil, invalidRequest("Tool type is required")
	}
	if kind == "namespace" {
		name, named := stringField(tool, "name")
		var children []json.RawMessage
		if namespace.HasNamespace || !named || name == "" || !isArray(tool["tools"]) || common.Unmarshal(tool["tools"], &children) != nil {
			return nil, invalidRequest("Invalid tool namespace")
		}
		description, _ := stringField(tool, "description")
		result := make([]json.RawMessage, 0, len(children))
		for _, child := range children {
			items, childErr := c.translateTool(child, toolIdentity{Namespace: name, HasNamespace: true}, description)
			if childErr != nil {
				return nil, childErr
			}
			result = append(result, items...)
		}
		return result, nil
	}
	if kind != "function" && kind != "custom" {
		if namespace.HasNamespace {
			return nil, invalidRequest("Native provider tools cannot be placed in a client namespace")
		}
		c.nativeTypes[kind] = true
		if kind == "web_search_preview" || kind == "web_search_preview_2025_03_11" {
			c.nativeTypes["web_search"] = true
		}
		return []json.RawMessage{raw}, nil
	}
	name, named := stringField(tool, "name")
	if !named || name == "" {
		return nil, invalidRequest("Tool name must be a nonempty string")
	}
	identity := toolIdentity{Name: name, Namespace: namespace.Namespace, HasNamespace: namespace.HasNamespace}
	if _, duplicate := c.byOriginal[identity]; duplicate {
		return nil, invalidRequest("Duplicate tool identity")
	}
	wire, err := c.wireName(identity)
	if err != nil {
		return nil, err
	}
	record := toolRecord{toolIdentity: identity, Kind: kind, Wire: wire}
	if kind == "function" {
		record.integerArguments = compileIntegerArguments(tool["parameters"], 0)
	}
	c.byWire[wire], c.byOriginal[identity] = record, record
	if !c.normalizeGLMControls {
		c.addProviderAlias(record.Name, record)
		if record.HasNamespace {
			c.addProviderAlias(record.Namespace+"__"+record.Name, record)
		}
	}
	description, described := stringField(tool, "description")
	if !described {
		description = name
	}
	if kind == "custom" && name == "exec" {
		c.execDeclarations[identity] = description
	}
	if namespaceDescription != "" {
		description = namespaceDescription + "\n\n" + description
		tool["description"] = rawString(description)
	}
	delete(tool, "namespace")
	delete(tool, "defer_loading")
	tool["name"] = rawString(wire)
	if kind == "function" {
		if _, err := parseObject(tool["parameters"]); err != nil {
			return nil, invalidRequest("Function parameters must be a JSON Schema object")
		}
	} else {
		description += "\n\nPass the complete raw tool input in the input string. The client executes it using its original tool runtime."
		if format, formatErr := parseObject(tool["format"]); formatErr == nil {
			definition, _ := stringField(format, "definition")
			syntax, _ := stringField(format, "syntax")
			if definition != "" {
				description += "\n\nInput grammar (" + syntax + "):\n" + definition
			}
		}
		tool = object{"type": rawString("function"), "name": rawString(wire), "description": rawString(description),
			"parameters": json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}`)}
	}
	encoded, err := common.Marshal(tool)
	return []json.RawMessage{encoded}, err
}

func (c *Codec) translateHistory(raw json.RawMessage) (json.RawMessage, error) {
	if projected, handled, err := functionCollaborationHistory(raw); handled {
		return projected, err
	}
	item, err := parseObject(raw)
	if err != nil {
		return nil, invalidRequest("History item must be an object")
	}
	kind, _ := stringField(item, "type")
	if kind != "custom_tool_call" && kind != "function_call" && kind != "custom_tool_call_output" && kind != "function_call_output" {
		return raw, nil
	}
	callID, _ := stringField(item, "call_id")
	if callID == "" {
		return nil, invalidRequest("Historical tool item needs a call_id")
	}
	if kind == "custom_tool_call_output" {
		item["type"] = rawString("function_call_output")
		return common.Marshal(item)
	}
	if kind == "function_call_output" {
		return raw, nil
	}
	identity, err := originalIdentity(item)
	if err != nil {
		return nil, err
	}
	wire, err := c.wireName(identity)
	if err != nil {
		return nil, err
	}
	if kind == "custom_tool_call" {
		input, ok := stringField(item, "input")
		if !ok {
			return nil, invalidRequest("Historical custom input must be a string")
		}
		wrapper, marshalErr := common.Marshal(object{"input": rawString(input)})
		if marshalErr != nil {
			return nil, marshalErr
		}
		item["arguments"] = rawString(string(wrapper))
	} else if _, ok := stringField(item, "arguments"); !ok {
		return nil, invalidRequest("Historical function arguments must be JSON text")
	}
	delete(item, "namespace")
	delete(item, "input")
	item["type"], item["name"] = rawString("function_call"), rawString(wire)
	return common.Marshal(item)
}

// RestoreResponse validates the whole successful response before returning any
// executable completion. Provider failures/incomplete responses stay untouched.
func (c *Codec) RestoreResponse(body []byte) ([]byte, error) {
	response, err := parseObject(body)
	if err != nil {
		return nil, invalidCall("Response must be a JSON object")
	}
	if _, failed := unsuccessful(response); failed {
		return bytes.Clone(body), nil
	}
	status, _ := stringField(response, "status")
	if status != "" && status != "completed" {
		return nil, invalidCall("Response has no terminal status")
	}
	var output []json.RawMessage
	if !isArray(response["output"]) || common.Unmarshal(response["output"], &output) != nil {
		return nil, invalidCall("Response output must be an array")
	}
	seen := map[string]bool{}
	clientCalls, allCalls := 0, 0
	for index, raw := range output {
		item, itemErr := parseObject(raw)
		if itemErr != nil {
			return nil, invalidCall("Invalid response item")
		}
		kind, _ := stringField(item, "type")
		if kind == "function_call" {
			clientCalls++
			allCalls++
			restored, restoreErr := c.restoreItem(item, false)
			if restoreErr != nil {
				return nil, restoreErr
			}
			callID, _ := stringField(restored, "call_id")
			if seen[callID] {
				return nil, invalidCall("Duplicate tool call IDs")
			}
			seen[callID] = true
			identity, _ := originalIdentity(restored)
			if c.selected != nil && identity != *c.selected {
				return nil, invalidCall("Upstream did not honor the selected tool identity")
			}
			output[index], err = common.Marshal(restored)
			if err != nil {
				return nil, err
			}
		} else if kind == "custom_tool_call" {
			return nil, invalidCall("Unexpected native custom call bypasses the function envelope")
		} else if strings.HasSuffix(kind, "_call") {
			if !c.nativeTypes[strings.TrimSuffix(kind, "_call")] {
				return nil, invalidCall("Unadvertised provider tool call")
			}
			allCalls++
		}
	}
	if c.choice == "none" && allCalls > 0 || c.choice == "required" && allCalls == 0 || c.selected != nil && clientCalls == 0 {
		return nil, invalidCall("Upstream did not honor tool_choice")
	}
	if !c.parallel && clientCalls > 1 {
		return nil, invalidCall("Parallel tool calls were disabled")
	}
	response["output"], err = common.Marshal(output)
	if err != nil {
		return nil, err
	}
	return common.Marshal(response)
}

func (c *Codec) restoreItem(item object, partial bool) (object, error) {
	kind, _ := stringField(item, "type")
	if kind == "custom_tool_call" {
		return nil, invalidCall("Unexpected native custom call bypasses the function envelope")
	}
	if kind != "function_call" {
		return item, nil
	}
	wire, _ := stringField(item, "name")
	record, ok := c.responseToolRecord(wire)
	if !ok {
		return nil, invalidCall("Unadvertised function call")
	}
	delete(item, "namespace")
	item["name"] = rawString(record.Name)
	if record.HasNamespace {
		item["namespace"] = rawString(record.Namespace)
	}
	clientKind := "function_call"
	if record.Kind == "custom" {
		clientKind = "custom_tool_call"
	}
	if id, ok := stringField(item, "id"); ok {
		key := clientKind + "\x00" + id
		clientID, exists := c.responseItemIDs[key]
		if !exists {
			clientID = responsescompat.UniqueToolItemID(clientKind, id, c.usedResponseItemIDs)
			c.responseItemIDs[key] = clientID
		}
		item["id"] = rawString(clientID)
	}
	if partial {
		if record.integerArguments != nil {
			// Integer lexemes are reconciled with the complete successful call.
			item["arguments"] = rawString("")
		}
		if record.Kind == "custom" {
			delete(item, "arguments")
			item["type"], item["input"] = rawString("custom_tool_call"), rawString("")
		}
		return item, nil
	}
	callID, _ := stringField(item, "call_id")
	status, _ := stringField(item, "status")
	if callID == "" || status != "" && status != "completed" {
		return nil, invalidCall("Incomplete tool call")
	}
	arguments, ok := stringField(item, "arguments")
	if !ok {
		return nil, invalidCall("Function arguments must be JSON text")
	}
	args, err := parseObject([]byte(arguments))
	if err != nil && record.Kind == "custom" {
		// Some function-only providers repeat the custom envelope's input.
		// Recover only when every occurrence is the same string; ordinary
		// functions and conflicting tool commands retain strict rejection.
		if input, identical := repeatedCustomInput(arguments); identical {
			args, err = object{"input": rawString(input)}, nil
		}
	}
	if err != nil {
		return nil, invalidCall("Function arguments must be a complete JSON object")
	}
	if record.nestedExecTool != "" {
		input, wrapErr := nestedExecInput(record.nestedExecTool, args, arguments)
		if wrapErr != nil {
			return nil, wrapErr
		}
		args = object{"input": rawString(input)}
	}
	if record.Kind == "custom" {
		input, ok := stringField(args, "input")
		if len(args) != 1 || !ok {
			return nil, invalidCall("Custom wrapper requires exactly one input string")
		}
		delete(item, "arguments")
		if c.normalizeGLMControls && record.Name == "exec" && record.nestedExecTool == "" {
			input = normalizeExecToolInput(input)
		}
		item["type"], item["input"] = rawString("custom_tool_call"), rawString(input)
	} else if normalized := record.integerArguments.normalize([]byte(arguments)); string(normalized) != arguments {
		item["arguments"] = rawString(string(normalized))
	}
	return item, nil
}

// addProviderAlias accepts only names that were advertised in this request.
// Kiro-compatible function relays may return the original tool name instead
// of the deterministic wire name that this adapter sent upstream. A duplicate
// alias is left unusable so a provider cannot select an ambiguous tool.
func (c *Codec) addProviderAlias(alias string, record toolRecord) {
	if alias == "" || alias == record.Wire {
		return
	}
	if existing, found := c.byProviderAlias[alias]; found && existing.toolIdentity != record.toolIdentity {
		delete(c.byProviderAlias, alias)
		c.ambiguousProviderAlias[alias] = true
		return
	}
	if c.ambiguousProviderAlias[alias] {
		return
	}
	c.byProviderAlias[alias] = record
}

func (c *Codec) wireName(identity toolIdentity) (string, error) {
	namespace := "client"
	if identity.HasNamespace {
		namespace = identity.Namespace
	}
	wire := encodeWireName(namespace, identity.Name)
	if previous, found := c.wireIdentity[wire]; found && previous != identity {
		return "", invalidRequest("Tool wire name collision")
	}
	c.wireIdentity[wire] = identity
	return wire, nil
}

// This matches grok2codex's established name algorithm, including JavaScript's
// UTF-16 escaping and JSON.stringify identity for the long-name hash.
func encodeWireName(namespace, name string) string {
	var encoded strings.Builder
	for index, value := range []string{namespace, name} {
		if index > 0 {
			encoded.WriteString("__")
		}
		for _, unit := range utf16.Encode([]rune(value)) {
			if unit >= 'A' && unit <= 'Z' || unit >= 'a' && unit <= 'z' || unit >= '0' && unit <= '9' || unit == '_' || unit == '-' {
				encoded.WriteByte(byte(unit))
			} else {
				encoded.WriteString("_x" + strconv.FormatUint(uint64(unit), 16) + "_")
			}
		}
	}
	wire := encoded.String()
	startsSafe := wire[0] == '_' || wire[0] >= 'A' && wire[0] <= 'Z' || wire[0] >= 'a' && wire[0] <= 'z'
	if len(wire) <= 64 && startsSafe {
		return wire
	}
	pair, _ := common.Marshal([]string{namespace, name})
	var identity strings.Builder
	for index := 0; index < len(pair); index++ {
		if pair[index] == '\\' && index+1 < len(pair) {
			if index+5 < len(pair) && pair[index+1] == 'u' {
				if replacement, exists := map[string]string{"003c": "<", "003e": ">", "0026": "&", "2028": "\u2028", "2029": "\u2029"}[string(pair[index+2:index+6])]; exists {
					identity.WriteString(replacement)
					index += 5
					continue
				}
			}
			identity.Write(pair[index : index+2])
			index++
			continue
		}
		identity.WriteByte(pair[index])
	}
	digest := sha256.Sum256([]byte("grok2codex-wire-name-v1\x00" + identity.String()))
	if !startsSafe {
		wire = "tool_" + wire
	}
	if len(wire) > 31 {
		wire = wire[:31]
	}
	return wire + "_" + hex.EncodeToString(digest[:16])
}

func parseObject(raw []byte) (object, error) {
	if common.GetJsonType(raw) != "object" {
		return nil, fmt.Errorf("expected JSON object")
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(raw); err != nil {
		return nil, err
	}
	var result object
	err := common.Unmarshal(raw, &result)
	return result, err
}

func stringField(value object, key string) (string, bool) {
	raw, exists := value[key]
	if !exists || common.GetJsonType(raw) != "string" {
		return "", false
	}
	var result string
	err := common.Unmarshal(raw, &result)
	return result, err == nil
}

func originalIdentity(item object) (toolIdentity, error) {
	name, ok := stringField(item, "name")
	if !ok || name == "" {
		return toolIdentity{}, invalidRequest("Tool name must be a nonempty string")
	}
	result := toolIdentity{Name: name}
	if raw, exists := item["namespace"]; exists && !isNull(raw) {
		namespace, ok := stringField(item, "namespace")
		if !ok || namespace == "" {
			return result, invalidRequest("Invalid tool namespace")
		}
		result.Namespace, result.HasNamespace = namespace, true
	}
	return result, nil
}

func rawString(value string) json.RawMessage {
	// Marshal cannot fail for a Go string.
	raw, _ := common.Marshal(value)
	return raw
}

func isNull(value []byte) bool  { return bytes.Equal(bytes.TrimSpace(value), []byte("null")) }
func isArray(value []byte) bool { return common.GetJsonType(value) == "array" }

func unsuccessful(response object) (string, bool) {
	status, _ := stringField(response, "status")
	if raw, exists := response["error"]; exists && !isNull(raw) || status == "failed" {
		return "failed", true
	}
	if raw, exists := response["incomplete_details"]; exists && !isNull(raw) || status == "incomplete" {
		return "incomplete", true
	}
	return "", false
}

func sameCall(left, right object) bool {
	for _, key := range []string{"type", "name", "namespace", "call_id"} {
		leftValue, _ := stringField(left, key)
		rightValue, _ := stringField(right, key)
		if leftValue != rightValue {
			return false
		}
	}
	if kind, _ := stringField(left, "type"); kind == "custom_tool_call" {
		leftInput, _ := stringField(left, "input")
		rightInput, _ := stringField(right, "input")
		return leftInput == rightInput
	}
	leftArgs, _ := stringField(left, "arguments")
	rightArgs, _ := stringField(right, "arguments")
	var leftValue, rightValue any
	return common.DecodeJsonStrict([]byte(leftArgs), &leftValue) == nil && common.DecodeJsonStrict([]byte(rightArgs), &rightValue) == nil && reflect.DeepEqual(leftValue, rightValue)
}
