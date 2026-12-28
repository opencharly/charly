package main

import (
	"context"
	"errors"
	"sync/atomic"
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

// TestACallThatIsOverBeginsNoWork: its work would run on after it. A result that is there is given to it.
func TestACallThatIsOverBeginsNoWork(t *testing.T) {
	over, end := context.WithCancel(t.Context())
	end()
	var w sharedWork[string, int]
	var begun atomic.Int32
	one := func(context.Context) (int, error) { return int(begun.Add(1)), nil }
	if _, err := w.get(over, "a", one); !errors.Is(err, context.Canceled) {
		t.Errorf("%v, want canceled", err)
	}
	if n, err := w.get(t.Context(), "b", one); n != 1 || err != nil {
		t.Errorf("another call: %d, %v", n, err)
	}
	if n, err := w.get(over, "b", one); n != 1 || err != nil {
		t.Errorf("a result that is there: %d, %v", n, err)
	}
	if w.close(); begun.Load() != 1 {
		t.Errorf("%d works were begun, want one", begun.Load())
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

// TestOnlyAnErrorIsForgotten: work that forgets errors keeps a result as any other does.
func TestOnlyAnErrorIsForgotten(t *testing.T) {
	w := sharedWork[string, int]{forgetful: true}
	made := 0
	for i, want := range []int{0, 2, 2} {
		n, err := w.get(t.Context(), "k", func(context.Context) (int, error) {
			if made++; made == 1 {
				return 0, errors.New("broken")
			}
			return made, nil
		})
		if n != want || (err != nil) != (i == 0) {
			t.Errorf("call %d: %d, %v, want %d", i, n, err, want)
		}
	}
}

// TestAResultThatComesAfterItsLastCallIsKept: a plugin that is ready then runs, so it must be there to be stopped.
func TestAResultThatComesAfterItsLastCallIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w sharedWork[string, int]
		only, end := context.WithCancel(t.Context())
		go func() {
			if _, err := w.get(only, "k", func(ctx context.Context) (int, error) { <-ctx.Done(); return 1, nil }); !errors.Is(err, context.Canceled) {
				t.Errorf("the call that left: %v", err)
			}
		}()
		synctest.Wait()
		end()
		synctest.Wait()
		if n, err := w.get(t.Context(), "k", func(context.Context) (int, error) { return 2, nil }); n != 1 || err != nil {
			t.Errorf("%d, %v, want the result there is", n, err)
		}
		if all := w.close(); len(all) != 1 || all[0] != 1 {
			t.Errorf("the end has the results %v", all)
		}
	})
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
