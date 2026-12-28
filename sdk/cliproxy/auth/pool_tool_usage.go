package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/tidwall/gjson"
)

// The final physical request supplies explicit image dimensions when a
// successful upstream item omits its echo. This never counts advertised tools
// as executions and never invents values for auto/unspecified controls.
func (a *poolLeafUsageAccumulator) observeImageRequest(raw []byte) {
	var image gjson.Result
	count := 0
	for _, tool := range gjson.GetBytes(raw, "tools").Array() {
		if tool.Get("type").String() == "image_generation" {
			image, count = tool, count+1
		}
	}
	if count != 1 {
		return
	}
	switch quality := image.Get("quality").String(); quality {
	case "low", "medium", "high":
		a.imageQuality = quality
	}
	switch size := image.Get("size").String(); size {
	case "1024x1024", "1024x1536", "1536x1024":
		a.imageSize = size
	}
}

// Count execution items, not the advertised tool catalog. One item can occur in
// both output_item.done and the completed snapshot; its stable ID is counted once.
func (a *poolLeafUsageAccumulator) observeTools(root gjson.Result) {
	response := root.Get("response")
	if !response.IsObject() {
		response = root
	}
	for _, tool := range response.Get("tools").Array() {
		switch tool.Get("type").String() {
		case "web_search_preview", "web_search_preview_2025_03_11":
			a.searchPreview = true
		}
	}
	if root.Get("type").String() == "response.output_item.done" {
		a.observeToolItem(root.Get("item"), root.Get("output_index").String())
	}
	for index, item := range response.Get("output").Array() {
		a.observeToolItem(item, strconv.Itoa(index))
	}
}

func (a *poolLeafUsageAccumulator) observeToolItem(item gjson.Result, index string) {
	kind := item.Get("type").String()
	if kind != "web_search_call" && kind != "file_search_call" && kind != "image_generation_call" {
		return
	}
	if item.Get("status").String() != "completed" {
		return
	}
	id := item.Get("id").String()
	if id == "" {
		id = "index:" + index
	}
	digest := sha256.Sum256([]byte(kind + ":" + id))
	key := hex.EncodeToString(digest[:])
	if a.toolSeen[key] {
		// A terminal snapshot may add provider-resolved dimensions after an
		// earlier done event. Prefer those facts without counting another image.
		if at, ok := a.imageIndexes[key]; ok {
			if quality := item.Get("quality").String(); quality != "" {
				a.value.Images[at].Quality = quality
			}
			if size := item.Get("size").String(); size != "" {
				a.value.Images[at].Size = size
			}
		}
		return
	}
	if a.toolSeen == nil {
		a.toolSeen = make(map[string]bool)
	}
	if len(a.toolSeen) >= 512 {
		// Retain an invalid count rather than truncating and undercharging.
		a.value.WebSearch = 513
		return
	}
	a.toolSeen[key] = true
	switch kind {
	case "web_search_call":
		if a.searchPreview {
			a.value.WebSearchPreview++
		} else {
			a.value.WebSearch++
		}
	case "file_search_call":
		a.value.FileSearch++
	case "image_generation_call":
		quality, size := item.Get("quality").String(), item.Get("size").String()
		if quality == "" {
			quality = a.imageQuality
		}
		if size == "" {
			size = a.imageSize
		}
		if a.imageIndexes == nil {
			a.imageIndexes = make(map[string]int)
		}
		a.imageIndexes[key] = len(a.value.Images)
		a.value.Images = append(a.value.Images, poolrouting.ImageUsage{Quality: quality, Size: size})
	}
}
