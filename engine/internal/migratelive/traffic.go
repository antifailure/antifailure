// Package migratelive says what visitors of the release that runs today would feel while a
// migration changes its database. It asks the pages steadily, and compares every answer
// with those from before the migration and with the times in which a table was closed.
package migratelive

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

const (
	// Every is how often each page is asked.
	Every = 300 * time.Millisecond
	// MaxPages keeps the requests at a rate that one computer can answer.
	MaxPages = 10
	// GiveUp is how long a request waits for its answer.
	GiveUp = 30 * time.Second
	// waiting is how many requests for one page may be on their way. A closed table would
	// otherwise pile them up without end, and the first ones already show how long it takes.
	waiting = 20
)

// Answer is one request and what came back.
type Answer struct {
	Page       string
	Sent, Done time.Time
	// Status is 0 when nothing came back. Late says that nobody waited any longer.
	Status int
	Late   bool
	// Size is how many bytes came, and Type of what kind, such as text/html.
	Size int64
	Type string
}

func (a Answer) took() time.Duration { return a.Done.Sub(a.Sent) }

// Client asks one application and nothing else: a redirect is an answer.
func Client() *http.Client {
	return airgap.SameOriginClient(airgap.SiteLoadTest, GiveUp, 0)
}

// ask sends one request. It repeats nothing of the answer but its status, its size and its
// type, because the text of a page or of an error can hold a row or a token. to is where in
// the application a redirect leads.
func ask(ctx context.Context, c *http.Client, base, page string) (a Answer, to *url.URL) {
	ctx, cancel := context.WithTimeout(ctx, GiveUp)
	defer cancel()
	a = Answer{Page: page, Sent: time.Now()}
	defer func() { a.Done = time.Now() }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+page, nil)
	if err != nil {
		return a, nil
	}
	// The mark of every generator here, so that an application can tell them from people.
	req.Header.Set("X-Antifailure-Load", "1")
	res, err := c.Do(req)
	if err == nil {
		a.Size, err = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<22))
		_ = res.Body.Close()
		a.Type, _, _ = mime.ParseMediaType(res.Header.Get("Content-Type"))
	}
	a.Done = time.Now()
	if err != nil {
		a.Late = a.took() >= GiveUp
		return a, nil
	}
	a.Status = res.StatusCode
	if airgap.LeadsInside(res) {
		to, _ = res.Location()
	}
	return a, to
}

// Traffic asks the pages at an even pace until it is stopped.
//
// It never waits for an answer before it asks again. People do not either, and traffic
// that waits stops asking exactly while the application is stuck.
type Traffic struct {
	stop    chan struct{}
	all     sync.WaitGroup
	mu      sync.Mutex
	answers []Answer
}

// Start begins to ask. When ctx ends, so do the requests that are on their way.
func Start(ctx context.Context, base string, pages []string) *Traffic {
	t := &Traffic{stop: make(chan struct{})}
	client := Client()
	for i, page := range pages {
		t.all.Add(1)
		go func() {
			defer t.all.Done()
			t.keepAsking(ctx, client, base, page, Every*time.Duration(i)/time.Duration(len(pages)))
		}()
	}
	return t
}

func (t *Traffic) keepAsking(ctx context.Context, client *http.Client, base, page string, first time.Duration) {
	slots := make(chan struct{}, waiting)
	// The pages take turns, so that they do not all go out together.
	next := time.NewTimer(first)
	defer next.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-ctx.Done():
			return
		case <-next.C:
		}
		next.Reset(Every)
		select {
		case slots <- struct{}{}:
		default:
			continue
		}
		t.all.Add(1)
		go func() {
			defer t.all.Done()
			defer func() { <-slots }()
			a, _ := ask(ctx, client, base, page)
			if ctx.Err() != nil {
				return // we ended it, and not the application
			}
			t.mu.Lock()
			t.answers = append(t.answers, a)
			t.mu.Unlock()
		}()
	}
}

