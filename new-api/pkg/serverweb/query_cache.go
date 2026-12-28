package serverweb

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// WithQueryCache serves cache-only requests without invoking the live executor.
// The caller owns tenant/thread isolation, expiry and bounded storage. Live
// requests still fetch fresh results; only successful nonempty results replace
// a cached entry. A cache-write failure cannot turn a completed read into a retry.
func WithQueryCache(execute func(context.Context, Query) ([]Page, error),
	load func(string) ([]Page, bool, error), save func(string, []Page) error,
	writeError func(error)) func(context.Context, Query) ([]Page, error) {
	return func(ctx context.Context, q Query) ([]Page, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		domains := append([]string{}, q.Domains...)
		for i := range domains {
			domains[i] = strings.ToLower(domains[i])
		}
		sort.Strings(domains)
		fields := Object{"action": q.Action, "query": q.Query,
			"url": q.URL, "domains": domains, "context_size": q.ContextSize}
		if q.Action == "find" {
			fields["pattern"] = q.Pattern
		}
		identity, err := common.Marshal(fields)
		if err != nil {
			return nil, err
		}
		key := fmt.Sprintf("query:v1:%x", sha256.Sum256(identity))
		if q.CacheOnly {
			pages, found, err := load(key)
			if err != nil {
				return nil, err
			}
			if !found || len(pages) == 0 {
				return nil, fmt.Errorf("server web cache-only miss; live access is disabled")
			}
			return pages, nil
		}
		pages, err := execute(ctx, q)
		if err == nil && len(pages) > 0 {
			if cacheErr := save(key, pages); cacheErr != nil && writeError != nil {
				writeError(cacheErr)
			}
		}
		return pages, err
	}
}
