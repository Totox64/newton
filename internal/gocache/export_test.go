package gocache

// OnRemove calls f after each removal, once the lock is released.
func (c *Cache) OnRemove(f func()) { c.removed = f }
