// If these are wrong, a Kobo's menu sync sends books that have not moved
// (and the endpoint's 5 s limit keeps a reader waiting for minutes), forgets
// ones that failed, or tells the reader something other than what happened.
package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChangedSendsOnlyMovedBooks(t *testing.T) {
	st := State{Books: map[string]Sent{
		"same":     {Percent: 40},
		"moved":    {Percent: 40},
		"finished": {Percent: 97},
	}}
	books := []Book{
		{Title: "Same", Percent: 40},
		{Title: "Moved", Percent: 41},
		{Title: "Finished", Percent: 97, Finished: true},
		{Title: "New", Percent: 3},
	}
	var got []string
	for _, b := range Changed(books, st) {
		got = append(got, b.Title)
	}
	if strings.Join(got, ",") != "Moved,Finished,New" {
		t.Fatalf("changed = %v", got)
	}
}

func TestClassify(t *testing.T) {
	no, yes := false, true
	cases := []struct {
		status  int
		saved   *bool
		want    Outcome
		settled bool
	}{
		{200, nil, Saved, true},
		{200, &yes, Saved, true},
		{200, &no, Left, true},
		{404, nil, NoMatch, true},
		{409, nil, Ambiguous, true},
		{429, nil, Busy, false},
		{401, nil, BadToken, false},
		{500, nil, Failed, false},
	}
	for _, c := range cases {
		got := Classify(c.status, c.saved)
		if got != c.want || got.Settled() != c.settled {
			t.Errorf("%d: %s (settled %v), want %s (%v)", c.status, got, got.Settled(), c.want, c.settled)
		}
	}
}

func TestSummary(t *testing.T) {
	if got := Summary(Status{Phase: "done"}); !strings.Contains(got, "Nothing new") {
		t.Errorf("nothing to send: %q", got)
	}
	got := Summary(Status{Phase: "sending", Total: 3, Results: []Result{{Title: "The Employees", Percent: 62, Outcome: Saved}}})
	if got != "The Employees: 62%\nSending 2 more in the background." {
		t.Errorf("part sent: %q", got)
	}
	if got := Summary(Status{Phase: "wifi"}); !strings.Contains(got, "wifi") {
		t.Errorf("waiting: %q", got)
	}
	long := Summary(Status{Phase: "done", Total: 1, Results: []Result{{Title: strings.Repeat("ä", 40), Percent: 1, Outcome: Saved}}})
	if !strings.HasPrefix(long, strings.Repeat("ä", 31)+"…:") {
		t.Errorf("long title cut by runes: %q", long)
	}
}

