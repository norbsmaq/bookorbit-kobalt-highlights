package main

// Works out where a highlight is in the original EPUB, as an EPUB CFI, from the
// Kobo's own copy of the book and the position Kobalt saved. BookOrbit checks
// the CFI against the words, so a wrong one is ignored rather than trusted.

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

type node struct {
	name     string // empty for text
	attrs    map[string]string
	text     string
	parent   *node
	children []*node
}

func parseXML(r io.Reader) (*node, error) {
	d := xml.NewDecoder(r)
	d.Strict = false
	d.Entity = xml.HTMLEntity
	root := &node{name: "#root"}
	at := root
	for {
		token, err := d.Token()
		if err == io.EOF {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local, attrs: map[string]string{}, parent: at}
			for _, a := range t.Attr {
				n.attrs[a.Name.Local] = a.Value
			}
			at.children = append(at.children, n)
			at = n
		case xml.EndElement:
			if at.parent == nil {
				return nil, errors.New("unbalanced markup")
			}
			at = at.parent
		case xml.CharData:
			at.children = append(at.children, &node{text: string(t), parent: at})
		}
	}
}

func (n *node) elements(name string) []*node {
	var out []*node
	for _, c := range n.children {
		if c.name != "" && (name == "" || c.name == name) {
			out = append(out, c)
		}
	}
	return out
}

func (n *node) find(name string) []*node {
	var out []*node
	for _, c := range n.children {
		if c.name == name {
			out = append(out, c)
		}
		out = append(out, c.find(name)...)
	}
	return out
}

// The tags added when an EPUB becomes a KEPUB. The CFI is for the book without them.
func (n *node) koboWrapper() bool {
	if n.name == "span" {
		for _, class := range strings.Fields(n.attrs["class"]) {
			if class == "koboSpan" {
				return true
			}
		}
	}
	return n.name == "div" && (n.attrs["id"] == "book-columns" || n.attrs["id"] == "book-inner")
}

func ignored(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("\u00ad\u200b\u200c\u200d\u2060\ufeff", r)
}

func visible(s string) []rune {
	var out []rune
	for _, r := range s {
		if !ignored(r) {
			out = append(out, r)
		}
	}
	return out
}

type letter struct {
	r      rune
	run    []int // CFI steps to the text the letter is in
	offset int   // UTF-16 offset in that text
}

type chapter struct {
	body    *node
	letters []letter
	first   map[*node]int
}

func newChapter(r io.Reader) (*chapter, error) {
	root, err := parseXML(r)
	if err != nil {
		return nil, err
	}
	for _, document := range root.elements("") {
		for i, e := range document.elements("") {
			if e.name == "body" {
				c := &chapter{body: e, first: map[*node]int{}}
				c.walk(e, &walkState{path: []int{2 * (i + 1)}})
				return c, nil
			}
		}
	}
	return nil, errors.New("chapter has no body")
}

type walkState struct {
	path             []int
	elements, offset int
}

func (s *walkState) child(step int) []int {
	return append(append([]int(nil), s.path...), step)
}

func (c *chapter) walk(n *node, s *walkState) {
	for _, child := range n.children {
		switch {
		case child.name == "":
			c.first[child] = len(c.letters)
			run := s.child(2*s.elements + 1)
			for _, r := range child.text {
				if !ignored(r) {
					c.letters = append(c.letters, letter{r, run, s.offset})
				}
				s.offset += utf16.RuneLen(r)
			}
		case child.koboWrapper():
			c.walk(child, s)
		default:
			s.elements++
			s.offset = 0
			c.walk(child, &walkState{path: s.child(2 * s.elements)})
		}
	}
}

var (
	textStep    = regexp.MustCompile(`^text\(\)(?:\[(\d+)\])?(?:\.(\d+))?$`)
	elementStep = regexp.MustCompile(`^(?:[\w-]+:)?([\w-]+)(?:\[(\d+)\])?(?:\.\d+)?$`)
	startPath   = regexp.MustCompile(`^/body(?:\[1\])?/DocFragment(?:\[(\d+)\])?/body(?:\[1\])?(/.*)?$`)
)

func number(s string, fallback int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return fallback
}

