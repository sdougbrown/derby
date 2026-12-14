// Package projectlock serializes Derby source and Git mutations per canonical project root.
package projectlock

import (
	"context"
	"sync"
)

var locks sync.Map

func With(root string, fn func() error) error {
	return WithContext(context.Background(), root, fn)
}

func WithContext(ctx context.Context, root string, fn func() error) error {
	value, _ := locks.LoadOrStore(root, make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case lock <- struct{}{}:
		defer func() { <-lock }()
		if err := ctx.Err(); err != nil {
			return err
		}
		return fn()
	}
}
