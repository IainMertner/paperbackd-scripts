package main

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ReadBooks reads the books the Kobo has as started from KoboReader.sqlite
// under device, the most recently read first, one per title.
//
// The database is read from a copy, as a copy cannot harm the reader's
// library. Nickel has it open and may write while it is copied, which tears
// the copy, so a copy during which a file changed is taken again, and one
// SQLite cannot read is too.
func ReadBooks(device string, includeFinished bool) ([]Book, error) {
	var err error
	for try := 0; try < 4; try++ {
		if try > 0 {
			time.Sleep(time.Second)
		}
		var books []Book
		if books, err = readCopy(device, includeFinished); err == nil {
			return books, nil
		}
	}
	return nil, err
}

// Beside the database, what SQLite needs to read it as it stands.
var sidecars = []string{"", "-wal", "-journal"}

func readCopy(device string, includeFinished bool) ([]Book, error) {
	src := filepath.Join(device, ".kobo", "KoboReader.sqlite")
	tmp, err := os.MkdirTemp("", "paperbackd-kobo")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dst := filepath.Join(tmp, "KoboReader.sqlite")
	before := stamps(src)
	if _, ok := before[""]; !ok {
		return nil, fmt.Errorf("no Kobo database at %s", src)
	}
	headers := heads(src)
	for _, s := range sidecars {
		if err := copyFile(src+s, dst+s); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	// The Kobo's FAT keeps times to 2 s and a page written in place keeps the
	// size, so SQLite's own counters are compared too, and the copy checked.
	if after := stamps(src); !sameStamps(before, after) || heads(src) != headers {
		return nil, fmt.Errorf("the Kobo was writing its database")
	}

	db, err := sql.Open("sqlite", dst)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var check string
	// The table read, not the whole file: damage elsewhere is no reason not to
	// sync, and the Kobo's flash is slow.
	if err := db.QueryRow("PRAGMA quick_check('content')").Scan(&check); err != nil {
		return nil, err
	}
	if check != "ok" {
		return nil, fmt.Errorf("the copy of the Kobo database is damaged: %s", check)
	}

	statuses := "(1)"
	if includeFinished {
		statuses = "(1, 2)"
	}
	// ReadStatus: 0 unread, 1 reading, 2 finished. Rows without a percentage
	// are shelves, previews and sideloaded files never opened.
	rows, err := db.Query(`
		SELECT Title, IFNULL(Attribution, ''), ___PercentRead, ReadStatus
		FROM content
		WHERE ContentType = 6
		  AND ReadStatus IN ` + statuses + `
		  AND ___PercentRead IS NOT NULL
		  AND ___PercentRead > 0
		  AND Title IS NOT NULL
		ORDER BY DateLastRead DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := map[string]bool{}
	var books []Book
	for rows.Next() {
		var title, author string
		var percent float64
		var status int
		if err := rows.Scan(&title, &author, &percent, &status); err != nil {
			return nil, err
		}
		b := Book{Title: strings.TrimSpace(title), Author: strings.TrimSpace(author), Percent: int(percent), Finished: status == 2}
		if b.Key() == "" || seen[b.Key()] {
			continue
		}
		seen[b.Key()] = true
		books = append(books, b)
	}
	return books, rows.Err()
}

type stamp struct {
	size int64
	mod  time.Time
}

func stamps(src string) map[string]stamp {
	out := map[string]stamp{}
	for _, s := range sidecars {
		if info, err := os.Stat(src + s); err == nil {
			out[s] = stamp{info.Size(), info.ModTime()}
		}
	}
	return out
}

// heads is the database's file change counter (bytes 24-27 of its header) and
// the -wal file's header, with its salts: each changes when SQLite writes or
// checkpoints.
func heads(src string) string {
	return string(readAt(src, 24, 4)) + string(readAt(src+"-wal", 0, 32))
}

func readAt(path string, off int64, n int) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b := make([]byte, n)
	got, _ := f.ReadAt(b, off)
	return b[:got]
}

func sameStamps(a, b map[string]stamp) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !w.mod.Equal(v.mod) || w.size != v.size {
			return false
		}
	}
	return true
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
