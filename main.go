// kobalt-highlights sends the highlights Kobalt saved on this Kobo to BookOrbit.
//
//	auto    start sending in the background and stay quiet (for when Wi-Fi turns on)
//	menu    start sending in the background and print what happened (for NickelMenu)
//	send    send now and print the result
//	last    print the last result

// Trust the certificate authorities built in here, whatever the Kobo's own list holds.
//
//go:debug x509usefallbackroots=1
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback"
)

const (
	waitForWifi = 45 * time.Second
	waitInAll   = 3 * time.Minute
	runCopy     = "/tmp/kobalt-highlights-run"
	lockFile    = "/tmp/kobalt-highlights.lock"
	waiting     = "Waiting for Wi-Fi."
	sending     = "Sending highlights."
	nothingNew  = "No new highlights to send."
	lookLater   = " Tap \"Highlights - last result\" in a minute."
)

// version is set by build.sh.
var version = "dev"

var (
	onboard = env("KOBALT_HIGHLIGHTS_ONBOARD", "/mnt/onboard")
	home    = filepath.Join(onboard, ".adds/kobalt-highlights")
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	command := "send"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	switch command {
	case "auto":
		if err := start("send-quiet"); err != nil {
			setStatus("Could not start: " + err.Error())
		}
	case "menu":
		fmt.Println(menu())
	case "version":
		fmt.Println(version)
	case "last":
		if text := status(); text != "" {
			fmt.Println(text)
		} else {
			fmt.Println("Nothing has been sent yet.")
		}
	case "send":
		fmt.Println(sendLocked(false))
	case "send-quiet":
		sendLocked(true)
	default:
		fmt.Println("Use: kobalt-highlights auto | menu | send | last | version")
	}
}

// The name must not end in .txt: firmware 4.17+ can list text files as books, even in hidden folders.
func statusFile() string { return filepath.Join(home, "last-result.log") }

func status() string {
	data, _ := os.ReadFile(statusFile())
	return strings.TrimSpace(string(data))
}

func setStatus(text string) {
	_ = os.WriteFile(statusFile(), []byte(text+"\n"), 0o644)
	_ = os.Remove(filepath.Join(home, "last-result.txt")) // left by the first version
}

var errBusy = errors.New("already sending")

// start sends from a copy in /tmp, so that it never keeps the Kobo's storage busy when a cable is plugged in.
func start(command string) error {
	unlock, err := lock()
	if err != nil {
		return errBusy
	}
	defer unlock()
	self, err := os.Executable()
	if err == nil {
		_ = os.Remove(runCopy)
		if err = copyFile(self, runCopy); err == nil {
			err = os.Chmod(runCopy, 0o755)
		}
	}
	if err != nil {
		return err
	}
	c := exec.Command(runCopy, command)
	c.Dir = "/"
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}

// menu returns within a few seconds: NickelMenu freezes the screen, and Wi-Fi can't connect, until it does.
func menu() string {
	before := status()
	setStatus(sending)
	if err := start("send"); err != nil {
		setStatus(before)
		if errors.Is(err, errBusy) {
			return "Highlights are already being sent." + lookLater
		}
		return "Could not start: " + err.Error()
	}
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		switch now := status(); now {
		case sending:
		case waiting:
			return waiting + lookLater
		default:
			return now
		}
	}
	return sending + lookLater
}

