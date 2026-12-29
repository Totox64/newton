// Package gocache keeps the Go build cache reserved for the agents under a maximum size, and empties it when it is
// no longer used.
// It knows neither the tickets nor the database.
package gocache

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cache is one Go build cache directory, shared by all the agents.
type Cache struct {
	dir   string
	limit int64 // maximum size in bytes
	// protect is the age under which a file is kept while an agent is running: it may be in use.
	protect time.Duration

	// mu is held for a short time only: by Enter, and by Trim and Expire around each single removal.
	mu      sync.Mutex
	active  int // agents currently running
	entries int // agents which have entered since the start

	removed func() // called after each removal, lock released (tests)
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
	c.entries++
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

// unit is what is removed at once: a file, or the whole directory of a cached executable.
type unit struct {
	path string // relative to the cache directory
	dir  bool
	size int64
	used time.Time
}

// Trim removes the least recently used files until the cache is at or under its limit, and returns the size left.
// While an agent runs, files used less than protect ago are kept, so the size left may stay above the limit.
// A failure does not stop it: the first one is returned, with their number. A missing directory is not an error.
// File dates are real ones: they are compared with time.Now.
func (c *Cache) Trim(ctx context.Context) (left int64, err error) {
	if err := c.check(); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	// Every access goes through root: nothing outside the directory can be reached, even through a link.
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()

	var failures failures
	units, total, err := scan(ctx, root, &failures)
	if err != nil {
		return total, err
	}
	if total > c.limit {
		slices.SortFunc(units, func(a, b unit) int {
			return cmp.Or(a.used.Compare(b.used), strings.Compare(a.path, b.path))
		})
		for _, u := range units {
			if total <= c.limit {
				break
			}
			if err := ctx.Err(); err != nil {
				return total, err
			}
			gone, err := c.remove(root, u)
			failures.add(err)
			if gone {
				total -= u.size
				if c.removed != nil {
					c.removed()
				}
			}
		}
	}
	return total, failures.err()
}

// remove deletes u unless a running agent may be using it; gone tells whether it no longer exists.
// The number of agents and the date are read again here, under the lock that Enter takes.
func (c *Cache) remove(root *os.Root, u unit) (gone bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fi, err := root.Lstat(u.path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if c.active > 0 && time.Since(fi.ModTime()) < c.protect {
		return false, nil
	}
	if u.dir {
		err = root.RemoveAll(u.path)
	} else {
		err = root.Remove(u.path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return err == nil, err
}

// scan lists what can be removed and the total size of the cache, without following links.
func scan(ctx context.Context, root *os.Root, failures *failures) (units []unit, total int64, err error) {
	executable := -1 // index in units of the executable directory being read
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var fi fs.FileInfo
		if err == nil {
			fi, err = d.Info()
		}
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				failures.add(err)
			}
			return nil
		}
		n := sizeOf(fi)
		total += n
		if executable >= 0 && strings.HasPrefix(name, units[executable].path+"/") {
			units[executable].size += n
			return nil
		}
		executable = -1
		switch {
		case d.IsDir():
			// Go keeps a cached executable in a directory "xx/…-d", which it dates as a whole.
			if len(path.Dir(name)) == 2 && strings.HasSuffix(name, "-d") {
				executable = len(units)
				units = append(units, unit{path: name, dir: true, size: n, used: fi.ModTime()})
			}
		case name != "README" && name != "trim.txt" && name != "testexpire.txt":
			units = append(units, unit{path: name, size: n, used: fi.ModTime()})
		}
		return nil
	})
	return units, total, err
}

// sizeOf is the larger of the length and the disk space: the limit then holds for du and du --apparent-size.
func sizeOf(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return max(fi.Size(), st.Blocks*512)
	}
	return fi.Size()
}

// failures keeps the first error and counts them.
type failures struct {
	first error
	n     int
}

func (f *failures) add(err error) {
	if err == nil {
		return
	}
	if f.n == 0 {
		f.first = err
	}
	f.n++
}

func (f *failures) err() error {
	if f.n == 0 {
		return nil
	}
	return fmt.Errorf("%d échec(s), dont : %w", f.n, f.first)
}
