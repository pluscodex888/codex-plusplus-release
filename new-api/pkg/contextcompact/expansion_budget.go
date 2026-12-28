package contextcompact

import "github.com/QuantumNous/new-api/common"

// ExpansionBudget bounds the canonical JSON array produced by an entire owned
// checkpoint expansion. Its zero value is ready to use. Item lengths are kept
// separately so authenticated replay coverage can replace a suffix without
// repeatedly serializing the accumulated history.
//
// The decoder authenticates and bounds one checkpoint before this accounting.
// At most one bounded decoded checkpoint may therefore exist beside the bounded
// accumulated output. This is a logical JSON byte bound, not a claim about Go
// heap size, which also includes decoded values and serialization buffers.
type ExpansionBudget struct {
	itemBytes int
	sizes     []int
}

func expansionArrayBytes(itemBytes, count int) int {
	if count == 0 {
		return 2
	}
	return 2 + itemBytes + count - 1
}

// ReplaceTail reserves replacement before the caller appends it to the output.
// covered must come from authenticated replay proof, and the caller must also
// confirm that this proof applies to its current output suffix. A failed check
// leaves the budget unchanged and must abort the entire expansion.
func (b *ExpansionBudget) ReplaceTail(covered int, replacement []Object) error {
	if b == nil || covered < 0 || covered > len(b.sizes) {
		return failure("context_compaction_invalid", "Invalid compaction expansion coverage")
	}
	keep := len(b.sizes) - covered
	nextBytes, nextCount := b.itemBytes, keep
	for _, size := range b.sizes[keep:] {
		nextBytes -= size
	}
	sizes := make([]int, 0)
	for _, item := range replacement {
		raw, err := common.Marshal(item)
		if err != nil {
			return err
		}
		// The accumulated size is already bounded. Check before adding the
		// current serialized item, avoiding overflow even on a 32-bit host.
		available := maxCheckpointBytes - expansionArrayBytes(nextBytes, nextCount)
		comma := 0
		if nextCount > 0 {
			comma = 1
		}
		if len(raw) > available-comma {
			return failure("context_compaction_invalid", "Expanded compaction history exceeds its size limit")
		}
		nextBytes += len(raw)
		nextCount++
		sizes = append(sizes, len(raw))
	}
	b.sizes = append(b.sizes[:keep], sizes...)
	b.itemBytes = nextBytes
	return nil
}
