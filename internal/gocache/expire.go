package gocache

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"
)

// Expire empties the cache, keeping its directory, when none of its files has been dated for idle and no agent runs.
// While the term is not reached, it returns it in next; next is zero when there is nothing to wait for: cache missing
// or empty, emptied, or an agent at work, whose end is the occasion to ask again. It stops as soon as an agent enters:
// the go command creates the folders it needs each time it starts, so this agent finds a usable cache. A failure does
// not stop it: the first one is returned, with their number. File dates are real ones: they are compared with
// time.Now.
func (c *Cache) Expire(ctx context.Context, idle time.Duration) (next time.Time, err error) {
	c.mu.Lock()
	active, entries := c.active, c.entries
	c.mu.Unlock()
	if active > 0 {
		return time.Time{}, nil
	}
	if err := c.check(); errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	} else if err != nil {
		return time.Time{}, err
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return time.Time{}, err
	}
	defer root.Close()

	var failures failures
	units, _, err := scan(ctx, root, &failures)
	if err != nil {
		return time.Time{}, err
	}
	if len(units) == 0 {
		return time.Time{}, failures.err()
	}
	// The dates of the files and of the executables, not of the folders "xx": our own removals change those.
	var newest time.Time
	for _, u := range units {
		if u.used.After(newest) {
			newest = u.used
		}
	}
	if due := newest.Add(idle); time.Now().Before(due) {
		return due, failures.err()
	}
	content, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return time.Time{}, err
	}
	for _, entry := range content {
		if err := ctx.Err(); err != nil {
			return time.Time{}, err
		}
		entered, err := c.removeIfUnentered(root, entry.Name(), entries)
		failures.add(err)
		if entered {
			break
		}
		if err == nil && c.removed != nil {
			c.removed()
		}
	}
	return time.Time{}, failures.err()
}

// removeIfUnentered deletes one entry of the cache, unless an agent runs or has entered since entries was read; then
// entered is true. Both are read under the lock that Enter takes, held during the removal.
func (c *Cache) removeIfUnentered(root *os.Root, name string, entries int) (entered bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active > 0 || c.entries != entries {
		return true, nil
	}
	return false, root.RemoveAll(name)
}