// position is the letter a CREngine path points at, or -1 when the path doesn't fit the chapter.
func (c *chapter) position(steps []string) int {
	at := c.body
	for _, step := range steps {
		if m := textStep.FindStringSubmatch(step); m != nil {
			var texts, filled []*node
			for _, child := range at.children {
				if child.name == "" {
					texts = append(texts, child)
					if strings.TrimSpace(child.text) != "" {
						filled = append(filled, child)
					}
				}
			}
			i := number(m[1], 1) - 1
			if i >= len(texts) {
				texts = filled
			}
			if i < 0 || i >= len(texts) {
				return -1
			}
			runes := []rune(texts[i].text)
			end := min(number(m[2], 0), len(runes))
			return c.first[texts[i]] + len(visible(string(runes[:end])))
		}
		m := elementStep.FindStringSubmatch(step)
		if m == nil {
			return -1
		}
		same := at.elements(m[1])
		i := number(m[2], 1) - 1
		if i < 0 || i >= len(same) {
			return -1
		}
		at = same[i]
	}
	best := -1
	for text, first := range c.first {
		for n := text; n != nil; n = n.parent {
			if n == at && (best < 0 || first < best) {
				best = first
			}
		}
	}
	return best
}

func steps(parts []int) string {
	var b strings.Builder
	for _, p := range parts {
		fmt.Fprintf(&b, "/%d", p)
	}
	return b.String()
}

func (c *chapter) cfi(spine int, path []string, quote string) string {
	needle := visible(quote)
	if len(needle) == 0 {
		return ""
	}
	var places []int
next:
	for i := 0; i+len(needle) <= len(c.letters); i++ {
		for j, r := range needle {
			if c.letters[i+j].r != r {
				continue next
			}
		}
		places = append(places, i)
	}
	if len(places) == 0 {
		return ""
	}
	place := places[0]
	if len(places) > 1 {
		target := c.position(path)
		if target < 0 {
			return ""
		}
		for _, p := range places {
			if distance(p, target) < distance(place, target) {
				place = p
			}
		}
	}
	from, to := c.letters[place], c.letters[place+len(needle)-1]
	shared := 0
	for shared < min(len(from.run), len(to.run))-1 && from.run[shared] == to.run[shared] {
		shared++
	}
	return fmt.Sprintf("epubcfi(/6/%d!%s,%s:%d,%s:%d)", 2*(spine+1), steps(from.run[:shared]),
		steps(from.run[shared:]), from.offset, steps(to.run[shared:]), to.offset+utf16.RuneLen(to.r))
}

func distance(a, b int) int {
	return max(a-b, b-a)
}

type book struct {
	zip      *zip.ReadCloser
	spine    []string
	chapters map[int]*chapter
}

func openBook(file string) (*book, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, err
	}
	b := &book{zip: z, chapters: map[int]*chapter{}}
	if err := b.readSpine(); err != nil {
		z.Close()
		return nil, err
	}
	return b, nil
}

func (b *book) xml(name string) (*node, error) {
	f, err := b.zip.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseXML(f)
}

func (b *book) readSpine() error {
	container, err := b.xml("META-INF/container.xml")
	if err != nil {
		return err
	}
	roots := container.find("rootfile")
	if len(roots) == 0 {
		return errors.New("book has no package file")
	}
	opf := roots[0].attrs["full-path"]
	pkg, err := b.xml(opf)
	if err != nil {
		return err
	}
	files := map[string]string{}
	for _, item := range pkg.find("item") {
		files[item.attrs["id"]] = item.attrs["href"]
	}
	for _, ref := range pkg.find("itemref") {
		if href, ok := files[ref.attrs["idref"]]; ok {
			if plain, err := url.PathUnescape(href); err == nil {
				href = plain
			}
			b.spine = append(b.spine, path.Join(path.Dir(opf), href))
		}
	}
	return nil
}

func (b *book) cfi(start, quote string) string {
	m := startPath.FindStringSubmatch(start)
	if m == nil {
		return ""
	}
	i := number(m[1], 1) - 1
	if i < 0 || i >= len(b.spine) {
		return ""
	}
	if _, seen := b.chapters[i]; !seen {
		b.chapters[i] = nil
		if f, err := b.zip.Open(b.spine[i]); err == nil {
			b.chapters[i], _ = newChapter(f)
			f.Close()
		}
	}
	if b.chapters[i] == nil {
		return ""
	}
	var path []string
	for _, step := range strings.Split(m[2], "/") {
		if step != "" {
			path = append(path, step)
		}
	}
	return b.chapters[i].cfi(i, path, quote)
}
