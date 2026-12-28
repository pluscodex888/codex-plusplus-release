package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

var errTeamPixels = errors.New("team_visual_pixel_input_invalid")
var teamPixelDefinitions = func() map[string]interface{} {
	v, e := teamPixelParse([]byte(teamVisualPixelSchemaJSON))
	if e != nil {
		panic(e)
	}
	return v.(map[string]interface{})
}()

func teamPixelParse(raw []byte) (interface{}, error) {
	var check interface{}
	if len(raw) == 0 || !teamFixedWriteUnicode(raw) || decodeTeamVerificationStrict(raw, &check) != nil {
		return nil, errTeamPixels
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value interface{}
	if d.Decode(&value) != nil {
		return nil, errTeamPixels
	}
	var normalize func(interface{}) (interface{}, error)
	normalize = func(v interface{}) (interface{}, error) {
		switch x := v.(type) {
		case json.Number:
			var n imageVerificationInteger
			if n.UnmarshalJSON([]byte(x)) != nil {
				return nil, errTeamPixels
			}
			return int64(n), nil
		case map[string]interface{}:
			for k, z := range x {
				n, e := normalize(z)
				if e != nil {
					return nil, e
				}
				x[k] = n
			}
		case []interface{}:
			for i, z := range x {
				n, e := normalize(z)
				if e != nil {
					return nil, e
				}
				x[i] = n
			}
		}
		return v, nil
	}
	return normalize(value)
}
func pixelMap(v interface{}) map[string]interface{}       { m, _ := v.(map[string]interface{}); return m }
func pixelText(m map[string]interface{}, k string) string { v, _ := m[k].(string); return v }
func pixelInt(m map[string]interface{}, k string) int64   { v, _ := m[k].(int64); return v }
func pixelShape(v interface{}, name string) error {
	return pixelShapeAt(v, pixelMap(teamPixelDefinitions[name]))
}
func pixelShapeAt(v interface{}, s map[string]interface{}) error {
	if len(s) == 0 {
		return errTeamPixels
	}
	if ref := pixelText(s, "$ref"); ref != "" {
		return pixelShape(v, ref[strings.LastIndex(ref, "/")+1:])
	}
	if union, ok := s["anyOf"].([]interface{}); ok {
		for _, q := range union {
			if pixelShapeAt(v, pixelMap(q)) == nil {
				return nil
			}
		}
		return errTeamPixels
	}
	if c, ok := s["const"]; ok && !reflect.DeepEqual(v, c) {
		return errTeamPixels
	}
	if values, ok := s["enum"].([]interface{}); ok {
		found := false
		for _, x := range values {
			found = found || reflect.DeepEqual(v, x)
		}
		if !found {
			return errTeamPixels
		}
	}
	switch pixelText(s, "type") {
	case "object":
		m, ok := v.(map[string]interface{})
		if !ok {
			return errTeamPixels
		}
		required := s["required"].([]interface{})
		if len(m) != len(required) {
			return errTeamPixels
		}
		props := pixelMap(s["properties"])
		for _, k := range required {
			if _, ok := m[k.(string)]; !ok {
				return errTeamPixels
			}
		}
		for k, x := range m {
			if pixelShapeAt(x, pixelMap(props[k])) != nil {
				return errTeamPixels
			}
		}
	case "array":
		a, ok := v.([]interface{})
		if !ok {
			return errTeamPixels
		}
		if min, ok := s["minItems"].(int64); ok && int64(len(a)) < min {
			return errTeamPixels
		}
		if max, ok := s["maxItems"].(int64); ok && int64(len(a)) > max {
			return errTeamPixels
		}
		if item, ok := s["items"]; ok {
			for _, x := range a {
				if pixelShapeAt(x, pixelMap(item)) != nil {
					return errTeamPixels
				}
			}
		}
	case "string":
		x, ok := v.(string)
		if !ok {
			return errTeamPixels
		}
		if min, ok := s["minLength"].(int64); ok && int64(len([]rune(x))) < min {
			return errTeamPixels
		}
		if max, ok := s["maxLength"].(int64); ok && int64(len([]rune(x))) > max {
			return errTeamPixels
		}
		if p := pixelText(s, "pattern"); p != "" {
			matched, e := regexp.MatchString(p, x)
			if e != nil || !matched {
				return errTeamPixels
			}
		}
	case "integer":
		x, ok := v.(int64)
		if !ok {
			return errTeamPixels
		}
		if min, ok := s["minimum"].(int64); ok && x < min {
			return errTeamPixels
		}
		if max, ok := s["maximum"].(int64); ok && x > max {
			return errTeamPixels
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return errTeamPixels
		}
	case "null":
		if v != nil {
			return errTeamPixels
		}
	}
	return nil
}
func pixelPath(value string) bool {
	if !validImageVerificationPath(value) {
		return false
	}
	for _, r := range value {
		if r >= 128 && r <= 159 {
			return false
		}
	}
	return true
}
func teamPixelBinding(body, digest string) (map[string]interface{}, error) {
	if len(body) > 32768 || !teamImageOperationKey(digest) || teamNativeDigest([]byte(body)) != digest {
		return nil, errTeamPixels
	}
	v, e := teamPixelParse([]byte(body))
	if e != nil || pixelShape(v, "binding") != nil {
		return nil, errTeamPixels
	}
	b := pixelMap(v)
	scope := pixelMap(b["scope"])
	spec := pixelMap(b["spec"])
	origin := pixelMap(b["spec_origin"])
	ref := pixelMap(b["reference"])
	actual := pixelMap(b["actual"])
	if len(pixelText(spec, "body")) > 16384 || teamNativeDigest([]byte(pixelText(spec, "body"))) != pixelText(spec, "sha256") || pixelText(origin, "input_ref") != "file:"+pixelText(spec, "path") || origin["context_receipt_id"] != actual["input_snapshot_id"] {
		return nil, errTeamPixels
	}
	s, e := teamPixelParse([]byte(pixelText(spec, "body")))
	if e != nil || pixelShape(s, "spec") != nil {
		return nil, errTeamPixels
	}
	sr := pixelMap(pixelMap(s)["reference"])
	sa := pixelMap(pixelMap(s)["actual"])
	for _, p := range []string{pixelText(spec, "path"), pixelText(ref, "path"), pixelText(actual, "path"), pixelText(sa, "path")} {
		if !pixelPath(p) {
			return nil, errTeamPixels
		}
	}
	if pixelText(sa, "source_task_key") != pixelText(actual, "task_key") || pixelText(sa, "path") != pixelText(actual, "path") || pixelText(scope, "task_id") == pixelText(actual, "task_id") || pixelText(scope, "role_key") == pixelText(actual, "role_key") || pixelInt(ref, "width")*pixelInt(ref, "height") > 16777216 {
		return nil, errTeamPixels
	}
	if n, e := strconv.ParseInt(pixelText(scope, "team_id"), 10, 64); e != nil || n <= 0 {
		return nil, errTeamPixels
	}
	for _, k := range []string{"source_run_id", "candidate_id", "state_id"} {
		if sr[k] != ref[k] {
			return nil, errTeamPixels
		}
	}
	rules := b["acceptance_rules"].([]interface{})
	target := pixelMap(b["review_target"])
	if pixelText(actual, "access") == "accepted_dependency" {
		if pixelText(scope, "role_key") != "lead_art" || b["review_target"] != nil || b["replay_origin"] != nil || len(rules) != 0 {
			return nil, errTeamPixels
		}
	} else {
		if pixelText(scope, "role_key") != "regression_testing" || target == nil || target["task_id"] == scope["task_id"] || target["role_key"] == scope["role_key"] {
			return nil, errTeamPixels
		}
		if b["replay_origin"] == nil {
			for _, k := range []string{"task_id", "role_key", "submission_id", "result_digest"} {
				if target[k] != actual[k] {
					return nil, errTeamPixels
				}
			}
			if target["source_bundle_digest"] != origin["source_bundle_digest"] || actual["acceptance_owner"] != "regression_testing" {
				return nil, errTeamPixels
			}
		} else if target["role_key"] != "lead_art" || target["task_id"] == actual["task_id"] {
			return nil, errTeamPixels
		}
	}
	for _, r := range rules {
		m := pixelMap(r)
		if m["spec_ref"] != origin["input_ref"] || m["spec_sha256"] != spec["sha256"] {
			return nil, errTeamPixels
		}
	}
	return b, nil
}