func lock() (func(), error) {
	f, err := os.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// sendLocked leaves the last result alone when it is quiet and there was nothing to do.
func sendLocked(quiet bool) string {
	var unlock func()
	err := errBusy
	for try := 0; try < 20 && err != nil; try++ { // the starter may still hold the lock for a moment
		if try > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		unlock, err = lock()
	}
	if err != nil {
		return "Highlights are already being sent."
	}
	defer unlock()
	result, err := send(quiet)
	if quiet && err == nil && result == nothingNew {
		return result
	}
	if err != nil {
		result = strings.TrimSpace(result + "\n" + err.Error())
	}
	setStatus(time.Now().Format("Jan 2, 15:04") + "\n" + result)
	return result
}

type config struct {
	url, key string
	books    map[string]int // titles linked by hand to a BookOrbit book number
}

// loadConfig reads kobalt-highlights.ini from the Kobo's main folder and, once it is complete, keeps it in ours.
func loadConfig() (config, error) {
	dropped, kept := filepath.Join(onboard, "kobalt-highlights.ini"), filepath.Join(home, "kobalt-highlights.ini")
	if data, err := os.ReadFile(dropped); err == nil {
		c, err := parseConfig(data)
		if err == nil {
			err = os.Rename(dropped, kept)
		}
		return c, err
	}
	data, err := os.ReadFile(kept)
	if err != nil {
		return config{}, errors.New("No key yet. Put kobalt-highlights.ini in the Kobo's main folder.")
	}
	return parseConfig(data)
}

func parseConfig(data []byte) (config, error) {
	c := config{books: map[string]int{}}
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}
		at := strings.LastIndex(line, "=")
		if at < 0 {
			continue
		}
		name, value := strings.TrimSpace(line[:at]), strings.TrimSpace(line[at+1:])
		if title, ok := strings.CutPrefix(name, "book "); ok {
			c.books[strings.ToLower(strings.TrimSpace(title))] = number(value, 0)
		} else if name == "url" {
			c.url = strings.TrimRight(value, "/")
		} else if name == "key" {
			c.key = value
		}
	}
	if strings.Contains(c.url, "bookorbit.example.com") {
		return c, errors.New("kobalt-highlights.ini still has the example address in it.")
	}
	if c.url == "" || c.key == "" {
		return c, errors.New("kobalt-highlights.ini has no address or no key in it.")
	}
	// The key must not cross the network in the open. Plain http is only for tests on one machine.
	if !strings.HasPrefix(c.url, "https://") && !strings.HasPrefix(c.url, "http://127.0.0.1:") {
		return c, errors.New("The address in kobalt-highlights.ini must start with https://")
	}
	return c, nil
}

func sentFile() string { return filepath.Join(home, "sent.json") }

func readSent() (map[string]bool, error) {
	sent := map[string]bool{}
	data, err := os.ReadFile(sentFile())
	if errors.Is(err, os.ErrNotExist) {
		return sent, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &sent)
	}
	if err != nil {
		// BookOrbit skips what it already has, so starting over is safe.
		return map[string]bool{}, nil
	}
	return sent, nil
}

func writeSent(sent map[string]bool) error {
	data, err := json.Marshal(sent)
	if err != nil {
		return err
	}
	next := sentFile() + ".new"
	if err := os.WriteFile(next, data, 0o644); err != nil {
		return err
	}
	return os.Rename(next, sentFile())
}

func send(quiet bool) (string, error) {
	settings, err := loadConfig()
	if err != nil {
		return "", err
	}
	all, err := readHighlights(onboard)
	if err != nil {
		return "", err
	}
	sent, err := readSent()
	if err != nil {
		return "", err
	}
	var order []string
	groups := map[string][]highlight{}
	for _, h := range all {
		if sent[h.id] {
			continue
		}
		if groups[h.identity] == nil {
			order = append(order, h.identity)
		}
		groups[h.identity] = append(groups[h.identity], h)
	}
	if len(order) == 0 {
		return nothingNew, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitInAll)
	defer cancel()
	s := newServer(ctx, settings, quiet)
	var added, already, unplaced int
	var unmatched []string
	summary := func() string {
		lines := []string{fmt.Sprintf("Added to BookOrbit: %d", added)}
		if already > 0 {
			lines = append(lines, fmt.Sprintf("Already there: %d", already))
		}
		if unplaced > 0 {
			lines = append(lines, fmt.Sprintf("Added without a place in the book: %d", unplaced))
		}
		for _, title := range unmatched {
			lines = append(lines, "No single match in BookOrbit: "+shorten(title, 60))
		}
		return strings.Join(lines, "\n")
	}
	for _, identity := range order {
		list := withTwins(groups[identity], all, sent)
		twins := len(list) - len(groups[identity])
		addPlaces(onboard, list)
		matched, r, err := s.sendBook(list)
		if err != nil {
			if added+already+len(unmatched) > 0 {
				return summary(), err
			}
			return "", err
		}
		if !matched {
			unmatched = append(unmatched, list[0].title)
			continue
		}
		added += r.Added
		already += max(0, r.Unchanged-twins)
		unplaced += r.Unplaced
		for _, h := range list {
			sent[h.id] = true
		}
		if err := writeSent(sent); err != nil {
			return summary(), fmt.Errorf("Could not save the list of sent highlights: %v", err)
		}
	}
	return summary(), nil
}

// withTwins adds highlights sent earlier that mark the same words as a new one. BookOrbit counts how often
// the words are marked, so on its own the second place would look like the first one again.
func withTwins(list, all []highlight, sent map[string]bool) []highlight {
	words := func(h highlight) string { return strings.ToLower(string(visible(h.text))) }
	wanted := map[string]bool{}
	for _, h := range list {
		wanted[words(h)] = true
	}
	for _, h := range all {
		if h.identity == list[0].identity && sent[h.id] && wanted[words(h)] {
			list = append(list, h)
		}
	}
	return list
}

