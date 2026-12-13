package scheduler

import (
	"context"
	"testing"
	"time"
)

// pausable runs until released; interrupted by a pause it asks to be queued
// again, as the pipeline does. It reports whether it saw ErrPaused.
func pausable(release chan struct{}, started chan int64) RunFunc {
	return func(ctx context.Context, id int64) Outcome {
		started <- id
		select {
		case <-release:
			return Outcome{Kind: Finished}
		case <-ctx.Done():
			if context.Cause(ctx) == ErrPaused {
				return Outcome{Kind: Requeue}
			}
			return Outcome{Kind: Finished}
		}
	}
}

func TestPauseByUserInterruptsAndRequeues(t *testing.T) {
	release, started := make(chan struct{}), make(chan int64, 16)
	s := New(pausable(release, started), 2, nil, nil)
	s.Start(context.Background())
	defer s.Shutdown(context.Background())
	for i := int64(1); i <= 3; i++ {
		s.Enqueue(Job{ID: i, Pos: i})
	}
	waitFor(t, func() bool { return len(s.Status().Running) == 2 })
	s.PauseByUser(time.Time{})
	waitFor(t, func() bool { st := s.Status(); return len(st.Running) == 0 && st.Queued == 3 })
	if st := s.Status(); !st.Paused || st.PausedBy != PausedByUser || !st.PauseUntil.IsZero() {
		t.Fatalf("status = %+v", st)
	}

	// Starting one job by hand works during the pause, and changing the
	// end of the pause doesn't interrupt it.
	if !s.StartNow(3) {
		t.Fatal("StartNow failed")
	}
	s.PauseByUser(time.Now().Add(time.Hour))
	time.Sleep(20 * time.Millisecond)
	if st := s.Status(); len(st.Running) != 1 || st.Running[0] != 3 || st.PauseUntil.IsZero() {
		t.Fatalf("status = %+v", st)
	}

	for len(started) > 0 {
		<-started
	}
	s.Resume()
	waitFor(t, func() bool { return len(s.Status().Running) == 3 })
	if a, b := <-started, <-started; a+b != 3 { // jobs 1 and 2, in any order
		t.Fatalf("started %d and %d", a, b)
	}
	close(release)
	waitFor(t, func() bool { st := s.Status(); return len(st.Running) == 0 && st.Queued == 0 })
}

func TestPauseByUserEnds(t *testing.T) {
	release, started := make(chan struct{}), make(chan int64, 16)
	defer close(release)
	s := New(pausable(release, started), 1, nil, nil)
	s.Start(context.Background())
	defer s.Shutdown(context.Background())
	begin := time.Now()
	s.PauseByUser(begin.Add(100 * time.Millisecond))
	s.Enqueue(Job{ID: 1, Pos: 1})
	<-started
	if d := time.Since(begin); d < 100*time.Millisecond {
		t.Fatalf("started after %s", d)
	}
	if st := s.Status(); st.Paused || st.PausedBy != "" {
		t.Fatalf("status = %+v", st)
	}
}

// The automatic pause (low disk space) neither shortens the user's pause
// nor is ended by it.
func TestPausesAreIndependent(t *testing.T) {
	release, started := make(chan struct{}), make(chan int64, 16)
	defer close(release)
	s := New(pausable(release, started), 1, nil, nil)
	s.Start(context.Background())
	defer s.Shutdown(context.Background())
	s.PauseByUser(time.Time{})
	s.Enqueue(Job{ID: 1, Pos: 1})
	s.Pause("disk", time.Now().Add(20*time.Millisecond))
	time.Sleep(60 * time.Millisecond)
	if st := s.Status(); st.PausedBy != PausedByUser || len(st.Running) != 0 {
		t.Fatalf("the automatic pause ended the user's: %+v", st)
	}
	s.Pause("disk", time.Time{})
	s.PauseByUser(time.Now().Add(20 * time.Millisecond))
	waitFor(t, func() bool { return s.Status().PausedBy == PausedBySystem })
	if st := s.Status(); st.PauseReason != "disk" || len(st.Running) != 0 {
		t.Fatalf("the user's pause ended the automatic one: %+v", st)
	}
	s.Resume()
	<-started
}

// A job cancelled while the pause still interrupts it is not queued again.
func TestCancelDuringPauseInterrupt(t *testing.T) {
	stopping, finish := make(chan struct{}), make(chan struct{})
	s := New(func(ctx context.Context, id int64) Outcome {
		<-ctx.Done()
		close(stopping)
		<-finish // yt-dlp takes a moment to exit
		return Outcome{Kind: Requeue}
	}, 1, nil, nil)
	s.Start(context.Background())
	defer s.Shutdown(context.Background())
	s.Enqueue(Job{ID: 1, Pos: 1})
	waitFor(t, func() bool { return len(s.Status().Running) == 1 })
	s.PauseByUser(time.Time{})
	<-stopping
	done := s.Cancel(1, ErrDeleted)
	close(finish)
	<-done
	waitFor(t, func() bool { return len(s.Status().Running) == 0 })
	if st := s.Status(); st.Queued != 0 {
		t.Fatalf("the cancelled job is queued again: %+v", st)
	}
}
