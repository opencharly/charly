package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// TestASharedResultOutlivesTheCallThatAskedFirst: the first call ends before the result is there, and one that waits
// beside it gets it.
func TestASharedResultOutlivesTheCallThatAskedFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w sharedWork[string, int]
		first, end := context.WithCancel(t.Context())
		goOn, made := make(chan struct{}), 0
		produce := func(ctx context.Context) (int, error) {
			made++
			<-goOn
			return 7, ctx.Err()
		}
		go func() {
			if _, err := w.get(first, "k", produce); !errors.Is(err, context.Canceled) {
				t.Errorf("the ended call: %v", err)
			}
		}()
		synctest.Wait()
		go func() {
			if got, err := w.get(t.Context(), "k", produce); got != 7 || err != nil {
				t.Errorf("the second call gets %d, %v", got, err)
			}
		}()
		synctest.Wait()
		end()
		synctest.Wait()
		close(goOn)
		synctest.Wait()
		if got, err := w.get(t.Context(), "k", produce); got != 7 || err != nil || made != 1 {
			t.Errorf("a later call gets %d, %v, made %d times", got, err, made)
		}
	})
}

// TestSharedWorkEndsWithItsLastCall (D-PROTO-8), and leaves nothing: the next call begins it again.
func TestSharedWorkEndsWithItsLastCall(t *testing.T) {
	for want, start := range map[error]func(context.Context) (context.Context, context.CancelFunc){
		context.DeadlineExceeded: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Minute)
		},
		context.Canceled: func(ctx context.Context) (context.Context, context.CancelFunc) {
			call, end := context.WithCancel(ctx)
			time.AfterFunc(time.Minute, end)
			return call, end
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			var w sharedWork[string, int]
			began, ended := 0, 0
			produce := func(ctx context.Context) (int, error) {
				if began++; began == 2 {
					return 7, nil
				}
				select {
				case <-ctx.Done():
					ended++
				case <-time.After(time.Hour):
				}
				return 0, ctx.Err()
			}
			call, end := start(t.Context())
			defer end()
			if _, err := w.get(call, "k", produce); !errors.Is(err, want) {
				t.Errorf("the call ends with %v, want %v", err, want)
			}
			synctest.Wait()
			if ended != 1 {
				t.Errorf("%v: the work goes on for nobody", want)
			}
			if got, err := w.get(t.Context(), "k", produce); got != 7 || err != nil {
				t.Errorf("%v: the next call gets %d, %v", want, got, err)
			}
		})
	}
}

// TestAnErrorIsAResult: work that failed by itself is not begun again.
func TestAnErrorIsAResult(t *testing.T) {
	var w sharedWork[string, int]
	made := 0
	for range 2 {
		if _, err := w.get(t.Context(), "k", func(context.Context) (int, error) { made++; return 0, errors.New("broken") }); err == nil {
			t.Error("no error")
		}
	}
	if made != 1 {
		t.Errorf("made %d times", made)
	}
}

// TestSharedWorkHasTheTimeOfTheCallThatBeganIt (D-PROTO-8). One that has more time begins it again.
func TestSharedWorkHasTheTimeOfTheCallThatBeganIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w sharedWork[string, time.Duration]
		produce := func(ctx context.Context) (time.Duration, error) {
			deadline, bounded := ctx.Deadline()
			if !bounded {
				return 0, nil
			}
			left := time.Until(deadline)
			<-ctx.Done()
			return left, ctx.Err()
		}
		first, end := context.WithTimeout(t.Context(), time.Minute)
		defer end()
		firstEnd := make(chan error, 1)
		go func() {
			_, err := w.get(first, "k", produce)
			firstEnd <- err
		}()
		synctest.Wait()
		begin := time.Now()
		if left, err := w.get(t.Context(), "k", produce); left != 0 || err != nil || time.Since(begin) != time.Minute {
			t.Errorf("the second call gets %s, %v after %s", left, err, time.Since(begin))
		}
		if err := <-firstEnd; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the first call: %v", err)
		}
	})
}
