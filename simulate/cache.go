package simulate

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
)

type CacheStats struct {
	Hits           uint64 `json:"hits"`
	Misses         uint64 `json:"misses"`
	Evictions      uint64 `json:"evictions"`
	Entries        int    `json:"entries"`
	EstimatedBytes int    `json:"estimated_bytes"`
}

type cacheEntry struct {
	key     [32]byte
	program *PreparedProgram
	bytes   int
}

type preparation struct {
	done    chan struct{}
	program *PreparedProgram
	err     error
}

// ProgramCache is a process-local LRU for the fixed Prepare policy. Source
// identity is sufficient because it accepts no file imports or build options.
type ProgramCache struct {
	mu      sync.Mutex
	limit   int
	entries map[[32]byte]*list.Element
	pending map[[32]byte]*preparation
	lru     list.List
	stats   CacheStats
}

func NewProgramCache(maxEstimatedBytes int) *ProgramCache {
	return &ProgramCache{limit: maxEstimatedBytes, entries: make(map[[32]byte]*list.Element), pending: make(map[[32]byte]*preparation)}
}

func (c *ProgramCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

func (c *ProgramCache) Prepare(ctx context.Context, src string, bypass bool) (*PreparedProgram, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if len(src) == 0 || len(src) > MaxPreparedSource {
		return nil, false, fmt.Errorf("prepare: invalid source size")
	}
	if bypass || c.limit <= 0 {
		p, err := Prepare(src)
		return p, false, err
	}
	key := sha256.Sum256([]byte(src))
	c.mu.Lock()
	if entry := c.entries[key]; entry != nil {
		c.lru.MoveToFront(entry)
		c.stats.Hits++
		c.mu.Unlock()
		return entry.Value.(cacheEntry).program, true, nil
	}
	if pending := c.pending[key]; pending != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-pending.done:
			if pending.err == nil {
				c.mu.Lock()
				c.stats.Hits++
				c.mu.Unlock()
			}
			return pending.program, pending.err == nil, pending.err
		}
	}
	// Bound distinct concurrent preparations as well as retained entries.
	if len(c.pending) >= 8 {
		c.mu.Unlock()
		return nil, false, fmt.Errorf("prepare: cache busy")
	}
	pending := &preparation{done: make(chan struct{})}
	c.pending[key] = pending
	c.stats.Misses++
	c.mu.Unlock()
	p, err := Prepare(src)
	c.mu.Lock()
	pending.program, pending.err = p, err
	delete(c.pending, key)
	if err == nil {
		size := len(src)*4 + p.operations*512 + 1024
		if size <= c.limit {
			for c.stats.EstimatedBytes+size > c.limit {
				last := c.lru.Back()
				old := last.Value.(cacheEntry)
				delete(c.entries, old.key)
				c.lru.Remove(last)
				c.stats.EstimatedBytes -= old.bytes
				c.stats.Evictions++
			}
			c.entries[key] = c.lru.PushFront(cacheEntry{key, p, size})
			c.stats.EstimatedBytes += size
			c.stats.Entries = len(c.entries)
		}
	}
	close(pending.done)
	c.mu.Unlock()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, false, ctxErr
	}
	return p, false, err
}
