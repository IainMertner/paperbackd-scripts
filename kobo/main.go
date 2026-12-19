// Command paperbackd-sync sends a Kobo's reading progress to paperbackd over
// wifi. NickelMenu runs it from the Kobo's menu; see scripts/README.md.
//
// NickelMenu's cmd_output must finish in under 10 s and the endpoint takes
// one push every 5 s, so the work is done by a background copy of this
// program (-worker), and the copy the menu ran reports what it has done by
// then, from status.json.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const defaultEndpoint = "https://syncprogress-y6xs6qzssa-nw.a.run.app"

func main() {
	exe, _ := os.Executable()
	dir := flag.String("dir", filepath.Dir(exe), "folder holding config.txt, state.json and status.json")
	device := flag.String("device", "/mnt/onboard", "the Kobo's root")
	worker := flag.Bool("worker", false, "send in this process (what the menu item starts in the background)")
	wait := flag.Duration("wait", 8*time.Second, "how long the menu item waits before reporting")
	flag.Parse()

	cfg, err := loadConfig(filepath.Join(*dir, "config.txt"))
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}

	if *worker {
		held, ok := workerLock(*dir)
		if !ok {
			return // another worker is sending, or nothing can be written
		}
		defer held.Close()
		w := &Worker{
			Dir:             *dir,
			Device:          *device,
			IncludeFinished: cfg.IncludeFinished,
			Pusher:          NewClient(cfg.Endpoint, cfg.Token),
			Online:          Reachable(cfg.Endpoint),
			Sleep:           time.Sleep,
			WifiWait:        90 * time.Second,
			Spacing:         5500 * time.Millisecond,
		}
		w.Run()
		return
	}
	fmt.Println(report(exe, *dir, *device, *wait))
}

// report starts a worker unless one is running, waits for it until the
// deadline, and says what it has done, after anything an earlier run sent
// once the menu item had closed.
func report(exe, dir, device string, wait time.Duration) string {
	statusPath := filepath.Join(dir, "status.json")
	shownPath := filepath.Join(dir, "shown.json")
	earlier := ""
	busy, err := running(dir)
	if err != nil {
		return "Could not sync: nothing can be written in " + dir + " (" + err.Error() + ")"
	}
	if !busy {
		s, _ := loadStatus(statusPath)
		var shown Shown
		if data, err := os.ReadFile(shownPath); err == nil {
			_ = json.Unmarshal(data, &shown)
		}
		earlier = Earlier(s, shown)
		os.Remove(statusPath)
		cmd := exec.Command(exe, "-worker", "-dir", dir, "-device", device)
		// Its own session, so it outlives this process and NickelMenu.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return earlier + "Could not start the sync: " + err.Error()
		}
		go cmd.Wait()
	}

	deadline := time.Now().Add(wait)
	var s Status
	for {
		got, err := loadStatus(statusPath)
		if err == nil {
			s = got
		}
		if s.Phase == "done" || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if s.Phase == "" {
		return earlier + "Starting the sync…"
	}
	_ = writeJSON(shownPath, Shown{Run: s.Run, Count: len(s.Results), Error: s.Phase == "done"})
	return earlier + Summary(s)
}

// lock takes worker.lock, held by the worker while it runs: two workers would
// send the same books and each rewrite state.json without the other's. The
// kernel lets go of it when the process ends, however it ends.
// A lock file that cannot be opened (storage full or read-only) is no lock:
// held is false and err says why.
func lock(dir string) (f *os.File, held bool, err error) {
	f, err = os.OpenFile(filepath.Join(dir, "worker.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, false, nil
	}
	return f, true, nil
}

// running says whether a worker holds the lock. Asking takes the lock for a
// moment, so a worker starting just then waits for it (workerLock). A lock
// file that cannot be opened is an error: a folder that cannot take it cannot
// take status.json either, and workers without a lock would pile up.
func running(dir string) (bool, error) {
	f, held, err := lock(dir)
	if held {
		f.Close()
	}
	return !held && err == nil, err
}

// workerLock takes the lock for a worker, waiting out a menu item's question.
func workerLock(dir string) (*os.File, bool) {
	for try := 0; try < 20; try++ {
		f, held, err := lock(dir)
		if held {
			return f, true
		}
		if err != nil {
			return nil, false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, false
}

type config struct {
	Token           string
	Endpoint        string
	IncludeFinished bool
}

// loadConfig reads config.txt: "key = value" lines, # for comments.
func loadConfig(path string) (config, error) {
	cfg := config{Endpoint: defaultEndpoint}
	f, err := os.Open(path)
	if err != nil {
		return cfg, fmt.Errorf("No config.txt in %s: copy config.example.txt to config.txt and paste your sync token into it", filepath.Dir(path))
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for first := true; sc.Scan(); first = false {
		line := sc.Text()
		if first {
			// Notepad starts a UTF-8 file with a byte order mark.
			line = strings.TrimPrefix(line, "\ufeff")
		}
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(strings.ToLower(key)) {
		case "token":
			cfg.Token = value
		case "endpoint":
			cfg.Endpoint = value
		case "include_finished":
			cfg.IncludeFinished = value == "yes" || value == "true"
		}
	}
	if cfg.Token == "" || cfg.Token == "PASTE_YOUR_TOKEN_HERE" {
		return cfg, fmt.Errorf("No sync token in config.txt: copy yours from paperbackd's settings")
	}
	return cfg, sc.Err()
}
