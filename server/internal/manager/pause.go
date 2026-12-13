package manager

import (
	"context"
	"fmt"
	"time"

	"github.com/LNA-DEV/ytdlp-nfo-server/internal/scheduler"
)

// The user's pause is kept in the database, so a restart doesn't end it:
// the meta value is empty (not paused), pauseForever or the end of the
// pause in RFC 3339.
const (
	metaPause    = "pause"
	pauseForever = "forever"
	// MaxPauseMinutes is the longest pause with an end.
	MaxPauseMinutes = 365 * 24 * 60
)

// Pause interrupts all downloads and starts none for the given number of
// minutes, or until Resume if it is 0. Interrupted jobs go back into the
// queue and continue where they stopped. During a pause it changes its end.
func (m *Manager) Pause(ctx context.Context, minutes int) (scheduler.Status, error) {
	if minutes < 0 || minutes > MaxPauseMinutes {
		return scheduler.Status{}, fmt.Errorf("%w: minutes must be between 0 (until resumed) and %d", ErrInvalid, MaxPauseMinutes)
	}
	if m.shuttingDown() {
		return scheduler.Status{}, ErrShuttingDown
	}
	m.pauseMu.Lock()
	defer m.pauseMu.Unlock()
	var until time.Time
	value := pauseForever
	if minutes > 0 {
		// Whole seconds without the monotonic clock, as after a restart.
		until = time.Now().Add(time.Duration(minutes) * time.Minute).Truncate(time.Second)
		value = until.Format(time.RFC3339)
	}
	if err := m.Store.SetMeta(ctx, metaPause, value); err != nil {
		return scheduler.Status{}, err
	}
	m.Sched.PauseByUser(until)
	if minutes > 0 {
		m.logf("downloads paused until %s", until.Format("2006-01-02 15:04:05"))
	} else {
		m.logf("downloads paused until resumed")
	}
	return m.Sched.Status(), nil
}

// Resume ends the user's pause and the automatic one (low disk space).
func (m *Manager) Resume(ctx context.Context) error {
	m.pauseMu.Lock()
	defer m.pauseMu.Unlock()
	if err := m.Store.SetMeta(ctx, metaPause, ""); err != nil {
		return err
	}
	m.Sched.Resume()
	m.ClearWarning("disk")
	m.logf("downloads resumed")
	return nil
}

// restorePause applies the pause of the last run. It is called before the
// scheduler starts, so no job starts in between.
func (m *Manager) restorePause(ctx context.Context) error {
	value, err := m.Store.GetMeta(ctx, metaPause)
	if err != nil || value == "" {
		return err
	}
	if value == pauseForever {
		m.Sched.PauseByUser(time.Time{})
		m.logf("downloads are still paused until resumed")
		return nil
	}
	until, err := time.Parse(time.RFC3339, value)
	if err != nil {
		m.logf("ignoring the stored pause %q: %v", value, err)
		return nil
	}
	if time.Now().Before(until) {
		m.Sched.PauseByUser(until)
		m.logf("downloads are still paused until %s", until.Local().Format("2006-01-02 15:04:05"))
	}
	return nil
}
