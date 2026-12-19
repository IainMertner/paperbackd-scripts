package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Pusher sends one book; Client is the real one.
type Pusher interface{ Push(Book) Result }

// Worker sends what changed, in the background, with no time limit.
type Worker struct {
	Dir             string // holds state.json and status.json
	Device          string // the Kobo's root, /mnt/onboard
	IncludeFinished bool
	Pusher          Pusher
	Online          func() bool // whether paperbackd can be reached
	Sleep           func(time.Duration)
	WifiWait        time.Duration // how long to wait for wifi before giving up
	Spacing         time.Duration // between pushes: the endpoint takes one every 5 s
	status          Status
}

func (w *Worker) Run() {
	w.status = Status{Phase: "wifi", Run: time.Now().UnixNano()}
	w.write()
	if !w.waitOnline() {
		w.finish("No wifi connection: nothing was sent.")
		return
	}

	w.status.Phase = "reading"
	w.write()
	books, err := ReadBooks(w.Device, w.IncludeFinished)
	if err != nil {
		w.finish("Could not read the Kobo: " + err.Error())
		return
	}
	st := loadState(filepath.Join(w.Dir, "state.json"))
	todo := Changed(books, st)

	w.status.Phase = "sending"
	w.status.Total = len(todo)
	w.write()
	for i, b := range todo {
		if i > 0 {
			w.Sleep(w.Spacing)
		}
		r := w.Pusher.Push(b)
		// Another push for this token less than 5 s ago, maybe a run just
		// before this one: wait and try again.
		for tries := 0; r.Outcome == Busy && tries < 3; tries++ {
			w.Sleep(w.Spacing)
			r = w.Pusher.Push(b)
		}
		if r.Outcome == BadToken {
			w.finish("paperbackd refused the token. Copy a new one from paperbackd's settings into config.txt.")
			return
		}
		if r.Outcome.Settled() {
			st.Books[b.Key()] = Sent{Percent: b.Percent, Finished: b.Finished}
			_ = writeJSON(filepath.Join(w.Dir, "state.json"), st)
		}
		w.status.Results = append(w.status.Results, r)
		w.write()
	}
	w.finish("")
}

func (w *Worker) waitOnline() bool {
	const step = time.Second
	for waited := time.Duration(0); ; waited += step {
		if w.Online() {
			return true
		}
		if waited >= w.WifiWait {
			return false
		}
		w.Sleep(step)
	}
}

func (w *Worker) finish(msg string) {
	w.status.Phase = "done"
	w.status.Error = msg
	w.write()
}

func (w *Worker) write() { _ = writeJSON(filepath.Join(w.Dir, "status.json"), w.status) }

// Reachable says whether the endpoint's host answers on 443: the Kobo's wifi
// is up and has a route out.
func Reachable(endpoint string) func() bool {
	host := "paperbackd.ink"
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		host = u.Host
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "443")
	}
	return func() bool {
		c, err := net.DialTimeout("tcp", host, 2*time.Second)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
}

func loadState(path string) State {
	st := State{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	if st.Books == nil {
		st.Books = map[string]Sent{}
	}
	return st
}

func loadStatus(path string) (Status, error) {
	var s Status
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if s.Phase == "" {
		return s, errors.New("empty status")
	}
	return s, nil
}

// writeJSON writes whole or not at all, so the menu item never reads half a
// file the worker is writing.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
