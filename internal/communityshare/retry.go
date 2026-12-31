package communityshare

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Errors deliberately omit request data and response bodies.
type deliveryError struct {
	status    int
	retryable bool
	retryAt   time.Time
}

func (e *deliveryError) Error() string {
	if e.status == 0 {
		return "community share request failed"
	}
	return fmt.Sprintf("community share endpoint returned HTTP %d", e.status)
}

func retryAfter(raw string, now time.Time) time.Time {
	raw = strings.TrimSpace(raw)
	if seconds, err := strconv.ParseUint(raw, 10, 64); err == nil {
		const max = time.Duration(1<<63 - 1)
		if seconds > uint64(max/time.Second) {
			return now.Add(max)
		}
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(raw); err == nil {
		if at.Before(now) {
			return now
		}
		return at
	}
	return time.Time{}
}

func responseError(status int, header string, now time.Time) error {
	retryable := status == http.StatusTooManyRequests || status == http.StatusRequestTimeout ||
		status == http.StatusBadGateway || status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout || status == http.StatusInternalServerError
	at := time.Time{}
	if retryable {
		at = retryAfter(header, now)
		if at.IsZero() && status == http.StatusTooManyRequests {
			// Match the ingress's bounded rate-limit window if advice is missing.
			at = now.Add(time.Minute)
		}
	}
	return &deliveryError{status: status, retryable: retryable, retryAt: at}
}

// DeliveryResult is safe to aggregate by Outcome and Attempts. CooldownUntil
// is used only in memory to avoid immediately sending another queued URL
// after a Retry-After response. It must not be logged with a job.
type DeliveryResult struct {
	Outcome       string
	Attempts      int
	CooldownUntil time.Time
}

type retryPolicy struct {
	now    func() time.Time
	wait   func(context.Context, time.Duration) bool
	jitter func() time.Duration
}

func waitContext(ctx context.Context, delay time.Duration) bool {
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Add(delay).Before(deadline) {
		return false
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}

// Deliver attempts at most three sends, respecting the caller's deadline.
// Every send must pass the caller's fresh Discord-source check.
func Deliver(ctx context.Context, notBefore time.Time, send func(context.Context) error, revalidate func(context.Context) bool) DeliveryResult {
	ctx, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	return deliver(ctx, notBefore, send, revalidate, retryPolicy{
		now:    time.Now,
		wait:   waitContext,
		jitter: func() time.Duration { return time.Duration(rand.IntN(401)+100) * time.Millisecond },
	})
}

func deliver(ctx context.Context, notBefore time.Time, send func(context.Context) error, revalidate func(context.Context) bool, p retryPolicy) DeliveryResult {
	result := DeliveryResult{Outcome: "retry_budget"}
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return result
		}
		delayed := notBefore.After(p.now())
		if delayed && !p.wait(ctx, notBefore.Sub(p.now())) {
			return result
		}
		if revalidate == nil || !revalidate(ctx) {
			result.Outcome = "source_changed_or_unavailable"
			return result
		}
		if ctx.Err() != nil {
			return result
		}
		result.Attempts++
		err := send(ctx)
		if err == nil {
			result.Outcome = "accepted"
			return result
		}
		var failure *deliveryError
		if !errors.As(err, &failure) || !failure.retryable {
			result.Outcome = "rejected"
			return result
		}
		// Do not retry a rate-limited job early, even if the Retry-After
		// delay is longer than this job's deadline. The next job also waits.
		now := p.now()
		notBefore = now.Add(time.Duration(1<<attempt) * 250 * time.Millisecond)
		if failure.retryAt.After(notBefore) {
			notBefore = failure.retryAt
		}
		notBefore = notBefore.Add(p.jitter())
		if !failure.retryAt.IsZero() {
			result.CooldownUntil = notBefore
		}
	}
	result.Outcome = "retry_exhausted"
	return result
}
