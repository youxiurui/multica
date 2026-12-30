package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestProjectWatch(t *testing.T) {
	for _, reason := range []string{"expired", "revoked", "lead changed", "timeout"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			expiry := time.Now().Add(time.Hour)
			if reason == "expired" {
				expiry = time.Now().Add(-time.Second)
			}
			stop := watchProjectRun(ctx, cancel, expiry, 10*time.Millisecond, func() bool { return reason != "revoked" }, func(check context.Context) bool {
				if reason == "timeout" {
					<-check.Done()
				}
				return reason == "revoked" || reason == "expired"
			})
			defer stop()
			select {
			case <-ctx.Done():
				if !errors.Is(context.Cause(ctx), errProjectInterrupted) {
					t.Fatal(context.Cause(ctx))
				}
			case <-time.After(3 * time.Second):
				t.Fatal("run was not interrupted")
			}
			if t.Context().Err() != nil {
				t.Fatal("parent cancelled")
			}
		})
	}
}
func TestProjectWatchLateReply(t *testing.T) {
	old, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	next, end := context.WithCancelCause(t.Context())
	defer end(nil)
	entered := make(chan struct{})
	stop := watchProjectRun(old, cancel, time.Now().Add(time.Hour), time.Millisecond, func() bool { return true }, func(check context.Context) bool {
		close(entered)
		<-check.Done()
		return false
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no poll")
	}
	stop()
	if next.Err() != nil || old.Err() != nil {
		t.Fatal("late reply cancelled a completed or unrelated run")
	}
}
