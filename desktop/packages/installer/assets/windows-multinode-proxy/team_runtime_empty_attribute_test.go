package main

import "testing"

func TestTeamRuntimeMeasurementEmptyAttributeValue(t *testing.T) {
	cases := []struct {
		name  string
		attrs []any
		want  bool
	}{
		{"empty_value", []any{0, -1}, true},
		{"multiple_empty_values", []any{0, -1, 1, -1}, true},
		{"empty_name", []any{-1, 0}, false},
		{"below_empty_sentinel", []any{0, -2}, false},
		{"out_of_range_value", []any{0, 1000000}, false},
		{"out_of_range_name", []any{1000000, 0}, false},
		{"null_value", []any{0, nil}, false},
		{"fractional_value", []any{0, 1.5}, false},
		{"odd_attribute_columns", []any{0, -1, 0}, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := runtimeMeasurementFixture(t)
			nodes := runtimeMeasurementDocument(f)["nodes"].(map[string]any)
			types := nodes["nodeType"].([]any)
			attrs := nodes["attributes"].([]any)
			found := false
			for i, typ := range types {
				if typ.(float64) == 1 {
					attrs[i] = test.attrs
					found = true
					break
				}
			}
			if !found {
				t.Fatal("fixture needs an element")
			}
			err := validateTeamRuntimeDOM(runtimeMeasurementJSON(t, f), 6)
			if (err == nil) != test.want {
				t.Fatalf("valid=%v error=%v", test.want, err)
			}
		})
	}
}
