package main

import (
	"bytes"
	"errors"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var errTeamComposition = errors.New("team_visual_composition_input_invalid")
var teamCompositionDefinitions = func() map[string]interface{} {
	v, e := teamPixelParse([]byte(teamVisualCompositionSchemaJSON))
	if e != nil {
		panic(e)
	}
	return pixelMap(v)
}()

// The pinned schema has ASCII object keys and only safe integer numbers. Raw
// recipe text remains a string; its exact UTF-8 byte digest is independently checked.
func compositionCanonical(v interface{}) string {
	var b bytes.Buffer
	var write func(interface{})
	quote := func(s string) {
		b.WriteByte('"')
		for _, r := range s {
			switch r {
			case '"', '\\':
				b.WriteByte('\\')
				b.WriteRune(r)
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if r < 32 {
					b.WriteString(`\u`)
					b.WriteString("0000"[len(strconv.FormatInt(int64(r), 16)):])
					b.WriteString(strconv.FormatInt(int64(r), 16))
				} else {
					b.WriteRune(r)
				}
			}
		}
		b.WriteByte('"')
	}
	write = func(v interface{}) {
		switch x := v.(type) {
		case nil:
			b.WriteString("null")
		case bool:
			b.WriteString(strconv.FormatBool(x))
		case int64:
			b.WriteString(strconv.FormatInt(x, 10))
		case string:
			quote(x)
		case []interface{}:
			b.WriteByte('[')
			for i, z := range x {
				if i > 0 {
					b.WriteByte(',')
				}
				write(z)
			}
			b.WriteByte(']')
		case map[string]interface{}:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b.WriteByte('{')
			for i, k := range keys {
				if i > 0 {
					b.WriteByte(',')
				}
				quote(k)
				b.WriteByte(':')
				write(x[k])
			}
			b.WriteByte('}')
		}
	}
	write(v)
	return b.String()
}
func compositionPath(p, ext string) bool {
	return len(p) <= 512 && pixelPath(p) && strings.HasSuffix(p, ext)
}
func teamCompositionBinding(body, digest string) (map[string]interface{}, error) {
	if len(body) > 131072 || !teamImageOperationKey(digest) || teamNativeDigest([]byte(body)) != digest {
		return nil, errTeamComposition
	}
	v, e := teamPixelParse([]byte(body))
	if e != nil || compositionShape(v, "binding") != nil || compositionCanonical(v) != body {
		return nil, errTeamComposition
	}
	b := pixelMap(v)
	recipe := pixelMap(b["recipe"])
	origin := pixelMap(b["recipe_origin"])
	scope := pixelMap(b["scope"])
	canvas := pixelMap(b["canvas"])
	ref := pixelMap(b["reference"])
	raw := pixelText(recipe, "body")
	s, e := teamPixelParse([]byte(raw))
	if len(raw) > 32768 || e != nil || compositionShape(s, "recipe") != nil || teamNativeDigest([]byte(raw)) != recipe["sha256"] || !compositionPath(pixelText(recipe, "path"), ".json") || origin["input_ref"] != "file:"+pixelText(recipe, "path") || origin["context_receipt_id"] != scope["input_snapshot_id"] {
		return nil, errTeamComposition
	}
	r := pixelMap(s)
	if n, e := strconv.ParseInt(pixelText(scope, "team_id"), 10, 64); e != nil || n <= 0 {
		return nil, errTeamComposition
	}
	if !reflect.DeepEqual(r["canvas"], canvas) || r["output_path"] != b["output_path"] || !compositionPath(pixelText(b, "output_path"), ".png") || !compositionPath(pixelText(ref, "path"), ".png") || strings.EqualFold(pixelText(ref, "path"), pixelText(b, "output_path")) || pixelInt(canvas, "width")*pixelInt(canvas, "height") > 16777216 || ref["width"] != canvas["width"] || ref["height"] != canvas["height"] {
		return nil, errTeamComposition
	}
	for _, k := range []string{"source_run_id", "candidate_id", "state_id"} {
		if pixelMap(r["reference"])[k] != ref[k] {
			return nil, errTeamComposition
		}
	}
	layers := b["layers"].([]interface{})
	rlayers := r["layers"].([]interface{})
	if len(layers) != len(rlayers) {
		return nil, errTeamComposition
	}
	ids := map[string]bool{}
	var totalBytes, totalPixels int64
	for i, v := range layers {
		l := pixelMap(v)
		rl := pixelMap(rlayers[i])
		src := pixelMap(l["source"])
		o := pixelMap(src["origin"])
		clip := pixelMap(l["clip"])
		if pixelInt(l, "index") != int64(i) || ids[pixelText(l, "layer_id")] || l["layer_id"] != rl["layer_id"] || src["path"] != rl["path"] || o["task_key"] != rl["source_task_key"] || !compositionPath(pixelText(src, "path"), ".png") || strings.EqualFold(pixelText(src, "path"), pixelText(b, "output_path")) || o["task_id"] == scope["task_id"] || o["access"] == "assigned_review" && o["acceptance_owner"] != "lead_art" {
			return nil, errTeamComposition
		}
		ids[pixelText(l, "layer_id")] = true
		for _, k := range []string{"x", "y", "opacity", "clip"} {
			if !reflect.DeepEqual(l[k], rl[k]) {
				return nil, errTeamComposition
			}
		}
		if pixelInt(clip, "x")+pixelInt(clip, "width") > pixelInt(canvas, "width") || pixelInt(clip, "y")+pixelInt(clip, "height") > pixelInt(canvas, "height") || pixelInt(src, "width")*pixelInt(src, "height") > 16777216 {
			return nil, errTeamComposition
		}
		totalBytes += pixelInt(src, "size_bytes")
		totalPixels += pixelInt(src, "width") * pixelInt(src, "height")
	}
	if totalBytes > 268435456 || totalPixels > 67108864 {
		return nil, errTeamComposition
	}
	return b, nil
}

func compositionShape(v interface{}, name string) error {
	return compositionShapeAt(v, pixelMap(teamCompositionDefinitions[name]))
}
func compositionShapeAt(v interface{}, s map[string]interface{}) error {
	if len(s) == 0 {
		return errTeamComposition
	}
	if ref := pixelText(s, "$ref"); ref != "" {
		return compositionShape(v, ref[strings.LastIndex(ref, "/")+1:])
	}
	union, unionOK := s["oneOf"].([]interface{})
	if !unionOK {
		union, unionOK = s["anyOf"].([]interface{})
	}
	if unionOK {
		for _, q := range union {
			if compositionShapeAt(v, pixelMap(q)) == nil {
				return nil
			}
		}
		return errTeamComposition
	}
	if c, ok := s["const"]; ok && !reflect.DeepEqual(v, c) {
		return errTeamComposition
	}
	if values, ok := s["enum"].([]interface{}); ok {
		found := false
		for _, x := range values {
			found = found || reflect.DeepEqual(v, x)
		}
		if !found {
			return errTeamComposition
		}
	}
	switch pixelText(s, "type") {
	case "object":
		m, ok := v.(map[string]interface{})
		if !ok {
			return errTeamComposition
		}
		required := s["required"].([]interface{})
		if len(m) != len(required) {
			return errTeamComposition
		}
		props := pixelMap(s["properties"])
		for _, k := range required {
			if _, ok := m[k.(string)]; !ok {
				return errTeamComposition
			}
		}
		for k, x := range m {
			if compositionShapeAt(x, pixelMap(props[k])) != nil {
				return errTeamComposition
			}
		}
	case "array":
		a, ok := v.([]interface{})
		if !ok {
			return errTeamComposition
		}
		if min, ok := s["minItems"].(int64); ok && int64(len(a)) < min {
			return errTeamComposition
		}
		if max, ok := s["maxItems"].(int64); ok && int64(len(a)) > max {
			return errTeamComposition
		}
		if item, ok := s["items"]; ok {
			for _, x := range a {
				if compositionShapeAt(x, pixelMap(item)) != nil {
					return errTeamComposition
				}
			}
		}
	case "string":
		x, ok := v.(string)
		if !ok {
			return errTeamComposition
		}
		if min, ok := s["minLength"].(int64); ok && int64(len([]rune(x))) < min {
			return errTeamComposition
		}
		if max, ok := s["maxLength"].(int64); ok && int64(len([]rune(x))) > max {
			return errTeamComposition
		}
		if p := pixelText(s, "pattern"); p != "" {
			matched, e := regexp.MatchString(p, x)
			if e != nil || !matched {
				return errTeamComposition
			}
		}
	case "integer":
		x, ok := v.(int64)
		if !ok {
			return errTeamComposition
		}
		if min, ok := s["minimum"].(int64); ok && x < min {
			return errTeamComposition
		}
		if max, ok := s["maximum"].(int64); ok && x > max {
			return errTeamComposition
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return errTeamComposition
		}
	case "null":
		if v != nil {
			return errTeamComposition
		}
	}
	return nil
}
