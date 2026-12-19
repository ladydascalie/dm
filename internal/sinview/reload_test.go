package sinview

// /reload is the mid-session door to the skill directories: the operator
// installs a skill while the frame is open, types /reload, and the notice says
// what arrived and what left. The command is a read, so it runs beside a turn
// in flight and the notice is the only thing it writes.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dm/internal/sin"
	"dm/internal/tui"
)

// reloadChat is a loop that answers a skill reload the test chose, and counts
// the calls, so a test can pin both the notice and that the loop was asked once.
type reloadChat struct {
	fakeChat
	reloads int
	last    sin.SkillReload
	model   string
	key     string
}

func (r *reloadChat) ReloadSkills() sin.SkillReload {
	r.reloads++
	return r.last
}

func (r *reloadChat) Model() string      { return r.model }
func (r *reloadChat) SetModel(id string) { r.model = id }
func (r *reloadChat) Key() string        { return r.key }

// TestReloadNamesWhatArrivedAndLeft pins the notice: added and removed are
// named, and the total is always printed, because a reload that said nothing
// would read the same as one that found nothing.
func TestReloadNamesWhatArrivedAndLeft(t *testing.T) {
	cases := []struct {
		name string
		last sin.SkillReload
		want []string
	}{
		{"added", sin.SkillReload{Added: []string{"midway"}, Total: 8}, []string{"skills 8", "added midway"}},
		{"removed", sin.SkillReload{Removed: []string{"temporary"}, Total: 7}, []string{"skills 7", "removed temporary"}},
		{"both", sin.SkillReload{Added: []string{"a"}, Removed: []string{"b"}, Total: 7}, []string{"skills 7", "added a", "removed b"}},
		{"unchanged", sin.SkillReload{Total: 7}, []string{"skills 7", "unchanged"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &reloadChat{last: c.last}
			m := newModel("main")
			m.cols, m.rows = 80, 24
			m.agent = fake
			m.catalogPath = filepath.Join(t.TempDir(), "models.json")

			typeLine(m, "/reload")
			if cmds := m.enter(); len(cmds) != 0 {
				t.Fatalf("enter returned %d commands, want the notice and no work", len(cmds))
			}
			if fake.reloads != 1 {
				t.Fatalf("the loop was asked %d times, want 1", fake.reloads)
			}
			for _, want := range c.want {
				if !strings.Contains(m.notice, want) {
					t.Fatalf("notice %q lacks %q", m.notice, want)
				}
			}
			if m.noticeErr {
				t.Fatalf("notice %q is marked an error", m.notice)
			}
		})
	}
}

// TestReloadWaitsForTheTurn pins the busy gate: a reload swaps the prompt and
// the skill tool, which the turn in flight is reading, so it refuses with the
// busy notice rather than landing mid call.
func TestReloadWaitsForTheTurn(t *testing.T) {
	fake := &reloadChat{last: sin.SkillReload{Added: []string{"midway"}, Total: 8}}
	m := busyModel(t, fake)
	m.catalogPath = filepath.Join(t.TempDir(), "models.json")

	typeLine(m, "/reload")
	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("a busy reload asked for %+v, want the notice", cmds)
	}
	if fake.reloads != 0 {
		t.Fatalf("the loop was asked %d times while busy, want none", fake.reloads)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("notice = %q (err %v), want the busy refusal", m.notice, m.noticeErr)
	}
}

// TestReloadRefusesWithoutADoor: a loop that cannot reload skills says so,
// rather than reporting a reload it never ran.
func TestReloadRefusesWithoutADoor(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.agent = &fakeChat{}
	m.catalogPath = filepath.Join(t.TempDir(), "models.json")

	typeLine(m, "/reload")
	m.enter()
	if !m.noticeErr || !strings.Contains(m.notice, "cannot reload") {
		t.Fatalf("notice = %q (err %v), want a refusal", m.notice, m.noticeErr)
	}
}

// reloadModel builds the skill loop and a catalog cache under the test's own
// directory. Its fetcher counts calls, so /reload itself is proved offline.
func reloadModel(t *testing.T) (*model, *reloadChat, *int) {
	t.Helper()
	fake := &reloadChat{last: sin.SkillReload{Total: 7}, model: "test/model", key: "k"}
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.agent = fake
	m.catalogPath = filepath.Join(t.TempDir(), "sin", "models.json")
	fetches := new(int)
	m.catalog = func(context.Context) ([]sin.ModelEntry, error) {
		*fetches++
		return modelFixture(), nil
	}
	return m, fake, fetches
}

func writeReloadCache(t *testing.T, m *model) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.catalogPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.catalogPath, []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestReloadClearsHeldRowsAndCache pins both halves of the invalidation and the
// next read: /reload fetches nothing, and /model fetches and repopulates the cache.
func TestReloadClearsHeldRowsAndCache(t *testing.T) {
	m, fake, fetches := reloadModel(t)
	openModelList(t, m)
	m.key(tui.Key{Name: "esc"})
	writeReloadCache(t, m)
	before := *fetches

	typeLine(m, "/reload")
	if cmds := m.enter(); len(cmds) != 0 {
		t.Fatalf("/reload asked for %d commands, want no work", len(cmds))
	}
	if *fetches != before {
		t.Fatalf("/reload fetched %d times, want none", *fetches-before)
	}
	if len(m.models) != 0 {
		t.Fatalf("/reload kept %d catalog rows", len(m.models))
	}
	if _, err := os.Stat(m.catalogPath); !os.IsNotExist(err) {
		t.Fatalf("the cache still exists or stat failed unexpectedly: %v", err)
	}
	if fake.reloads != 1 || !strings.Contains(m.notice, "skills 7") || !strings.Contains(m.notice, "catalog cleared") {
		t.Fatalf("reloads=%d notice=%q, want both reports", fake.reloads, m.notice)
	}
	if m.noticeErr {
		t.Fatalf("a successful reload is an error: %q", m.notice)
	}

	readModel(t, m, m.command("/model"))
	if *fetches != before+1 {
		t.Fatalf("the next /model made %d fetches, want one", *fetches-before)
	}
	if len(m.models) != len(modelFixture()) {
		t.Fatalf("the next /model held %d rows, want the fixture", len(m.models))
	}
	if _, err := os.Stat(m.catalogPath); err != nil {
		t.Fatalf("the next /model did not repopulate the cache: %v", err)
	}
}

