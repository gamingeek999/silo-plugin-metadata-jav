package main

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Record is one film: every site's facts about a code, merged.
type Record struct {
	Work
	Code   Code
	Poster string
	Cover  string
	// Found holds the sites that themselves list this film. Each plugin answers
	// only when one of its own sites does, so two plugins agreeing is real
	// agreement and Silo can rely on it. FC2 is a site of both: its number is
	// looked up in the shop that issued it, so there is nothing to corroborate.
	Found map[string]bool
}

func (r *Record) Year() int { return firstInt(r.Date) }

// Result is the outcome of asking every site.
type Result struct {
	Records []*Record
	Errs    map[string]error
}

type cached struct {
	done    chan struct{}
	result  *Result
	expires time.Time
}

type Lookup struct {
	sources []Source
	images  *http.Client
	mu      sync.Mutex
	cache   map[string]*cached
}

const (
	keepFound   = 12 * time.Hour
	keepMissing = 30 * time.Minute
	keepFailed  = time.Minute
	lookupLimit = 45 * time.Second
	maxCache    = 2000
)

func NewLookup(sources ...Source) *Lookup {
	return &Lookup{
		sources: sources,
		cache:   map[string]*cached{},
		images: &http.Client{Timeout: 10 * time.Second,
			// FANZA answers a missing picture with a redirect to a placeholder.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// Get asks every site once per code; providers asking together share the answer.
func (l *Lookup) Get(ctx context.Context, code Code) (*Result, error) {
	key := code.Shop + code.String()
	l.mu.Lock()
	c := l.cache[key]
	if c == nil || (!c.expires.IsZero() && time.Now().After(c.expires)) {
		if len(l.cache) >= maxCache {
			for k, old := range l.cache {
				if !old.expires.IsZero() {
					delete(l.cache, k)
				}
			}
		}
		c = &cached{done: make(chan struct{})}
		l.cache[key] = c
		go func() {
			// Detached: one caller giving up must not fail the others.
			work, cancel := context.WithTimeout(context.Background(), lookupLimit)
			defer cancel()
			r := l.fetch(work, code)
			keep := keepFound
			if len(r.Records) == 0 {
				keep = keepMissing
			}
			if len(r.Errs) > 0 {
				keep = keepFailed
			}
			l.mu.Lock()
			c.result, c.expires = r, time.Now().Add(keep)
			l.mu.Unlock()
			close(c.done)
		}()
	}
	l.mu.Unlock()
	select {
	case <-c.done:
		return c.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *Lookup) fetch(ctx context.Context, code Code) *Result {
	works := make([][]Work, len(l.sources))
	errs := make([]error, len(l.sources))
	var wg sync.WaitGroup
	for i, s := range l.sources {
		if code.isFC2() != (s.ID() == "fc2") {
			continue // only FC2 lists its articles, and nothing else
		}
		wg.Go(func() { works[i], errs[i] = s.Lookup(ctx, code) })
	}
	wg.Wait()
	res := &Result{Errs: map[string]error{}}
	for i, s := range l.sources {
		if errs[i] != nil {
			res.Errs[s.ID()] = errs[i]
		}
		for _, w := range works[i] {
			res.add(s.ID(), code, w)
		}
	}
	for _, r := range res.Records {
		wg.Go(func() { l.pickArt(ctx, r) })
	}
	wg.Wait()
	return res
}

// add merges a site's work into the film it describes. A few codes were used
// by two studios (ABF-068), so the title or the date has to agree as well.
func (res *Result) add(source string, code Code, w Work) {
	for _, r := range res.Records {
		if !r.Found[source] && sameFilm(r.Work, w) {
			r.merge(w)
			r.Found[source] = true
			return
		}
	}
	res.Records = append(res.Records, &Record{Work: w, Code: code, Found: map[string]bool{source: true}})
}

func sameFilm(a, b Work) bool {
	if titleOverlap(a.Title, b.Title) >= 0.5 {
		return true
	}
	da, errA := time.Parse(time.DateOnly, a.Date)
	db, errB := time.Parse(time.DateOnly, b.Date)
	return errA == nil && errB == nil && da.Sub(db).Abs() <= 45*24*time.Hour
}

// titleOverlap is the share of the shorter title's character pairs that the
// other title has too. Sites censor and trim titles differently.
func titleOverlap(a, b string) float64 {
	pa, pb := pairs(a), pairs(b)
	if len(pa) > len(pb) {
		pa, pb = pb, pa
	}
	if len(pa) == 0 {
		return 0
	}
	n := 0
	for p := range pa {
		if pb[p] {
			n++
		}
	}
	return float64(n) / float64(len(pa))
}

func pairs(s string) map[[2]rune]bool {
	out := map[[2]rune]bool{}
	var prev rune
	for _, r := range strings.ToLower(s) {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			continue
		}
		if prev != 0 {
			out[[2]rune{prev, r}] = true
		}
		prev = r
	}
	return out
}

// merge fills gaps; the site asked first keeps what it already gave.
func (r *Record) merge(w Work) {
	fill := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	fill(&r.Title, w.Title)
	fill(&r.Overview, w.Overview)
	fill(&r.Date, w.Date)
	fill(&r.Studio, w.Studio)
	fill(&r.Label, w.Label)
	fill(&r.Series, w.Series)
	fill(&r.Director, w.Director)
	if r.Runtime == 0 {
		r.Runtime = w.Runtime
	}
	if len(r.Genres) == 0 {
		r.Genres = w.Genres
	}
	if len(r.Cast) == 0 {
		r.Cast = w.Cast
	} else if len(r.Cast) == 1 && len(w.Cast) == 1 && r.Cast[0].Roman == "" {
		// With one performer on both sites there is no doubt who is who.
		r.Cast[0].Roman = w.Cast[0].Roman
	}
	r.Posters = append(r.Posters, w.Posters...)
	r.Covers = append(r.Covers, w.Covers...)
}

var (
	dmmMonoRE    = regexp.MustCompile(`^https?://pics\.dmm\.co\.jp/mono/movie/(?:adult/)?(.+)$`)
	dmmDigitalRE = regexp.MustCompile(`^https?://pics\.dmm\.co\.jp/+digital/(.+)$`)
)

// highRes maps a FANZA picture to its large version (1000+ pixels wide rather
// than 147 for a poster), which exists for most but not all titles.
func highRes(u string) string {
	if m := dmmMonoRE.FindStringSubmatch(u); m != nil {
		return "https://awsimgsrc.dmm.co.jp/pics_dig/mono/movie/" + m[1]
	}
	if m := dmmDigitalRE.FindStringSubmatch(u); m != nil {
		return "https://awsimgsrc.dmm.co.jp/pics_dig/digital/" + m[1]
	}
	return ""
}

func (l *Lookup) pickArt(ctx context.Context, r *Record) {
	r.Poster = l.firstImage(ctx, r.Posters)
	r.Cover = l.firstImage(ctx, r.Covers)
}

// Shops by the size of their pictures. Their thumbnails are portrait covers;
// those of other shops may be anything.
const (
	largeFanza = iota // see highRes
	mgstage           // 422x600
	duga              // 240x340
	fanza             // 147x200
	notPortrait
)

func artRank(u string) int {
	switch {
	case strings.Contains(u, "://awsimgsrc.dmm.co.jp/"):
		return largeFanza
	case strings.Contains(u, "://image.mgstage.com/"):
		return mgstage
	case strings.Contains(u, "://pic.duga.jp/"):
		return duga
	case strings.Contains(u, "dmm.co.jp/"):
		return fanza
	}
	return notPortrait
}

// firstImage returns the picture that exists from the best shop.
func (l *Lookup) firstImage(ctx context.Context, urls []string) string {
	var list []string
	for _, u := range urls {
		for _, u := range []string{highRes(u), u} {
			if u != "" && !slices.Contains(list, u) {
				list = append(list, u)
			}
		}
	}
	slices.SortStableFunc(list, func(a, b string) int { return artRank(a) - artRank(b) })
	for _, u := range list {
		if l.exists(ctx, u) {
			return u
		}
	}
	return ""
}

func (l *Lookup) exists(ctx context.Context, u string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := l.images.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), "image/")
}
