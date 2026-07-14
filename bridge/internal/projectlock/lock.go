// Package projectlock serializes Derby source and Git mutations per canonical project root.
package projectlock

import "sync"

var locks sync.Map

func With(root string, fn func() error) error {
	value, _ := locks.LoadOrStore(root, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	return fn()
}
