package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// bindProjectedSummarySelection advances only an already authenticated selection
// across the server's history projection. It must be called at that boundary,
// never with a caller-supplied replacement history. Every selected item must
// retain its exact JSON values; a shortening projection may shift its index
// only when it has one unambiguous surviving match. Projection cannot authorize
// new sources. The admission snapshot, source revisions and immutable request stay
// unchanged. Restoring the selection isolates subsequent destination attempts.
func bindProjectedSummarySelection(c *gin.Context, userID int, before, after []byte) func() {
	restore := func() {}
	value, exists := c.Get(contextSummaryV2SelectionKey)
	selection, ok := value.(ContextSummaryV2Selection)
	if !exists || !ok || userID <= 0 || selection.UserID != userID || bytes.Equal(before, after) {
		return restore
	}
	digest := sha256.Sum256(before)
	if selection.InputSHA256 != hex.EncodeToString(digest[:]) {
		return restore
	}
	var oldItems, newItems []json.RawMessage
	if common.DecodeJsonStrict(before, &oldItems) != nil || common.DecodeJsonStrict(after, &newItems) != nil || len(newItems) > len(oldItems) {
		return restore
	}
	// A native checkpoint expansion is handled by authenticated re-admission,
	// not by this binder. On a shorter server projection, locate exact retained
	// sources instead of carrying stale positions into the summary planner.
	shifted := len(oldItems) != len(newItems)
	var projectedPositions map[[sha256.Size]byte]int
	if shifted {
		projectedPositions = make(map[[sha256.Size]byte]int, len(newItems))
		for i, item := range newItems {
			canonical, err := service.CanonicalContextSummaryItem(item)
			if err != nil {
				return restore
			}
			digest := sha256.Sum256(canonical)
			if _, exists := projectedPositions[digest]; exists {
				projectedPositions[digest] = -1
			} else {
				projectedPositions[digest] = i
			}
		}
	}
	next := selection
	next.Sources = append([]ContextSummaryV2Source(nil), selection.Sources...)
	next.Inherited = append([]contextSummaryV2Inherited(nil), selection.Inherited...)
	positions := make(map[int]int)
	rebind := func(index int, expected string) (int, string, bool) {
		if index < 0 || index >= len(oldItems) {
			return 0, "", false
		}
		oldHash := sha256.Sum256(oldItems[index])
		if expected != hex.EncodeToString(oldHash[:]) {
			return 0, "", false
		}
		oldCanonical, oldErr := service.CanonicalContextSummaryItem(oldItems[index])
		at := index
		if shifted && oldErr == nil {
			var found bool
			at, found = projectedPositions[sha256.Sum256(oldCanonical)]
			if !found {
				return 0, "", false
			}
		}
		if at < 0 || at >= len(newItems) {
			return 0, "", false
		}
		newCanonical, newErr := service.CanonicalContextSummaryItem(newItems[at])
		if oldErr != nil || newErr != nil || !bytes.Equal(oldCanonical, newCanonical) {
			return 0, "", false
		}
		positions[index] = at
		newHash := sha256.Sum256(newItems[at])
		return at, hex.EncodeToString(newHash[:]), true
	}
	for i := range next.Sources {
		at, hash, valid := rebind(next.Sources[i].InputIndex, next.Sources[i].ItemSHA256)
		if !valid {
			return restore
		}
		next.Sources[i].InputIndex, next.Sources[i].ItemSHA256 = at, hash
	}
	for i := range next.Inherited {
		at, hash, valid := rebind(next.Inherited[i].InputIndex, next.Inherited[i].ItemSHA256)
		if !valid {
			return restore
		}
		next.Inherited[i].InputIndex, next.Inherited[i].ItemSHA256 = at, hash
	}
	indices := make([]int, 0, len(positions))
	for index := range positions {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for i := 1; i < len(indices); i++ {
		if positions[indices[i-1]] >= positions[indices[i]] {
			return restore
		}
	}
	digest = sha256.Sum256(after)
	next.InputSHA256 = hex.EncodeToString(digest[:])
	SetContextSummaryV2Selection(c, next)
	return func() { c.Set(contextSummaryV2SelectionKey, value) }
}