// TestReloadTreatsAnAbsentCacheAsClear pins the idempotent path: there is no
// file to remove, and the held rows still go.
func TestReloadTreatsAnAbsentCacheAsClear(t *testing.T) {
	m, _, fetches := reloadModel(t)
	m.models = modelFixture()
	typeLine(m, "/reload")
	m.enter()
	if *fetches != 0 || len(m.models) != 0 {
		t.Fatalf("fetches=%d rows=%d, want no fetch and no rows", *fetches, len(m.models))
	}
	if m.noticeErr || !strings.Contains(m.notice, "catalog cleared") {
		t.Fatalf("notice=%q err=%v, want an absent cache to count as clear", m.notice, m.noticeErr)
	}
}

// TestReloadReportsCacheRemovalFailure pins a real removal error. A directory at
// the cache path makes os.Remove fail without touching anything outside the test.
func TestReloadReportsCacheRemovalFailure(t *testing.T) {
	m, _, fetches := reloadModel(t)
	m.models = modelFixture()
	if err := os.MkdirAll(m.catalogPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.catalogPath, "child"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	typeLine(m, "/reload")
	m.enter()
	if *fetches != 0 {
		t.Fatalf("a failed removal fetched %d times", *fetches)
	}
	if len(m.models) != 0 {
		t.Fatalf("a failed removal kept %d rows, want the session rows cleared", len(m.models))
	}
	if !m.noticeErr || !strings.Contains(m.notice, "skills 7") || !strings.Contains(m.notice, "catalog removal failed") {
		t.Fatalf("notice=%q err=%v, want the skill report and removal error", m.notice, m.noticeErr)
	}
}

// reloadBlockFetcher holds each catalog read until the test releases it.
type reloadBlockFetcher struct {
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (f *reloadBlockFetcher) fetch(context.Context) ([]sin.ModelEntry, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	f.started <- struct{}{}
	<-f.release
	return modelFixture(), nil
}

func (f *reloadBlockFetcher) fetchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// TestReloadRetryAfterRacingCatalogReads pins the race: two reads are out, so the
// first /reload reloads skills but clears nothing. Once both answers are applied,
// the retry clears the rows and cache, and the next /model fetches afresh.
func TestReloadRetryAfterRacingCatalogReads(t *testing.T) {
	m, fake, _ := reloadModel(t)
	fetcher := &reloadBlockFetcher{started: make(chan struct{}, 2), release: make(chan struct{})}
	m.catalog = fetcher.fetch
	writeReloadCache(t, m)
	if err := os.Chtimes(m.catalogPath, time.Unix(0, 0), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	first := m.command("/model")
	second := m.command("/model")
	if m.catalogReads != 2 {
		t.Fatalf("two commands track %d reads, want 2", m.catalogReads)
	}
	done := make(chan any, 2)
	go func() { done <- first[0].Read() }()
	go func() { done <- second[0].Read() }()
	<-fetcher.started
	<-fetcher.started
	m.models = modelFixture()

	typeLine(m, "/reload")
	m.enter()
	if fake.reloads != 1 {
		t.Fatalf("the in-flight reload ran skills %d times, want once", fake.reloads)
	}
	if len(m.models) != len(modelFixture()) {
		t.Fatalf("the in-flight reload dropped the held rows")
	}
	if _, err := os.Stat(m.catalogPath); err != nil {
		t.Fatalf("the in-flight reload removed the cache: %v", err)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "skills 7") || !strings.Contains(m.notice, "retry /reload") {
		t.Fatalf("notice=%q err=%v, want the skill report and retry", m.notice, m.noticeErr)
	}

	close(fetcher.release)
	m.apply(<-done)
	if m.catalogReads != 1 {
		t.Fatalf("one answer left %d reads, want 1", m.catalogReads)
	}
	m.apply(<-done)
	if m.catalogReads != 0 {
		t.Fatalf("both answers left %d reads, want 0", m.catalogReads)
	}
	// The answers landed while no reload was clearing, which is the existing
	// picker behavior. The retry is what invalidates what they restored.
	m.key(tui.Key{Name: "esc"})
	writeReloadCache(t, m)
	typeLine(m, "/reload")
	m.enter()
	if m.noticeErr || len(m.models) != 0 {
		t.Fatalf("retry notice=%q err=%v rows=%d, want a clear", m.notice, m.noticeErr, len(m.models))
	}
	if _, err := os.Stat(m.catalogPath); !os.IsNotExist(err) {
		t.Fatalf("the retry left the cache behind: %v", err)
	}
	before := fetcher.fetchCount()
	readModel(t, m, m.command("/model"))
	if got := fetcher.fetchCount(); got != before+1 {
		t.Fatalf("the next /model made %d fetches, want one", got-before)
	}
}
