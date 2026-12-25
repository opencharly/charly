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
	synctest.Test(t, func(t *testing.T) {
		var w sharedWork[string, int]
		began, ended := 0, 0
		produce := func(ctx context.Context) (int, error) {
			if began++; began == 2 {
				return 7, nil
			}
			<-ctx.Done()
			ended++
			return 0, ctx.Err()
		}
		call, end := context.WithTimeout(t.Context(), time.Minute)
		defer end()
		if _, err := w.get(call, "k", produce); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the call whose time is over: %v", err)
		}
		synctest.Wait()
		if ended != 1 {
			t.Error("the work goes on for nobody")
		}
		if got, err := w.get(t.Context(), "k", produce); got != 7 || err != nil {
			t.Errorf("the next call gets %d, %v", got, err)
		}
	})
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
