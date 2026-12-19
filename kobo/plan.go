package main

import (
	"fmt"
	"strings"
)

// Book is one book the Kobo has as started (ReadBooks).
type Book struct {
	Title    string `json:"title"`
	Author   string `json:"author,omitempty"`
	Percent  int    `json:"percent"`
	Finished bool   `json:"finished,omitempty"`
}

// Key names a book in the state file. Title alone, as ReadBooks dedupes:
// Kobo keeps a row per chapter for some formats.
func (b Book) Key() string { return strings.ToLower(strings.TrimSpace(b.Title)) }

// Sent is what the state file remembers of a book: the position paperbackd
// last gave an answer to.
type Sent struct {
	Percent  int  `json:"percent"`
	Finished bool `json:"finished,omitempty"`
}

// State is the state file: what has been sent, by Book.Key.
type State struct {
	Books map[string]Sent `json:"books"`
}

// Changed is the books whose position differs from what was last sent, in
// the order given (most recently read first). Only these are sent: the
// endpoint takes one push every 5 s, so sending every book each time would
// keep a reader waiting for minutes.
func Changed(books []Book, st State) []Book {
	var out []Book
	for _, b := range books {
		was, ok := st.Books[b.Key()]
		if ok && was.Percent == b.Percent && was.Finished == b.Finished {
			continue
		}
		out = append(out, b)
	}
	return out
}

// Outcome is what an answer from syncProgress means for this program.
type Outcome string

const (
	Saved     Outcome = "saved"     // 200: progress moved, or the book was added
	Left      Outcome = "left"      // 200 with saved: false: owned, not started
	NoMatch   Outcome = "nomatch"   // 404: Hardcover has no such book
	Ambiguous Outcome = "ambiguous" // 409: more than one book fits
	Busy      Outcome = "busy"      // 429: too soon after the last push
	BadToken  Outcome = "badtoken"  // 401: revoked, replaced or deleted
	Failed    Outcome = "failed"    // anything else, a network error included
)

// Classify reads an answer. saved is the body's "saved" field, nil when
// absent.
func Classify(status int, saved *bool) Outcome {
	switch {
	case status == 200 && saved != nil && !*saved:
		return Left
	case status == 200:
		return Saved
	case status == 404:
		return NoMatch
	case status == 409:
		return Ambiguous
	case status == 429:
		return Busy
	case status == 401:
		return BadToken
	}
	return Failed
}

// Settled says whether an outcome is paperbackd's answer for this position,
// so it is remembered and not sent again until the position moves. A 404 or
// 409 would answer the same next time; a failure might not.
func (o Outcome) Settled() bool {
	return o == Saved || o == Left || o == NoMatch || o == Ambiguous
}

// Status is what the background worker writes for the menu item to show.
type Status struct {
	Phase   string   `json:"phase"` // "wifi", "reading", "sending", "done"
	Total   int      `json:"total"` // books to send this run
	Results []Result `json:"results"`
	Error   string   `json:"error,omitempty"`
	Run     int64    `json:"run"` // names the run, for Shown
}

// Result is one book's answer.
type Result struct {
	Title   string  `json:"title"`
	Percent int     `json:"percent"`
	Outcome Outcome `json:"outcome"`
	Detail  string  `json:"detail,omitempty"`
}

// Summary is what the menu item shows, at most a few short lines: the Kobo
// shows it in a small dialog.
func Summary(s Status) string {
	var lines []string
	if s.Error != "" {
		lines = append(lines, s.Error)
	}
	switch s.Phase {
	case "wifi":
		return join(lines, "Waiting for wifi. Your progress is sent once it connects.")
	case "reading":
		return join(lines, "Reading your Kobo…")
	}
	if s.Phase == "done" && s.Total == 0 && s.Error == "" {
		return "Nothing new to send: paperbackd is up to date."
	}
	for _, r := range s.Results {
		lines = append(lines, resultLine(r))
	}
	if left := s.Total - len(s.Results); s.Phase != "done" && left > 0 {
		lines = append(lines, fmt.Sprintf("Sending %d more in the background.", left))
	}
	return strings.Join(lines, "\n")
}

// Shown is what the menu item last showed of a run, so that the next tap
// can show what the run sent after it closed.
type Shown struct {
	Run   int64 `json:"run"`
	Count int   `json:"count"`
	Error bool  `json:"error,omitempty"` // the run's end, and so its error, was shown
}

// Earlier is what a run no longer running did after the menu item last
// closed: its results not shown, at most a few, and how it ended. A run
// stopped part way (the Kobo turned off) has results and no end.
func Earlier(s Status, shown Shown) string {
	if s.Run == 0 {
		return ""
	}
	from := 0
	if shown.Run == s.Run {
		from = shown.Count
	}
	var lines []string
	if from < len(s.Results) {
		rs := s.Results[from:]
		lines = append(lines, "Sent earlier:")
		for i, r := range rs {
			if i == earlierMax {
				lines = append(lines, fmt.Sprintf("and %d more", len(rs)-earlierMax))
				break
			}
			lines = append(lines, resultLine(r))
		}
	}
	if s.Error != "" && !(shown.Run == s.Run && shown.Error) {
		lines = append(lines, s.Error)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n\n"
}

// The dialog is small: the run being reported comes after these.
const earlierMax = 3

func resultLine(r Result) string {
	title := r.Title
	if len([]rune(title)) > 32 {
		title = string([]rune(title)[:31]) + "…"
	}
	switch r.Outcome {
	case Saved:
		return fmt.Sprintf("%s: %d%%", title, r.Percent)
	case Left:
		return fmt.Sprintf("%s: left as is (start it in paperbackd)", title)
	case NoMatch:
		return fmt.Sprintf("%s: not found", title)
	case Ambiguous:
		return fmt.Sprintf("%s: more than one match", title)
	}
	if r.Detail != "" {
		return fmt.Sprintf("%s: failed (%s)", title, r.Detail)
	}
	return fmt.Sprintf("%s: failed", title)
}

func join(lines []string, last string) string {
	return strings.Join(append(lines, last), "\n")
}
