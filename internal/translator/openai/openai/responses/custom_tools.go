package responses

import (
	"fmt"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/translator/clienttools"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Only a custom declaration from this request authorizes decoding the adapter
// envelope. A normal function called exec must retain its original arguments.
func isDeclaredCustomTool(request []byte, name, namespace string) bool {
	for _, tool := range gjson.GetBytes(request, "tools").Array() {
		if namespace == "" && tool.Get("type").String() == "custom" && tool.Get("name").String() == name {
			return true
		}
		if namespace != "" && tool.Get("type").String() == "namespace" && tool.Get("name").String() == namespace {
			for _, child := range tool.Get("tools").Array() {
				if child.Get("type").String() == "custom" && child.Get("name").String() == name {
					return true
				}
			}
		}
	}
	return false
}

func restoreResponsesCustomCalls(response, request []byte) ([]byte, string) {
	for index, item := range gjson.GetBytes(response, "output").Array() {
		if item.Get("type").String() != "function_call" || !isDeclaredCustomTool(request, item.Get("name").String(), item.Get("namespace").String()) {
			continue
		}
		args := gjson.Parse(item.Get("arguments").String())
		if !args.IsObject() || len(args.Map()) != 1 || args.Get("input").Type != gjson.String {
			return response, "Upstream returned an invalid custom-tool input envelope"
		}
		path := fmt.Sprintf("output.%d", index)
		response, _ = sjson.SetBytes(response, path+".type", "custom_tool_call")
		if id := clienttools.CustomCallItemID(item.Get("id").String(), item.Get("call_id").String()); id != "" {
			response, _ = sjson.SetBytes(response, path+".id", id)
		}
		response, _ = sjson.SetBytes(response, path+".input", args.Get("input").String())
		response, _ = sjson.DeleteBytes(response, path+".arguments")
	}
	return response, ""
}
