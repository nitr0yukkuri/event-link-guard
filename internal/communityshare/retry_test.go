package communityshare

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestBoundedDeliveryAndRetryAfter(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	start := now
	var waits []time.Duration
	p := retryPolicy{
		now: func() time.Time { return now },
		wait: func(_ context.Context, d time.Duration) bool {
			waits = append(waits, d)
			now = now.Add(d)
			return true
		},
		jitter: func() time.Duration { return 200 * time.Millisecond },
	}
	calls, checks := 0, 0
	result := deliver(context.Background(), time.Time{}, func(context.Context) error {
		calls++
		switch calls {
		case 1:
			return responseError(http.StatusTooManyRequests, "60", now)
		case 2:
			return responseError(http.StatusServiceUnavailable, "", now)
		default:
			return nil
		}
	}, func(context.Context) bool { checks++; return true }, p)
	if result.Outcome != "accepted" || result.Attempts != 3 || checks != 3 {
		t.Fatalf("unexpected attempts/checks: %+v, %d", result, checks)
	}
	if len(waits) != 2 || waits[0] != 60200*time.Millisecond || waits[1] != 700*time.Millisecond {
		t.Fatalf("unexpected retry delays %v", waits)
	}
	if result.CooldownUntil.Before(start.Add(time.Minute)) {
		t.Fatal("rate-limit cooldown lost")
	}
}

func TestDeliveryMustRevalidateAndRejectPermanentErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		valid    func(int) bool
		attempts int
		outcome  string
	}{
		{"permanent", responseError(http.StatusForbidden, "", time.Now()), func(int) bool { return true }, 1, "rejected"},
		{"invalid response", errors.New("invalid"), func(int) bool { return true }, 1, "rejected"},
		{"retry cap", &deliveryError{retryable: true}, func(int) bool { return true }, 3, "retry_exhausted"},
		{"withdrawn source", &deliveryError{retryable: true}, func(n int) bool { return n == 1 }, 1, "source_changed_or_unavailable"},
		{"withdrawn before first send", &deliveryError{retryable: true}, func(int) bool { return false }, 0, "source_changed_or_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			p := retryPolicy{
				now: func() time.Time { return now },
				wait: func(_ context.Context, d time.Duration) bool { now = now.Add(d); return true },
				jitter: func() time.Duration { return 0 },
			}
			calls, checks := 0, 0
			r := deliver(context.Background(), time.Time{}, func(context.Context) error {
				calls++
				return tc.err
			}, func(context.Context) bool { checks++; return tc.valid(checks) }, p)
			if r.Attempts != tc.attempts || calls != tc.attempts || r.Outcome != tc.outcome {
				t.Fatalf("got %+v, sends %d", r, calls)
			}
		})
	}
}

func TestDeliveryDeadlineAndCooldown(t *testing.T) {
	now := time.Now()
	p := retryPolicy{
		now: func() time.Time { return now },
		wait: func(_ context.Context, _ time.Duration) bool { return false },
		jitter: func() time.Duration { return 0 },
	}
	r := deliver(context.Background(), time.Time{}, func(context.Context) error {
		return responseError(429, "3600", now)
	}, func(context.Context) bool { return true }, p)
	if r.Attempts != 1 || r.Outcome != "retry_budget" || r.CooldownUntil.Before(now.Add(time.Hour)) {
		t.Fatalf("long delay was not preserved: %+v", r)
	}
	r = deliver(context.Background(), r.CooldownUntil, func(context.Context) error {
		t.Fatal("must not send during cooldown")
		return nil
	}, func(context.Context) bool { return true }, p)
	if r.Attempts != 0 {
		t.Fatalf("sent during cooldown: %+v", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = Deliver(ctx, time.Time{}, func(context.Context) error {
		t.Fatal("sent after cancellation")
		return nil
	}, func(context.Context) bool { return true })
	if r.Attempts != 0 {
		t.Fatalf("sent after cancel: %+v", r)
	}
}

func TestRetryAfterDateAndMissingHeader(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	at := now.Add(5 * time.Minute)
	if got := retryAfter(at.Format(http.TimeFormat), now); !got.Equal(at) {
		t.Fatalf("date header: got %v want %v", got, at)
	}
	var e *deliveryError
	if !errors.As(responseError(429, "", now), &e) || !e.retryAt.Equal(now.Add(time.Minute)) {
		t.Fatal("missing 429 header must use documented conservative delay")
	}
}
