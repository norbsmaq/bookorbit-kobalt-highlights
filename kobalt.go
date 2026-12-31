package main

// Reads Kobalt's highlights from a temporary copy of its database. The original is never opened by SQLite.

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type highlight struct {
	id, title, author, identity, start                string
	text, note, chapter, created, color, style, place string
}

const query = `
SELECT e.id, b.title, b.identity, e.start, e.text, e.note, e.chapter, e.created, e.color, e.style,
       COALESCE((SELECT s.title FROM reading_sessions s
                 WHERE s.book = e.book AND s.title <> '' ORDER BY s.started DESC LIMIT 1), ''),
       COALESCE((SELECT s.author FROM reading_sessions s
                 WHERE s.book = e.book AND s.author <> '' ORDER BY s.started DESC LIMIT 1), '')
FROM entries e JOIN books b ON b.book = e.book
WHERE e.kind = 1 AND e.text <> ''
ORDER BY b.title, e.book, e.ordinal`

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func stamp(file string) string {
	info, err := os.Stat(file)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.Size(), info.ModTime().UnixNano())
}

// readHighlights retries when Kobalt was writing while the copy was made.
func readHighlights(onboard string) ([]highlight, error) {
	file := filepath.Join(onboard, ".adds/kobalt/userdata/kobalt.sqlite")
	if _, err := os.Stat(file); err != nil {
		return nil, errors.New("Kobalt's data was not found on this Kobo.")
	}
	var list []highlight
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			time.Sleep(time.Second)
		}
		if list, err = readCopy(file); err == nil {
			return list, nil
		}
	}
	return nil, fmt.Errorf("Could not read Kobalt's highlights. Close the book and try again. (%v)", err)
}

func readCopy(file string) ([]highlight, error) {
	dir, err := os.MkdirTemp("", "kobalt-highlights-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	copied := filepath.Join(dir, "kobalt.sqlite")
	before := stamp(file) + stamp(file+"-wal")
	if err := copyFile(file, copied); err != nil {
		return nil, err
	}
	if err := copyFile(file+"-wal", copied+"-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if before != stamp(file)+stamp(file+"-wal") {
		return nil, errors.New("Kobalt was saving")
	}
	db, err := sql.Open("sqlite", copied)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var check string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&check); err != nil {
		return nil, err
	}
	if check != "ok" {
		return nil, errors.New("the copy is incomplete")
	}
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []highlight
	for rows.Next() {
		var h highlight
		var sessionTitle string
		if err := rows.Scan(&h.id, &h.title, &h.identity, &h.start, &h.text, &h.note, &h.chapter,
			&h.created, &h.color, &h.style, &sessionTitle, &h.author); err != nil {
			return nil, err
		}
		if h.title = strings.TrimSpace(h.title); h.title == "" {
			h.title = strings.TrimSpace(sessionTitle)
		}
		if h.title == "" {
			h.title = filepath.Base(h.identity)
		}
		var authors []string
		for _, a := range strings.Split(h.author, "\n") {
			if a = strings.TrimSpace(a); a != "" {
				authors = append(authors, a)
			}
		}
		h.author = strings.Join(authors, ", ")
		list = append(list, h)
	}
	return list, rows.Err()
}

func bookFile(onboard, identity string) string {
	if rest, ok := strings.CutPrefix(identity, "file://"); ok {
		// Kobo's ids for local books are literal paths, not encoded URLs.
		return filepath.Join(onboard, strings.TrimPrefix(rest, "/mnt/onboard/"))
	}
	return filepath.Join(onboard, ".kobo/kepub", identity)
}

// addPlaces fills in the CFIs of one book's highlights. Without one, BookOrbit goes by the words alone.
func addPlaces(onboard string, list []highlight) {
	b, err := openBook(bookFile(onboard, list[0].identity))
	if err != nil {
		return
	}
	defer b.zip.Close()
	for i := range list {
		list[i].place = b.cfi(list[i].start, list[i].text)
	}
}
