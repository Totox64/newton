package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"newton/internal/gocache"
	"newton/internal/runner"
)

// goCacheLimit is the maximum size of the Go build cache of all the agents together.
const goCacheLimit int64 = 20 << 30

// goCacheProtect is the age under which a cache file may be in use while an agent runs: Go dates a file it uses at
// most once an hour, and a command lasts maxCommand at most. The last term is a margin.
const goCacheProtect = maxCommand + time.Hour + 5*time.Minute

// newGoCache describes the cache reserved for the agents of this data directory.
func newGoCache(dataDir string, limit int64) *gocache.Cache {
	// Go refuses a relative GOCACHE.
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	return gocache.New(filepath.Join(dataDir, "go-cache"), limit, goCacheProtect)
}

// runAgent runs an agent with the reserved Go cache. Every run of an agent with tools goes through here.
func (e *Engine) runAgent(ctx context.Context, spec runner.Spec) (runner.Result, error) {
	leave, err := e.goCache.Enter()
	if err != nil {
		return runner.Result{}, fmt.Errorf("cache Go des agents : %w", err)
	}
	// Deferred, so that a panic does not leave the agent counted.
	defer leave()
	spec.Env = append(slices.Clip(spec.Env), "GOCACHE="+e.goCache.Dir())
	return e.d.Run(ctx, spec)
}
