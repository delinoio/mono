// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"context"
	"sync"
	"time"
)

// armedDeadlineContext is a context whose deadline budget starts when a test
// calls arm, not when the context is created, so fixture startup cannot
// consume the budget of the call under test. It also ends with its parent.
// It reports no Deadline, because no end time exists before arm.
type armedDeadlineContext struct {
	context.Context // the parent, for Deadline and Value
	done            chan struct{}
	once            sync.Once
	err             error // written before done closes
}

func newArmedDeadlineContext(parent context.Context) *armedDeadlineContext {
	c := &armedDeadlineContext{Context: parent, done: make(chan struct{})}
	context.AfterFunc(parent, func() { c.end(parent.Err()) })
	return c
}

// arm ends the context with context.DeadlineExceeded after budget.
func (c *armedDeadlineContext) arm(budget time.Duration) {
	time.AfterFunc(budget, func() { c.end(context.DeadlineExceeded) })
}

func (c *armedDeadlineContext) end(err error) {
	c.once.Do(func() {
		c.err = err
		close(c.done)
	})
}

func (c *armedDeadlineContext) Done() <-chan struct{} { return c.done }

func (c *armedDeadlineContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}