func shorten(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

type server struct {
	ctx      context.Context
	settings config
	client   *http.Client
	started  time.Time
	reached  bool
	quiet    bool
}

func newServer(ctx context.Context, settings config, quiet bool) *server {
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	if file := os.Getenv("KOBALT_HIGHLIGHTS_CA"); file != "" { // for tests
		pool := x509.NewCertPool()
		data, _ := os.ReadFile(file)
		pool.AppendCertsFromPEM(data)
		transport.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Minute,
		// A redirect could carry the key to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &server{ctx: ctx, settings: settings, client: client, started: time.Now(), quiet: quiet}
}

func (s *server) post(path, contentType string, body []byte, into any) error {
	for {
		request, err := http.NewRequestWithContext(s.ctx, "POST", s.settings.url+"/api/v1/"+path, bytes.NewReader(body))
		if err != nil {
			return errors.New("The BookOrbit address in the settings is not valid.")
		}
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("X-Api-Key", s.settings.key)
		request.Header.Set("User-Agent", "kobalt-highlights/"+version)
		response, err := s.client.Do(request)
		if err != nil {
			var certificate *tls.CertificateVerificationError
			if errors.As(err, &certificate) {
				return errors.New("BookOrbit's certificate was not accepted. Check the Kobo's date and time.")
			}
			if !s.reached && s.ctx.Err() == nil && time.Since(s.started) < waitForWifi {
				if !s.quiet {
					setStatus(waiting)
				}
				time.Sleep(2 * time.Second)
				continue
			}
			return errors.New("Could not reach BookOrbit. Check the Wi-Fi and try again.")
		}
		s.reached = true
		data, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
		response.Body.Close()
		if err != nil {
			return errors.New("The connection to BookOrbit was lost. Try again.")
		}
		switch code := response.StatusCode; {
		case code == 401:
			return errors.New("BookOrbit refused the key. It may have expired or been revoked.")
		case code == 403:
			return errors.New("BookOrbit refused: the key needs read and write access.")
		case code != 200:
			return fmt.Errorf("BookOrbit answered with error %d.", code)
		}
		if json.Unmarshal(data, into) != nil {
			return errors.New("BookOrbit's answer was not understood.")
		}
		return nil
	}
}

var styles = map[string]string{"shaded": "highlight", "underline": "underline", "dotted": "underline"}

type importResult struct {
	Added     int `json:"added"`
	Unchanged int `json:"unchanged"`
	Unplaced  int `json:"unplaced"`
}

// sendBook takes the same two steps as BookOrbit's Import highlights window: name the book, then import it.
func (s *server) sendBook(list []highlight) (matched bool, result importResult, err error) {
	entries := make([]map[string]string, len(list))
	for i, h := range list {
		style := styles[h.style]
		if style == "" {
			style = "highlight"
		}
		entries[i] = map[string]string{"book": h.title, "author": h.author, "text": h.text, "note": h.note,
			"chapter": h.chapter, "color": h.color, "style": style, "highlightedAt": h.created, "cfi": h.place}
	}
	file, err := json.Marshal(entries)
	if err != nil {
		return false, result, err
	}
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, _ := w.CreateFormFile("file", "kobalt-highlights.json")
	_, _ = part.Write(file)
	_ = w.Close()

	var read struct {
		Books []struct {
			Match      string `json:"match"`
			Candidates []struct {
				BookID int `json:"bookId"`
			} `json:"candidates"`
			Rows []json.RawMessage `json:"rows"`
		} `json:"books"`
	}
	if err := s.post("annotations/import/read", w.FormDataContentType(), form.Bytes(), &read); err != nil {
		return false, result, err
	}
	if len(read.Books) != 1 {
		return false, result, errors.New("BookOrbit's answer was not understood.")
	}
	found := read.Books[0]
	id := s.settings.books[strings.ToLower(list[0].title)]
	if id == 0 && (found.Match == "isbn" || found.Match == "title") && len(found.Candidates) == 1 {
		id = found.Candidates[0].BookID
	}
	if id == 0 {
		return false, result, nil
	}
	body, err := json.Marshal(map[string]any{"bookId": id, "rows": found.Rows})
	if err != nil {
		return false, result, err
	}
	err = s.post("annotations/import", "application/json", body, &result)
	return err == nil, result, err
}
