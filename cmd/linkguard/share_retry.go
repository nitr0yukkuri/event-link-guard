package main

import (
	"context"
	"time"
)

// The retry queue stores only the same transient job metadata already in use.
// It is bounded and in-memory; it is not durable across process restarts.
type scheduledShare struct {
	job   shareJob
	ready time.Time
}

type shareRetryQueue struct {
	pending   chan scheduledShare
	slots     chan struct{}
	completed chan struct{}
	pace      time.Duration
}

func newShareRetryQueue(capacity int, pace time.Duration) *shareRetryQueue {
	return &shareRetryQueue{pending: make(chan scheduledShare, capacity), slots: make(chan struct{}, capacity), completed: make(chan struct{}, 1), pace: pace}
}

func (q *shareRetryQueue) schedule(ctx context.Context, job shareJob, delay time.Duration) bool {
	if ctx.Err() != nil || delay <= 0 || delay > 60*time.Second {
		return false
	}
	select {
	case q.slots <- struct{}{}:
	default:
		return false
	}
	job.retried = true
	select {
	case q.pending <- scheduledShare{job: job, ready: time.Now().Add(delay)}:
		return true
	case <-ctx.Done():
		<-q.slots
		return false
	}
}

// completedRetry acknowledges a dispatched retry only after its send attempt
// finished, allowing the scheduler to pace real attempts instead of enqueues.
func (q *shareRetryQueue) completedRetry(ctx context.Context) {
	select {
	case q.completed <- struct{}{}:
	case <-ctx.Done():
	}
}

// run keeps delayed retries off the sending worker. It spaces due retries so
// an entire burst does not immediately exhaust the same ingress window again.
func (q *shareRetryQueue) run(ctx context.Context, out chan<- shareJob) {
	waiting := make([]scheduledShare, 0, cap(q.slots))
	var next time.Time
	inFlight := false
	for {
		if inFlight {
			select {
			case <-ctx.Done():
				return
			case item := <-q.pending:
				waiting = append(waiting, item)
			case <-q.completed:
				<-q.slots
				inFlight = false
				next = time.Now().Add(q.pace)
			}
			continue
		}
		if len(waiting) == 0 {
			select {
			case <-ctx.Done():
				return
			case item := <-q.pending:
				waiting = append(waiting, item)
			}
			continue
		}
		first := 0
		for i := 1; i < len(waiting); i++ {
			if waiting[i].ready.Before(waiting[first].ready) {
				first = i
			}
		}
		ready := waiting[first].ready
		if next.After(ready) {
			ready = next
		}
		delay := time.Until(ready)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case item := <-q.pending:
				timer.Stop()
				waiting = append(waiting, item)
			case <-timer.C:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case item := <-q.pending:
			waiting = append(waiting, item)
		case out <- waiting[first].job:
			waiting = append(waiting[:first], waiting[first+1:]...)
			inFlight = true
		}
	}
}
