// Package gocache keeps the Go build cache reserved for the agents under a maximum size.
// It knows neither the tickets nor the database.
package gocache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"
)

// Cache is one Go build cache directory, shared by all the agents.
type Cache struct {
	dir   string
	limit int64 // maximum size in bytes
	// protect is the age under which a file is kept while an agent is running: it may be in use.
	protect time.Duration

	// mu is held for a short time only: by Enter, and by Trim around each single removal.
	mu     sync.Mutex
	active int // agents currently running
}

// New describes the cache in dir, an absolute path. Nothing is created before Enter.
func New(dir string, limit int64, protect time.Duration) *Cache {
	return &Cache{dir: dir, limit: limit, protect: protect}
}

// Dir is the directory to give as GOCACHE.
func (c *Cache) Dir() string { return c.dir }

// Limit is the maximum size of the cache, in bytes.
func (c *Cache) Limit() int64 { return c.limit }

// Active is the number of agents that entered and have not left.
func (c *Cache) Active() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

// Enter prepares the directory, readable by the user only, and counts one running agent.
// The returned function ends it; calling it again does nothing.
func (c *Cache) Enter() (leave func(), err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.prepare(); err != nil {
		return nil, err
	}
	c.active++
	return sync.OnceFunc(func() {
		c.mu.Lock()
		c.active--
		c.mu.Unlock()
	}), nil
}

func (c *Cache) prepare() error {
	if err := c.check(); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(c.dir, 0o700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return os.Chmod(c.dir, 0o700)
}

// check refuses a reserved directory that is a link: it would lead to files that are not the agents'.
func (c *Cache) check() error {
	fi, err := os.Lstat(c.dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s n'est pas un dossier (un lien n'est pas accepté)", c.dir)
	}
	return nil
}
