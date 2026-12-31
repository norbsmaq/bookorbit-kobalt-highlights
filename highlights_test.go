package main

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const container = `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`

const opf = `<package><manifest><item id="a" href="one.xhtml"/><item id="b" href="chapter%20two.xhtml"/></manifest>
<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`

const one = `<html><head><title>1</title></head><body><p>Nothing here.</p></body></html>`

// As Kobo's converter leaves it: extra divs and a span around each sentence.
const two = `<html><head><title>2</title></head>
<body><div id="book-columns"><div id="book-inner"><h1><span class="koboSpan" id="kobo.1.1">Two</span></h1>
<p><span class="koboSpan" id="kobo.2.1">The old sea &amp; the sky. </span><span class="koboSpan" id="kobo.2.2">He saw <i>the old sea</i>&nbsp;again. </span></p>
<p><span class="koboSpan" id="kobo.3.1">Then the old sea fell quiet.</span></p></div></div></body></html>`

func testKobo(t *testing.T) string {
	t.Helper()
	onboard = t.TempDir()
	home = filepath.Join(onboard, ".adds/kobalt-highlights")
	for _, dir := range []string{home, filepath.Join(onboard, ".kobo/kepub"), filepath.Join(onboard, ".adds/kobalt/userdata")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Create(filepath.Join(onboard, ".kobo/kepub/book-id"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	for name, text := range map[string]string{"META-INF/container.xml": container, "OPS/book.opf": opf,
		"OPS/one.xhtml": one, "OPS/chapter two.xhtml": two} {
		w, _ := z.Create(name)
		_, _ = io.WriteString(w, text)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return onboard
}

func TestPlaces(t *testing.T) {
	b, err := openBook(bookFile(testKobo(t), "book-id"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.zip.Close()
	const at = "/body[1]/DocFragment[2]/body[1]/div[1]/div[1]"
	for _, c := range []struct{ name, start, quote, want string }{
		{"first of three", at + "/p[1]/span[1]/text()[1].4", "old sea", "epubcfi(/6/4!/4/4,/1:4,/1:11)"},
		{"inside italics", at + "/p[1]/span[2]/i[1]/text()[1].4", "old sea", "epubcfi(/6/4!/4/4/2,/1:4,/1:11)"},
		{"next paragraph", at + "/p[2]/span[1]/text()[1].9", "old sea", "epubcfi(/6/4!/4/6,/1:9,/1:16)"},
		{"across tags", at + "/p[1]/span[2]/text()[1].3", "saw the old sea again", "epubcfi(/6/4!/4/4,/1:26,/3:6)"},
		{"unique words need no path", at + "/p[9]/text()[1].0", "fell quiet", "epubcfi(/6/4!/4/6,/1:17,/1:27)"},
		{"repeated words with a bad path", at + "/p[9]/text()[1].0", "old sea", ""},
		{"not in the chapter", at + "/p[1]", "green hills", ""},
		{"not a book position", "nonsense", "old sea", ""},
		{"chapter out of range", "/body[1]/DocFragment[7]/body[1]/p[1]", "old sea", ""},
	} {
		if got := b.cfi(c.start, c.quote); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func addHighlight(t *testing.T, id, book, start, text string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(onboard, ".adds/kobalt/userdata/kobalt.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS books(book TEXT PRIMARY KEY, identity TEXT, title TEXT)`,
		`CREATE TABLE IF NOT EXISTS reading_sessions(book TEXT, title TEXT, author TEXT, started INTEGER)`,
		`CREATE TABLE IF NOT EXISTS entries(book TEXT, kind INTEGER, id TEXT, ordinal INTEGER, start TEXT, text TEXT,
			note TEXT, chapter TEXT, created TEXT, color TEXT, style TEXT)`,
		`INSERT OR IGNORE INTO books VALUES('k1', 'book-id', 'The Old Sea'), ('k2', 'other-id', 'Unknown')`,
		`INSERT INTO reading_sessions VALUES('k1', '', 'A. Writer' || char(10) || 'B. Writer', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO entries VALUES(?, 1, ?, 0, ?, ?, 'a note', 'Two', '2026-12-31T10:00:00Z', 'yellow', 'dotted')`,
		book, id, start, text); err != nil {
		t.Fatal(err)
	}
}

func TestSend(t *testing.T) {
	testKobo(t)
	const at = "/body[1]/DocFragment[2]/body[1]/div[1]/div[1]"
	addHighlight(t, "h1", "k1", at+"/p[1]/span[1]/text()[1].4", "old sea")
	addHighlight(t, "h2", "k2", at, "words")

	var imported []int // rows in each import
	var first, last map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "secret" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/annotations/import/read":
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			var rows []map[string]string
			_ = json.NewDecoder(f).Decode(&rows)
			last = rows[0]
			book := map[string]any{"match": "none", "candidates": []any{}, "rows": rows}
			if rows[0]["book"] == "The Old Sea" {
				book["match"], book["candidates"] = "title", []any{map[string]int{"bookId": 7}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"books": []any{book}})
		case "/api/v1/annotations/import":
			var body struct {
				BookID int                 `json:"bookId"`
				Rows   []map[string]string `json:"rows"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.BookID != 7 {
				t.Errorf("imported into book %d", body.BookID)
			}
			if first == nil {
				first = body.Rows[0]
			}
			imported = append(imported, len(body.Rows))
			_ = json.NewEncoder(w).Encode(map[string]int{"added": 1, "unchanged": len(body.Rows) - 1})
		}
	}))
	defer server.Close()
	settings := func(key string) {
		text := "\ufeffurl = " + server.URL + "/\r\nkey = " + key + "\r\n"
		if err := os.WriteFile(filepath.Join(onboard, "kobalt-highlights.ini"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	settings("wrong")
	if _, err := send(true); err == nil || !strings.Contains(err.Error(), "refused the key") {
		t.Fatalf("wrong key: %v", err)
	}
	settings("secret")
	result, err := send(true)
	if want := "Added to BookOrbit: 1\nNo single match in BookOrbit: Unknown"; err != nil || result != want {
		t.Fatalf("got %q, %v", result, err)
	}
	want := map[string]string{"book": "The Old Sea", "author": "A. Writer, B. Writer", "text": "old sea", "note": "a note",
		"chapter": "Two", "color": "yellow", "style": "underline", "highlightedAt": "2026-12-31T10:00:00Z",
		"cfi": "epubcfi(/6/4!/4/4,/1:4,/1:11)"}
	if !reflect.DeepEqual(first, want) {
		t.Errorf("sent %v, want %v", first, want)
	}
	if len(imported) != 1 || last["book"] != "Unknown" {
		t.Errorf("imports %v, last read %v", imported, last)
	}
	if _, err := os.Stat(filepath.Join(onboard, "kobalt-highlights.ini")); !os.IsNotExist(err) {
		t.Error("the settings file with the key stayed in the main folder")
	}

	// The same words marked again elsewhere go together with the first ones, or BookOrbit would take them for a repeat.
	addHighlight(t, "h3", "k1", at+"/p[2]/span[1]/text()[1].9", "old sea")
	if result, err = send(true); err != nil || !strings.HasPrefix(result, "Added to BookOrbit: 1\nNo single") {
		t.Fatalf("got %q, %v", result, err)
	}
	if !reflect.DeepEqual(imported, []int{1, 2}) {
		t.Errorf("imports had %v rows", imported)
	}

	// Once the book is linked by hand it is sent, and then nothing is left.
	kept := filepath.Join(home, "kobalt-highlights.ini")
	data, _ := os.ReadFile(kept)
	_ = os.WriteFile(kept, append(data, "book Unknown = 7\n"...), 0o644)
	if result, err = send(true); err != nil || result != "Added to BookOrbit: 1" {
		t.Fatalf("got %q, %v", result, err)
	}
	if result, err = send(true); err != nil || result != nothingNew {
		t.Fatalf("got %q, %v", result, err)
	}
}

func TestSettings(t *testing.T) {
	for text, want := range map[string]string{
		"url = https://books.example.org\nkey = x":     "",
		"url = http://books.example.org\nkey = x":      "https://",
		"url = https://bookorbit.example.com\nkey = x": "example address",
		"url = https://books.example.org\nkey =":       "no key",
	} {
		_, err := parseConfig([]byte(text))
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
}
