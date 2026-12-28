package poolwire

// These wire values intentionally match CLIProxyAPI's signed protocol. They
// are not model/channel configuration and carry no upstream credentials.
type Pool string

const (
	Owned   Pool = "owned"
	Virtual Pool = "virtual"
)

type Usage struct {
	Input            int64        `json:"input"`
	Output           int64        `json:"output"`
	CacheRead        int64        `json:"cache_read"`
	CacheWrite       int64        `json:"cache_write"`
	Cost             *float64     `json:"cost,omitempty"`
	WebSearch        int64        `json:"web_search,omitempty"`
	WebSearchPreview int64        `json:"web_search_preview,omitempty"`
	FileSearch       int64        `json:"file_search,omitempty"`
	Images           []ImageUsage `json:"images,omitempty"`
}

type ImageUsage struct {
	Quality string `json:"quality"`
	Size    string `json:"size"`
}
