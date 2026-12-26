// SPDX-License-Identifier: AGPL-3.0-or-later

// Package jobs limits concurrent processes for an extractor instance.
package jobs

import "context"

// Slots is a semaphore. A nil channel allows unlimited jobs.
type Slots chan struct{}

func New(limit int) Slots {
	if limit == 0 {
		return nil
	}
	return make(Slots, limit)
}

// Run waits for a slot and releases it when the job returns.
func (s Slots) Run(ctx context.Context, job func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s != nil {
		select {
		case s <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		defer func() { <-s }()
	}
	return job()
}
