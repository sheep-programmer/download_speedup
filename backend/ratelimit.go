package main

import (
	"context"
	"sync"
)

// RateLimiter caps concurrent in-flight downloads per client IP and globally.
// When a cap is hit, callers BLOCK in Acquire until a slot frees up (or the
// request's context is cancelled), instead of being rejected with 429.
type RateLimiter struct {
	mu       sync.Mutex
	cond     *sync.Cond
	inflight map[string]int
}

func NewRateLimiter() *RateLimiter {
	rl := &RateLimiter{
		inflight: make(map[string]int),
	}
	rl.cond = sync.NewCond(&rl.mu)
	return rl
}

// Acquire blocks until an in-flight slot is available for key (capped at
// perKeyMax per-key and totalMax globally), or the context is cancelled.
// Returns a release func that MUST be called once the download finishes.
// Pass perKeyMax<=0 or totalMax<=0 to disable that cap.
func (r *RateLimiter) Acquire(ctx context.Context, key string, perKeyMax, totalMax int) (release func(), ok bool) {
	// Wake any cond.Wait() if ctx is cancelled so we can bail out.
	stopWatcher := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			r.mu.Lock()
			r.cond.Broadcast()
			r.mu.Unlock()
		case <-stopWatcher:
		}
	}()
	defer close(stopWatcher)

	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		if ctx.Err() != nil {
			return nil, false
		}
		total := 0
		for _, v := range r.inflight {
			total += v
		}
		canTotal := totalMax <= 0 || total < totalMax
		canKey := perKeyMax <= 0 || r.inflight[key] < perKeyMax
		if canTotal && canKey {
			r.inflight[key]++
			released := false
			return func() {
				r.mu.Lock()
				defer r.mu.Unlock()
				if released {
					return
				}
				released = true
				r.inflight[key]--
				if r.inflight[key] <= 0 {
					delete(r.inflight, key)
				}
				r.cond.Broadcast()
			}, true
		}
		r.cond.Wait()
	}
}
