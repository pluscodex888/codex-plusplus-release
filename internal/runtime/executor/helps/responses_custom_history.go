package helps

import (
	"encoding/json"
	"strconv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ResponsesCustomToolHistoryForChat preserves completed freeform tool history
// at the Chat boundary. Chat has only function calls: the input is represented
// as one string argument, never parsed as JSON or executed again. This does not
// advertise additional tools or change the original Responses request.
func ResponsesCustomToolHistoryForChat(body []byte) ([]byte, error) {
	out := body
	for i, item := range gjson.GetBytes(body, "input").Array() {
		kind := item.Get("type").String()
		if kind != "custom_tool_call" && kind != "custom_tool_call_output" {
			continue
		}
		path := "input." + strconv.Itoa(i)
		var err error
		if kind == "custom_tool_call" {
			// JSON encoding is required even when the freeform input itself looks
			// like JSON; preserve its original bytes as a string value.
			args, errMarshal := json.Marshal(map[string]string{"input": item.Get("input").String()})
			if errMarshal != nil {
				return nil, errMarshal
			}
			out, err = sjson.SetBytes(out, path+".arguments", string(args))
			if err != nil {
				return nil, err
			}
			out, err = sjson.SetBytes(out, path+".type", "function_call")
		} else {
			out, err = sjson.SetBytes(out, path+".type", "function_call_output")
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
