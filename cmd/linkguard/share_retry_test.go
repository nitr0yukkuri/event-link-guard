package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"event-link-guard/internal/share"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestLongRetryDoesNotBlockOtherJobsAndRechecksMessage(t *testing.T) {
	const content = "https://events.example.net/a"
	job := shareJob{payload: share.Payload{ChannelID: "channel", URL: content}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(content))}
	q := newShareRetryQueue(2, 0)
	fetch := func(context.Context, string, string) (*discordgo.Message, error) {
		return &discordgo.Message{ID: "message", ChannelID: "channel", Content: content, Author: &discordgo.User{ID: "author"}}, nil
	}
	sends := 0
	send := func(context.Context, share.Payload) error {
		sends++
		if sends == 1 {
			return &share.RetryableError{Delay: 60 * time.Second}
		}
		return nil
	}
	wait := func(context.Context, time.Duration) error { return errors.New("long retry blocked worker") }
	start := time.Now()
	finished := make(chan error, 1)
	go func() { finished <- deliverShareJob(context.Background(), job, fetch, send, wait, q) }()
	select {
	case err := <-finished:
		if !errors.Is(err, errShareRetryScheduled) {
			t.Fatalf("expected scheduled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("scheduling blocked")
	}
	if err := deliverShareJob(context.Background(), job, fetch, send, wait, q); err != nil {
		t.Fatalf("next job blocked: %v", err)
	}
	item := <-q.pending
	if !item.job.retried || item.ready.Sub(start) < 60*time.Second {
		t.Fatal("retry was not delayed for the requested duration")
	}
	changed := func(context.Context, string, string) (*discordgo.Message, error) {
		return &discordgo.Message{ID: "message", ChannelID: "channel", Content: "edited", Author: &discordgo.User{ID: "author"}}, nil
	}
	if err := deliverShareJob(context.Background(), item.job, changed, send, wait, q); err == nil {
		t.Fatal("edited message was sent")
	}
	if sends != 2 {
		t.Fatalf("unexpected sends: %d", sends)
	}
}

func TestRetryIsNeverRescheduledAfterAnAttempt(t *testing.T) {
	const content = "https://events.example.net/a"
	job := shareJob{payload: share.Payload{ChannelID: "channel", URL: content}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(content))}
	fetch := func(context.Context, string, string) (*discordgo.Message, error) {
		return &discordgo.Message{ID: "message", ChannelID: "channel", Content: content, Author: &discordgo.User{ID: "author"}}, nil
	}
	q := newShareRetryQueue(2, 0)
	sends := 0
	send := func(context.Context, share.Payload) error {
		sends++
		if sends == 1 {
			return &share.RetryableError{Delay: time.Second}
		}
		return &share.RetryableError{Delay: 60 * time.Second}
	}
	if err := deliverShareJob(context.Background(), job, fetch, send, func(context.Context, time.Duration) error { return nil }, q); err == nil {
		t.Fatal("expected exhausted retry")
	}
	if sends != 2 || len(q.pending) != 0 {
		t.Fatalf("sends=%d pending=%d", sends, len(q.pending))
	}
	job.retried = true
	sends = 0
	if err := deliverShareJob(context.Background(), job, fetch, send, func(context.Context, time.Duration) error { t.Fatal("already retried"); return nil }, q); err == nil || sends != 1 || len(q.pending) != 0 {
		t.Fatalf("unexpected second retry: sends=%d err=%v", sends, err)
	}
}

func TestRetryQueueIsBoundedOrdersAndCancels(t *testing.T) {
	q := newShareRetryQueue(2, 10*time.Millisecond)
	if !q.schedule(context.Background(), shareJob{messageID: "later"}, 100*time.Millisecond) || !q.schedule(context.Background(), shareJob{messageID: "sooner"}, 20*time.Millisecond) {
		t.Fatal("could not schedule retries")
	}
	if q.schedule(context.Background(), shareJob{messageID: "overflow"}, time.Second) {
		t.Fatal("queue exceeded capacity")
	}
	if q.schedule(context.Background(), shareJob{}, 61*time.Second) {
		t.Fatal("accepted too long a delay")
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan shareJob)
	done := make(chan struct{})
	go func() { defer close(done); q.run(ctx, out) }()
	for _, expected := range []string{"sooner", "later"} {
		select {
		case got := <-out:
			if got.messageID != expected || !got.retried {
				t.Fatalf("expected %s, got %+v", expected, got)
			}
			q.completedRetry(ctx)
		case <-time.After(2 * time.Second):
			t.Fatal("retry was not dispatched")
		}
	}
	if !q.schedule(ctx, shareJob{messageID: "blocked"}, time.Millisecond) {
		t.Fatal("slot was not released")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop on cancellation")
	}
	if q.schedule(ctx, shareJob{}, time.Second) {
		t.Fatal("scheduled after cancellation")
	}
}

func TestRetryQueueCapacityUnderConcurrentEnqueue(t *testing.T) {
	const capacity = 8
	q := newShareRetryQueue(capacity, 0)
	results := make(chan bool, 100)
	for i := 0; i < 100; i++ {
		go func() { results <- q.schedule(context.Background(), shareJob{}, time.Second) }()
	}
	accepted := 0
	for i := 0; i < 100; i++ {
		if <-results {
			accepted++
		}
	}
	if accepted != capacity || len(q.slots) != capacity || len(q.pending) != capacity {
		t.Fatalf("accepted=%d slots=%d pending=%d", accepted, len(q.slots), len(q.pending))
	}
}

func TestRetryWaitsForCompletionBeforeDispatchingAnother(t *testing.T) {
	q := newShareRetryQueue(2, 10*time.Millisecond)
	if !q.schedule(context.Background(), shareJob{messageID: "first"}, time.Millisecond) || !q.schedule(context.Background(), shareJob{messageID: "second"}, time.Millisecond) {
		t.Fatal("schedule failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan shareJob, 2)
	done := make(chan struct{})
	go func() { defer close(done); q.run(ctx, out) }()
	select {
	case <-out:
	case <-time.After(time.Second):
		t.Fatal("first retry missing")
	}
	select {
	case <-out:
		t.Fatal("second retry dispatched before first completed")
	case <-time.After(25 * time.Millisecond):
	}
	if len(q.slots) != 2 {
		t.Fatalf("in-flight retry lost its slot: %d", len(q.slots))
	}
	q.completedRetry(ctx)
	select {
	case <-out:
	case <-time.After(time.Second):
		t.Fatal("second retry missing after completion")
	}
	q.completedRetry(ctx)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler failed to stop")
	}
}