// fixtureKobo makes a device root with a KoboReader.sqlite holding rows.
func fixtureKobo(t *testing.T, rows [][]any) string {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".kobo"), 0o755)
	db, err := sql.Open("sqlite", filepath.Join(root, ".kobo", "KoboReader.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE content (ContentID TEXT, ContentType INTEGER, Title TEXT, Attribution TEXT,
		ISBN TEXT, ___PercentRead INTEGER, ReadStatus INTEGER, DateLastRead TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO content (ContentType, Title, Attribution, ___PercentRead, ReadStatus, DateLastRead)
			VALUES (?, ?, ?, ?, ?, ?)`, r...); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestReadBooks(t *testing.T) {
	root := fixtureKobo(t, [][]any{
		{6, "Older", "A. Writer", 20, 1, "2026-12-01T10:00:00Z"},
		{6, " Newer ", nil, 55, 1, "2026-12-10T10:00:00Z"},
		{6, "newer", "dup", 54, 1, "2026-12-09T10:00:00Z"}, // same title: the newest row wins
		{6, "Done", "B", 97, 2, "2026-12-05T10:00:00Z"},    // finished: only with includeFinished
		{6, "Unopened", "C", 0, 1, "2026-12-06T10:00:00Z"}, // no percentage
		{9, "Chapter", "D", 30, 1, "2026-12-07T10:00:00Z"}, // not a book row
		{6, "Unread", "E", 10, 0, "2026-12-08T10:00:00Z"},  // not started
	})
	books, err := ReadBooks(root, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []Book{{Title: "Newer", Percent: 55}, {Title: "Older", Author: "A. Writer", Percent: 20}}
	if len(books) != 2 || books[0] != want[0] || books[1] != want[1] {
		t.Fatalf("books = %+v", books)
	}
	books, _ = ReadBooks(root, true)
	if len(books) != 3 || books[1] != (Book{Title: "Done", Author: "B", Percent: 97, Finished: true}) {
		t.Fatalf("with finished = %+v", books)
	}
}

type fakePusher struct {
	answers map[string][]Outcome // per title, consumed in order; Saved once empty
	sent    []string
}

func (f *fakePusher) Push(b Book) Result {
	f.sent = append(f.sent, b.Title)
	o := Saved
	if q := f.answers[b.Title]; len(q) > 0 {
		o, f.answers[b.Title] = q[0], q[1:]
	}
	return Result{Title: b.Title, Percent: b.Percent, Outcome: o}
}

func newWorker(t *testing.T, root string, p Pusher) *Worker {
	return &Worker{
		Dir: t.TempDir(), Device: root, Pusher: p,
		Online: func() bool { return true }, Sleep: func(time.Duration) {},
		WifiWait: 5 * time.Second, Spacing: time.Second,
	}
}

func TestWorkerRemembersOnlySettledAnswers(t *testing.T) {
	root := fixtureKobo(t, [][]any{
		{6, "Saved", "", 10, 1, "2026-12-03"},
		{6, "Retried", "", 20, 1, "2026-12-02"},
		{6, "Broken", "", 30, 1, "2026-12-01"},
	})
	p := &fakePusher{answers: map[string][]Outcome{"Retried": {Busy}, "Broken": {Failed}}}
	w := newWorker(t, root, p)
	w.Run()

	if strings.Join(p.sent, ",") != "Saved,Retried,Retried,Broken" {
		t.Fatalf("sent %v", p.sent)
	}
	s, _ := loadStatus(filepath.Join(w.Dir, "status.json"))
	if s.Phase != "done" || s.Total != 3 || len(s.Results) != 3 {
		t.Fatalf("status %+v", s)
	}

	// Run again: only the one that failed goes again.
	p.sent = nil
	w.Run()
	if strings.Join(p.sent, ",") != "Broken" {
		t.Fatalf("second run sent %v", p.sent)
	}
}

func TestWorkerStopsOnABadToken(t *testing.T) {
	root := fixtureKobo(t, [][]any{{6, "One", "", 10, 1, "2"}, {6, "Two", "", 20, 1, "1"}})
	p := &fakePusher{answers: map[string][]Outcome{"One": {BadToken}}}
	w := newWorker(t, root, p)
	w.Run()
	s, _ := loadStatus(filepath.Join(w.Dir, "status.json"))
	if len(p.sent) != 1 || !strings.Contains(s.Error, "token") {
		t.Fatalf("sent %v, status %+v", p.sent, s)
	}
}

func TestWorkerGivesUpWithoutWifi(t *testing.T) {
	p := &fakePusher{}
	w := newWorker(t, fixtureKobo(t, nil), p)
	w.Online = func() bool { return false }
	w.Run()
	s, _ := loadStatus(filepath.Join(w.Dir, "status.json"))
	if s.Phase != "done" || !strings.Contains(s.Error, "No wifi") || len(p.sent) != 0 {
		t.Fatalf("status %+v", s)
	}
}

func TestClientSendsWhatKoboSyncSends(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"saved": false}`))
	}))
	defer srv.Close()
	c := &Client{Endpoint: srv.URL, Token: "tok", HTTP: srv.Client()}

	r := c.Push(Book{Title: "T", Percent: 97, Finished: true})
	if r.Outcome != Left || auth != "Bearer tok" {
		t.Fatalf("outcome %s, auth %q", r.Outcome, auth)
	}
	if got["title"] != "T" || got["percent"] != 97.0 || got["finished"] != true || got["author"] != nil {
		t.Fatalf("body %v", got)
	}
}

func TestClientTrustsItsOwnRoots(t *testing.T) {
	c := NewClient("https://example.invalid", "t")
	pool := c.HTTP.Transport.(*http.Transport).TLSClientConfig.RootCAs
	if pool == nil || pool.Equal(nil) {
		t.Fatal("no roots")
	}
}

func TestLoadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.txt")
	os.WriteFile(path, []byte("# comment\ntoken = abc=def\ninclude_finished = yes\n"), 0o644)
	cfg, err := loadConfig(path)
	if err != nil || cfg.Token != "abc=def" || !cfg.IncludeFinished || cfg.Endpoint != defaultEndpoint {
		t.Fatalf("cfg %+v, err %v", cfg, err)
	}
	os.WriteFile(path, []byte("token = PASTE_YOUR_TOKEN_HERE\n"), 0o644)
	if _, err := loadConfig(path); err == nil {
		t.Fatal("placeholder token accepted")
	}
}