// Stop asks nothing more and waits for the requests that are on their way, because how
// long they take is the answer.
func (t *Traffic) Stop() []Answer {
	close(t.stop)
	t.all.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.answers
}

// Choose opens each page a few times, and keeps those a visitor can see. A page that sends
// visitors to another one of the application is replaced by that one: its own answer is
// quick whatever happens to the database. barred says which of those may not be opened.
//
// left are the pages that were not kept, with the reason. names are what to print for the
// pages that the application led to, because their address can hold a token.
func Choose(
	ctx context.Context, base string, pages []string, barred func(page string) bool,
) (keep []string, left []Page, names map[string]string) {
	client := Client()
	seen, names := map[string]bool{}, map[string]string{}
	taken := map[string]bool{}
	for _, page := range pages {
		taken[page] = true
	}
	for i := 0; i < len(pages) && ctx.Err() == nil; i++ {
		page := pages[i]
		if seen[page] {
			continue
		}
		seen[page] = true
		if len(keep) == MaxPages {
			left = append(left, Page{Path: shown(names, page), Why: "only " + strconv.Itoa(MaxPages) + " pages are asked in one run"})
			continue
		}
		var a Answer
		var at *url.URL
		for range 2 { // the first one can take long, because the application has just started
			a, at = ask(ctx, client, base, page)
		}
		switch {
		case a.Status == 0:
			left = append(left, Page{Path: shown(names, page), Why: "it did not answer before the migration"})
		case at != nil:
			to := at.EscapedPath() // without its query, which can hold a token
			why := "it sends visitors on to " + cmp.Or(lead(to), "another page")
			if barred(to) {
				why += ". " + Barred
			} else if !seen[to] {
				// Next, so that it takes this one's place.
				pages = append(pages[:i+1:i+1], append([]string{to}, pages[i+1:]...)...)
				if name := lead(to); name != to && !taken[to] {
					name = cmp.Or(name, "the page behind "+shown(names, page))
					for n, plain := 2, name; taken[name]; n++ {
						name = fmt.Sprintf("%s (%d)", plain, n)
					}
					names[to], taken[name] = name, true
				}
			}
			left = append(left, Page{Path: shown(names, page), Status: a.Status, Why: why})
		case a.Status/100 != 2:
			left = append(left, Page{Path: shown(names, page), Status: a.Status, Why: "it answers " + strconv.Itoa(a.Status) +
				" to a visitor who is not signed in"})
		default:
			keep = append(keep, page)
		}
	}
	return keep, left, names
}

// Barred is why a page of the manifest is not opened.
const Barred = "unsafe_routes in antifailure.yaml says that it may not be opened"

func shown(names map[string]string, page string) string { return cmp.Or(names[page], page) }

var plainWord = regexp.MustCompile(`^[A-Za-z_-]{0,20}$`)

// lead is the first part of a path, or nothing when it does not look like a word.
func lead(path string) string {
	first, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch {
	case !plainWord.MatchString(first):
		return ""
	case rest != "":
		return "/" + first + "/…"
	}
	return "/" + first
}

// Usable is the path of a page that can be asked, or why it cannot.
func Usable(route string) (page, why string) {
	page = strings.TrimSpace(route)
	if method, path, two := strings.Cut(page, " "); two {
		if !strings.EqualFold(method, http.MethodGet) {
			return "", "only GET is sent, because everything else can change data"
		}
		page = strings.TrimSpace(path)
	}
	u, err := url.ParseRequestURI(page)
	switch {
	case !strings.HasPrefix(page, "/") || strings.HasPrefix(page, "//") || err != nil || strings.Contains(page, "#"):
		return "", "it is not a path such as /orders"
	case strings.ContainsAny(page, "*{}"):
		return "", "it stands for many pages, and one of them has to be named"
	}
	return u.RequestURI(), ""
}
