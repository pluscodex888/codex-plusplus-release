package glmthirdparty

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const browserObservationMarker = "[Browser page observations]"
const browserSessionMarker = "[Browser session continuity]"
const browserSessionGuidance = browserSessionMarker + "\nFollow the documented first-call contract: perform only the browser entry call, and keep a tab handle that later calls need in a top-level declaration, not a declaration inside try/catch, a block, or a function. Inspect the returned state before the next action; do not combine a new tab creation with clicks based on an earlier tab's element indexes. If the binding or documentation is missing, use the documented documentation refresh instead of guessing APIs. For an explicitly selected browser such as iab, preserve that browser selection during recovery. Do not call global getState or listBrowsers to recover a known iab tab: this may enumerate unrelated browsers requiring different authentication. When available in the current documentation, use cua.listTabs({browser: \"iab\"}) to observe live IDs, and cua.getTab(observedId, {browser: \"iab\"}) with the observed string id. A navigation timeout does not prove a tab is gone, and a stale handle does not prove the whole browser is unavailable. Recover from fresh scoped observations before creating another tab. Preserve exact failures and close only tabs actually owned by this task."
const browserObservationGuidance = browserObservationMarker + "\nBrowser tab handles are remote proxies, not page metadata objects. Do not read tab.url or tab.title as properties: undefined values or serialized functions are not the current page address or title. After navigation, use the selected tab's documented observation API; when getAXState is documented, await tab.getAXState() and read the returned page URL and content. Do not infer the final URL from the clicked link alone because redirects may change it. A screenshot verifies only what is visible in that image. If the current URL cannot be observed, report it as unverified rather than treating an inferred destination as confirmed. Preserve the current browser binding and any real access error."

// Only this self-hosted gateway adapter adds the browser observation contract.
// Tool identities, schemas, history, choice, permissions and results stay intact.
func annotateBrowserObservations(raw json.RawMessage, namespace string) json.RawMessage {
	var tools []map[string]json.RawMessage
	if common.Unmarshal(raw, &tools) != nil {
		return raw // The ordinary codec remains responsible for invalid inputs.
	}
	changed := false
	for _, tool := range tools {
		name := rawString(tool["name"])
		if rawString(tool["type"]) == "namespace" && name == "mcp__cua_repl" && namespace == "" {
			children := annotateBrowserObservations(tool["tools"], name)
			if string(children) != string(tool["tools"]) {
				tool["tools"] = children
				changed = true
			}
			continue
		}
		if rawString(tool["type"]) != "function" || !(namespace == "mcp__cua_repl" && name == "js" || namespace == "" && (name == "mcp__cua_repl__js" || name == "mcp__cua_repl.js")) {
			continue
		}
		if len(tool["description"]) > 0 && common.GetJsonType(tool["description"]) != "string" {
			continue
		}
		description := rawString(tool["description"])
		updated := description
		if !strings.Contains(updated, browserObservationMarker) {
			updated += "\n\n" + browserObservationGuidance
		}
		if !strings.Contains(updated, browserSessionMarker) {
			updated += "\n\n" + browserSessionGuidance
		}
		if updated != description {
			tool["description"] = mustJSON(updated)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return mustJSON(tools)
}