func TestEarlierShowsWhatARunDidAfterTheMenuClosed(t *testing.T) {
	run := Status{Phase: "done", Run: 7, Total: 3, Results: []Result{
		{Title: "A", Percent: 1, Outcome: Saved}, {Title: "B", Percent: 2, Outcome: Saved}, {Title: "C", Percent: 3, Outcome: NoMatch},
	}}
	if got := Earlier(run, Shown{Run: 7, Count: 1}); got != "Sent earlier:\nB: 2%\nC: not found\n\n" {
		t.Fatalf("after one shown: %q", got)
	}
	if got := Earlier(run, Shown{Run: 7, Count: 3, Error: true}); got != "" {
		t.Fatalf("all shown: %q", got)
	}
	// A record of another run's showing says nothing of this one.
	if got := Earlier(run, Shown{Run: 6, Count: 3}); !strings.HasPrefix(got, "Sent earlier:\nA: 1%") {
		t.Fatalf("other run: %q", got)
	}
	// An error the run ended with once the menu had closed.
	failed := Status{Phase: "done", Run: 8, Error: "paperbackd refused the token."}
	if got := Earlier(failed, Shown{Run: 8}); got != "paperbackd refused the token.\n\n" {
		t.Fatalf("error: %q", got)
	}
	if got := Earlier(failed, Shown{Run: 8, Error: true}); got != "" {
		t.Fatalf("error shown twice: %q", got)
	}
	// A run stopped part way still says what it sent.
	stopped := Status{Phase: "sending", Run: 9, Total: 5, Results: run.Results[:1]}
	if got := Earlier(stopped, Shown{}); got != "Sent earlier:\nA: 1%\n\n" {
		t.Fatalf("stopped: %q", got)
	}
	// At most a few, the dialog being small.
	many := Status{Phase: "done", Run: 10}
	for i := 0; i < 30; i++ {
		many.Results = append(many.Results, Result{Title: "X", Percent: i, Outcome: Saved})
	}
	if got := Earlier(many, Shown{}); strings.Count(got, "\n") != 6 || !strings.Contains(got, "and 27 more") {
		t.Fatalf("many: %q", got)
	}
}

func TestConfigWithAByteOrderMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.txt")
	os.WriteFile(path, []byte("\ufefftoken = abc\r\n"), 0o644)
	if cfg, err := loadConfig(path); err != nil || cfg.Token != "abc" {
		t.Fatalf("cfg %+v, err %v", cfg, err)
	}
}

func TestOneWorkerAtATime(t *testing.T) {
	dir := t.TempDir()
	if busy, _ := running(dir); busy {
		t.Fatal("running with no worker")
	}
	held, ok, _ := lock(dir)
	if !ok {
		t.Fatal("no lock")
	}
	if _, again, _ := lock(dir); again {
		t.Fatal("a second worker got the lock")
	}
	if busy, _ := running(dir); !busy {
		t.Fatal("a held lock read as no worker")
	}
	held.Close()
	if busy, _ := running(dir); busy {
		t.Fatal("lock kept after the worker ended")
	}
}

func TestACopyDuringAWriteIsTakenAgain(t *testing.T) {
	src := filepath.Join(t.TempDir(), "KoboReader.sqlite")
	os.WriteFile(src, []byte("one"), 0o644)
	before := stamps(src)
	os.WriteFile(src+"-wal", []byte("frames"), 0o644)
	if sameStamps(before, stamps(src)) {
		t.Fatal("a new -wal file went unnoticed")
	}
	before = stamps(src)
	os.WriteFile(src, []byte("one more"), 0o644)
	if sameStamps(before, stamps(src)) {
		t.Fatal("a longer database went unnoticed")
	}
}

func TestALockThatCannotBeOpenedStartsNoWorker(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if busy, err := running(dir); busy || err == nil {
		t.Fatal("an unopenable lock was not reported")
	}
	if _, ok := workerLock(dir); ok {
		t.Fatal("a worker ran without a lock: each tap would start another")
	}
}

func TestACopySQLiteCannotReadIsRefused(t *testing.T) {
	root := fixtureKobo(t, [][]any{{6, "One", "", 10, 1, "1"}})
	db := filepath.Join(root, ".kobo", "KoboReader.sqlite")
	data, _ := os.ReadFile(db)
	for i := 100; i < len(data); i++ {
		data[i] = 0xff
	}
	os.WriteFile(db, data, 0o644)
	if _, err := readCopy(root, false); err == nil {
		t.Fatal("a damaged copy was read")
	}
}
