package common

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
)

// ServeStaticAssets preserves the portal index handling while serving nested
// application indexes directly. FileServer otherwise redirects index.html,
// which prevents exact-byte verification of independently deployed game assets.
func ServeStaticAssets(files static.ServeFileSystem) gin.HandlerFunc {
	fallback := static.Serve("/", files)
	var entryOnce sync.Once
	var gameEntry string
	return func(c *gin.Context) {
		name := c.Request.URL.Path
		if name == "/game/fishing/" && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
			entryOnce.Do(func() { gameEntry = latestFishingEntry(files) })
			if gameEntry != "" {
				c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
				c.Redirect(http.StatusTemporaryRedirect, gameEntry)
				c.Abort()
				return
			}
		}
		if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && name != "/index.html" && strings.HasSuffix(name, "/index.html") {
			file, err := files.Open(name)
			if err == nil {
				defer file.Close()
				info, statErr := file.Stat()
				if statErr == nil && !info.IsDir() {
					http.ServeContent(c.Writer, c.Request, info.Name(), info.ModTime(), file)
					c.Abort()
					return
				}
			}
		}
		fallback(c)
	}
}

var fishingVersionName = regexp.MustCompile(`^\d{8}T\d{6}Z-[a-f0-9]{12}$`)

// Releases are immutable, including old index files. The stable game directory
// redirects to the latest complete version within the verified static bundle.
func latestFishingEntry(files static.ServeFileSystem) string {
	const root = "/game/fishing/releases/"
	dir, err := files.Open(root)
	if err != nil {
		return ""
	}
	defer dir.Close()
	entries, err := dir.Readdir(-1)
	if err != nil {
		return ""
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
	for _, entry := range entries {
		if !entry.IsDir() || !fishingVersionName.MatchString(entry.Name()) {
			continue
		}
		index, err := files.Open(root + entry.Name() + "/index.html")
		if err != nil {
			continue
		}
		info, statErr := index.Stat()
		index.Close()
		if statErr == nil && !info.IsDir() && info.Size() > 0 {
			return root + entry.Name() + "/"
		}
	}
	return ""
}
