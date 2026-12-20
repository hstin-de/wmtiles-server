package sched

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestSlotsGoToTheFirstModel(t *testing.T) {
	s := newSlots(1)
	ctx := context.Background()
	if !s.take(ctx, 5) {
		t.Fatal("a free slot was not given")
	}
	var order []int
	done := make(chan int)
	for _, rank := range []int{9, 2, 7} {
		go func() {
			s.take(ctx, rank)
			done <- rank
		}()
	}
	for {
		s.mu.Lock()
		n := len(s.waiting)
		s.mu.Unlock()
		if n == 3 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for range 3 {
		s.give()
		order = append(order, <-done)
	}
	if !slices.Equal(order, []int{2, 7, 9}) {
		t.Errorf("slots went to %v, want the lowest rank first", order)
	}
	s.give()
	if s.free != 1 {
		t.Errorf("%d slots free at the end, want 1", s.free)
	}

	s.take(ctx, 1)
	stop, cancel := context.WithCancel(ctx)
	gone := make(chan bool)
	go func() { gone <- s.take(stop, 3) }()
	cancel()
	if <-gone {
		t.Error("a slot was taken after the stop")
	}
	s.give()
	if s.free != 1 || len(s.waiting) != 0 {
		t.Errorf("%d free, %d waiting after a stop", s.free, len(s.waiting))
	}
}

func TestSlotsAreIdleWhenNoneIsHeld(t *testing.T) {
	s := newSlots(2)
	ctx := context.Background()
	if !s.idle() {
		t.Fatal("not idle before the first ingest")
	}
	s.take(ctx, 0)
	s.take(ctx, 1)
	s.give()
	if s.idle() {
		t.Error("idle while one ingest holds a slot")
	}
	s.give()
	if !s.idle() {
		t.Error("not idle after the last ingest gave its slot back")
	}
}
