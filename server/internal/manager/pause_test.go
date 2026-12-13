package manager

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/LNA-DEV/ytdlp-nfo-server/internal/config"
	"github.com/LNA-DEV/ytdlp-nfo-server/internal/scheduler"
	"github.com/LNA-DEV/ytdlp-nfo-server/internal/store"
	"github.com/LNA-DEV/ytdlp-nfo-server/internal/testutil/scenario"
)

func (w *world) pause(minutes int) {
	w.t.Helper()
	if _, err := w.m.Pause(context.Background(), minutes); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) resume() {
	w.t.Helper()
	if err := w.m.Resume(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

// waitIdle waits until the pause has interrupted every run.
func (w *world) waitIdle() {
	w.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for len(w.m.Sched.Status().Running) > 0 {
		if time.Now().After(deadline) {
			w.t.Fatal("jobs still running")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A pause interrupts a running download and keeps its work dir; the job
// waits in the queue without using up a retry and continues on resume.
func TestPauseAndResumeDownload(t *testing.T) {
	v := vid("pz", "Pause")
	v.Download = []scenario.Behavior{{Hang: true, WritePart: true}, {}}
	w := newWorld(t, &scenario.Scenario{Videos: map[string]scenario.Video{"pz": v, "nx": vid("nx", "Next")}})
	m := w.start()
	j := w.submit(scenario.VideoPrefix+"pz", config.OptionsRequest{})
	waitItemState(t, m, j.ID, store.ItemDownloading)
	time.Sleep(100 * time.Millisecond)
	w.pause(0)
	w.waitIdle()
	j = w.wait(j.ID, store.JobQueued)
	if it := w.items(j.ID)[0]; it.State != store.ItemPending || it.Attempts != 0 {
		t.Fatalf("item %s after %d attempts", it.State, it.Attempts)
	}
	next := w.submit(scenario.VideoPrefix+"nx", config.OptionsRequest{})
	time.Sleep(100 * time.Millisecond)
	if n := w.calls("download-pz") + w.calls("download-nx"); n != 1 {
		t.Fatalf("%d downloads while paused", n)
	}
	w.resume()
	for _, id := range []int64{j.ID, next.ID} {
		if got := w.wait(id, store.JobCompleted, store.JobFailed); got.State != store.JobCompleted {
			t.Fatalf("%s\n%s", got.State, w.log(id))
		}
	}
	if !strings.Contains(w.log(j.ID), "--- Paused;") {
		t.Fatalf("pause not logged:\n%s", w.log(j.ID))
	}
}

// Both kinds of pause outlive a restart; one that ended meanwhile doesn't.
func TestPauseSurvivesRestart(t *testing.T) {
	w := newWorld(t, &scenario.Scenario{Videos: map[string]scenario.Video{"ps": vid("ps", "Persist")}})
	m := w.start()
	w.pause(0)
	j := w.submit(scenario.VideoPrefix+"ps", config.OptionsRequest{})
	w.stop()

	m = w.start()
	if st := m.Sched.Status(); st.PausedBy != scheduler.PausedByUser || !st.PauseUntil.IsZero() {
		t.Fatalf("after restart: %+v", st)
	}
	w.pause(30)
	until := m.Sched.Status().PauseUntil
	if d := time.Until(until); d < 29*time.Minute || d > 30*time.Minute {
		t.Fatalf("paused for %s", d)
	}
	w.stop()

	m = w.start()
	if st := m.Sched.Status(); st.PausedBy != scheduler.PausedByUser || !st.PauseUntil.Equal(until) {
		t.Fatalf("after restart: %+v, want until %s", st, until)
	}
	if j, _ := m.Store.GetJob(context.Background(), j.ID); j.State != store.JobQueued {
		t.Fatalf("job is %s while paused", j.State)
	}
	if err := m.Store.SetMeta(context.Background(), metaPause, time.Now().Add(-time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	w.stop()

	m = w.start()
	if st := m.Sched.Status(); st.Paused {
		t.Fatalf("after its end: %+v", st)
	}
	w.wait(j.ID, store.JobCompleted)
	w.pause(0)
	w.resume()
	w.stop()
	if st := w.start().Sched.Status(); st.Paused {
		t.Fatalf("after resume: %+v", st)
	}
}

func TestPauseValidation(t *testing.T) {
	w := newWorld(t, &scenario.Scenario{Videos: map[string]scenario.Video{}})
	m := w.start()
	for _, n := range []int{-1, MaxPauseMinutes + 1} {
		if _, err := m.Pause(context.Background(), n); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%d minutes: %v", n, err)
		}
	}
	if m.Sched.Status().Paused {
		t.Fatal("paused by an invalid request")
	}
}

// A job that is cancelled or deleted during a pause doesn't come back.
func TestCancelWhilePaused(t *testing.T) {
	sc := &scenario.Scenario{Videos: map[string]scenario.Video{}}
	for _, id := range []string{"c1", "c2"} {
		v := vid(id, "Paused "+id)
		v.Download = []scenario.Behavior{{Hang: true, WritePart: true}}
		sc.Videos[id] = v
	}
	w := newWorld(t, sc)
	m := w.start()
	a := w.submit(scenario.VideoPrefix+"c1", config.OptionsRequest{})
	b := w.submit(scenario.VideoPrefix+"c2", config.OptionsRequest{})
	waitItemState(t, m, a.ID, store.ItemDownloading)
	waitItemState(t, m, b.ID, store.ItemDownloading)
	w.pause(0) // not waiting: the runs may still be stopping
	if _, err := m.Cancel(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	w.resume()
	w.waitIdle()
	if st := m.Sched.Status(); st.Queued != 0 || st.Waiting != 0 {
		t.Fatalf("status = %+v", st)
	}
	if j, _ := m.Store.GetJob(context.Background(), a.ID); j.State != store.JobCancelled {
		t.Fatalf("cancelled job is %s", j.State)
	}
}

// Pauses at arbitrary points of the pipeline neither lose nor repeat a
// video, and nothing incomplete gets into the library.
func TestPauseAnywhere(t *testing.T) {
	const n = 8
	sc := &scenario.Scenario{Videos: map[string]scenario.Video{}, Playlists: map[string]scenario.Playlist{}}
	var ids []string
	for i := range n {
		v := vid(fmt.Sprintf("pa%d", i), fmt.Sprintf("Any %d", i))
		v.Download = []scenario.Behavior{{SleepMs: 30}}
		sc.Videos[v.ID] = v
		ids = append(ids, v.ID)
	}
	sc.Playlists["any"] = scenario.Playlist{ID: "any", Title: "Any", Entries: ids}
	w := newWorld(t, sc)
	m := w.start()
	j := w.submit(scenario.PlaylistPrefix+"any", config.OptionsRequest{})
	for i := range 40 {
		time.Sleep(time.Duration(rand.IntN(60+10*i)) * time.Millisecond) // longer gaps later, so it gets on
		w.pause(i % 2)
		if i%3 == 0 {
			w.waitIdle()
		}
		w.resume()
		if got, _ := m.Store.GetJob(context.Background(), j.ID); got.State.Terminal() {
			break
		}
	}
	if got := w.wait(j.ID, store.JobCompleted, store.JobPartial, store.JobFailed); got.State != store.JobCompleted || got.Counts.Done != n {
		t.Fatalf("%s, %+v\n%s", got.State, got.Counts, w.log(j.ID))
	}
	media := 0
	for _, f := range w.libFiles() {
		if strings.HasSuffix(f, ".mkv") || strings.HasSuffix(f, ".mp4") {
			media++
		}
		if strings.Contains(f, ".part") || strings.Contains(f, ".staging") {
			t.Errorf("left behind: %s", f)
		}
	}
	if media != n {
		t.Fatalf("%d media files: %v", media, w.libFiles())
	}
	if keys, _ := m.Store.AllArchiveKeys(context.Background()); len(keys) != n {
		t.Fatalf("archive: %v", keys)
	}
}
