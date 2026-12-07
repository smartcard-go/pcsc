package pcsc

import "context"

// detach runs call, which cannot be interrupted, on its own goroutine and
// stops waiting for it when ctx ends. It then reports gaveUp with ctx's error,
// and hands what call returns, once it does, to late.
func detach[T any](ctx context.Context, call func() (T, error), late func(T, error)) (v T, gaveUp bool, err error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := call()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, false, r.err
	case <-ctx.Done():
		go func() {
			r := <-done
			late(r.v, r.err)
		}()
		return v, true, ctx.Err()
	}
}
