package compile

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/magnobit/quell/simulate"
)

type artifactEntry struct {
	key [32]byte
	raw []byte
}
type ArtifactCache struct {
	ready       chan struct{}
	limit, used int
	list        list.List
	entries     map[[32]byte]*list.Element
	stats       simulate.CacheStats
}

func NewArtifactCache(limit int) *ArtifactCache {
	return &ArtifactCache{ready: make(chan struct{}, 1), limit: limit, entries: make(map[[32]byte]*list.Element)}
}

// Compile caches emitted text and reports under the exact source and options.
// Profiles and compiler identity are immutable within the process.
func (c *ArtifactCache) Compile(ctx context.Context, source string, target Target, options CompileOptions, bypass bool) (result CompileResult, hit bool, stats simulate.CacheStats, err error) {
	if len(source) == 0 || len(source) > 64<<10 {
		return result, false, stats, fmt.Errorf("artifact source must be 1..65536 bytes")
	}
	if bypass || c.limit <= 0 {
		if err = ctx.Err(); err != nil {
			return
		}
		result, err = CompileWithOptionsContext(ctx, source, target, options)
		return
	}
	encoded, err := json.Marshal(struct {
		Source  string
		Target  Target
		Options CompileOptions
	}{source, target, options})
	if err != nil {
		return result, false, stats, err
	}
	key := sha256.Sum256(encoded)
	select {
	case <-ctx.Done():
		return result, false, stats, ctx.Err()
	case c.ready <- struct{}{}:
	}
	defer func() { stats = c.stats; <-c.ready }()
	if err = ctx.Err(); err != nil {
		return
	}
	if entry := c.entries[key]; entry != nil {
		c.list.MoveToFront(entry)
		err = json.Unmarshal(entry.Value.(artifactEntry).raw, &result)
		if cause := ctx.Err(); cause != nil {
			return CompileResult{}, false, stats, cause
		}
		c.stats.Hits++
		return result, true, stats, err
	}
	c.stats.Misses++
	result, err = CompileWithOptionsContext(ctx, source, target, options)
	if err != nil {
		return
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return result, false, stats, err
	}
	if err = ctx.Err(); err != nil {
		return CompileResult{}, false, stats, err
	}
	weight := len(raw) + 128
	if weight <= c.limit {
		for c.used+weight > c.limit {
			old := c.list.Back()
			value := old.Value.(artifactEntry)
			c.used -= len(value.raw) + 128
			delete(c.entries, value.key)
			c.list.Remove(old)
			c.stats.Evictions++
		}
		c.entries[key] = c.list.PushFront(artifactEntry{key, raw})
		c.used += weight
		c.stats.Entries = len(c.entries)
		c.stats.EstimatedBytes = c.used
	}
	return
}
