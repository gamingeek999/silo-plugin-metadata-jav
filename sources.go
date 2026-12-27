package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// Person is a performer or director. Name is as the site writes it.
type Person struct {
	Name  string
	Roman string
	Photo string
}

// Work is what one site knows about a code.
type Work struct {
	Title    string
	Overview string
	Date     string // YYYY-MM-DD
	Runtime  int
	Studio   string
	Label    string
	Series   string
	Director string
	Genres   []string
	Cast     []Person
	Posters  []string // portrait candidates, best first
	Covers   []string // landscape jacket candidates, best first
}

// Source looks one code up on one site. No works and no error means the site
// answered and does not list the code.
type Source interface {
	ID() string
	Lookup(ctx context.Context, code Code) ([]Work, error)
}

const userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"

var errNotFound = errors.New("not found")

// site is a polite HTTP client: requests are spaced apart, and none are sent
// for a while after the site says there were too many.
type site struct {
	base   string
	client *http.Client
	gap    time.Duration
	mu     sync.Mutex
	next   time.Time
	paused time.Time
}

const (
	defaultPause = 2 * time.Minute
	maxPause     = 30 * time.Minute
	// Silo gives a plugin 30 seconds to answer. A turn further off than this
	// fails at once, and Silo tries the file again later.
	maxWait = 15 * time.Second
)

// pause stops requests for as long as the site's Retry-After asks.
func (s *site) pause(retryAfter string) {
	d := defaultPause
	if n := firstInt(retryAfter); n > 0 && len(retryAfter) < 6 {
		d = min(max(time.Duration(n)*time.Second, 5*time.Second), maxPause)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = time.Now().Add(d)
	if s.next.Before(s.paused) {
		s.next = s.paused
	}
}

func newSite(base string, gap time.Duration) *site {
	return &site{base: base, gap: gap, client: &http.Client{Timeout: 15 * time.Second}}
}

// wait blocks until it is this request's turn. Turns are gap apart and none
// falls in a pause, including one that starts while waiting.
func (s *site) wait(ctx context.Context) error {
	deadline := time.Now().Add(maxWait)
	for {
		s.mu.Lock()
		at := time.Now()
		if s.next.After(at) {
			at = s.next
		}
		if at.After(deadline) {
			s.mu.Unlock()
			return fmt.Errorf("busy or asked to slow down, next request possible in %s", time.Until(at).Round(time.Second))
		}
		s.next = at.Add(s.gap)
		s.mu.Unlock()
		select {
		case <-time.After(time.Until(at)):
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		paused := time.Now().Before(s.paused)
		s.mu.Unlock()
		if !paused {
			return nil
		}
	}
}

func (s *site) do(ctx context.Context, method, ref string, form url.Values, header map[string]string) (string, error) {
	if err := s.wait(ctx); err != nil {
		return "", err
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+ref, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", errNotFound
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		s.pause(resp.Header.Get("Retry-After"))
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return string(b), err
}

// ---- AVBase: titles, plots, cast with photos, HD art ----

type avbase struct{ *site }

func (avbase) ID() string { return "avbase" }

type avbasePage struct {
	Props struct {
		PageProps struct {
			Works *[]avbaseWork `json:"works"`
		} `json:"pageProps"`
	} `json:"props"`
}

type avbaseName struct {
	Name string `json:"name"`
}

type avbaseWork struct {
	WorkID  string `json:"work_id"`
	Title   string `json:"title"`
	MinDate string `json:"min_date"`
	Actors  []struct {
		Name     string `json:"name"`
		ImageURL string `json:"image_url"`
	} `json:"actors"`
	Products []struct {
		ImageURL     string      `json:"image_url"`
		ThumbnailURL string      `json:"thumbnail_url"`
		Source       string      `json:"source"`
		Maker        *avbaseName `json:"maker"`
		Label        *avbaseName `json:"label"`
		Series       *avbaseName `json:"series"`
		Info         *struct {
			Director    string          `json:"director"`
			Description string          `json:"description"`
			Volume      json.RawMessage `json:"volume"`
		} `json:"iteminfo"`
	} `json:"products"`
}

func (a avbase) Lookup(ctx context.Context, code Code) ([]Work, error) {
	page, err := a.do(ctx, http.MethodGet, "/works?q="+url.QueryEscape(code.String()), nil, nil)
	if err != nil {
		return nil, err
	}
	return parseAVBase(page, code)
}

func parseAVBase(page string, code Code) ([]Work, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return nil, err
	}
	var data avbasePage
	if err := json.Unmarshal([]byte(doc.Find("script#__NEXT_DATA__").Text()), &data); err != nil {
		return nil, fmt.Errorf("avbase page format changed: %w", err)
	}
	if data.Props.PageProps.Works == nil {
		return nil, errors.New("avbase page format changed: no works list")
	}
	var out []Work
	for _, w := range *data.Props.PageProps.Works {
		// Anchored: the search also returns compilations and "…-633A" cuts.
		if !strings.EqualFold(w.WorkID, code.String()) {
			continue
		}
		work := Work{Title: clean(w.Title), Date: jsDate(w.MinDate)}
		shopSeen := code.Shop == ""
		for _, p := range w.Products {
			if strings.Contains(strings.ToLower(p.ImageURL), "/"+strings.ToLower(code.Shop+code.Label)+"/") {
				shopSeen = true
			}
			setName(&work.Studio, p.Maker)
			setName(&work.Label, p.Label)
			setName(&work.Series, p.Series)
			if p.Info != nil {
				if work.Director == "" {
					work.Director = clean(p.Info.Director)
				}
				if work.Runtime == 0 {
					work.Runtime = minutes(string(p.Info.Volume))
				}
				if d := cleanHTML(p.Info.Description); len(d) > len(work.Overview) {
					work.Overview = d
				}
			}
			if artRank(p.ThumbnailURL) < notPortrait {
				work.Posters = append(work.Posters, p.ThumbnailURL)
			}
			if p.ImageURL != "" {
				work.Covers = append(work.Covers, p.ImageURL)
			}
		}
		if !shopSeen {
			continue
		}
		for _, actor := range w.Actors {
			person := Person{Name: clean(actor.Name)}
			if strings.Contains(actor.ImageURL, "/actjpgs/") && !strings.Contains(actor.ImageURL, "printing") {
				person.Photo = actor.ImageURL
				person.Roman = romanFromPhoto(actor.ImageURL)
			}
			work.Cast = append(work.Cast, person)
		}
		out = append(out, work)
	}
	return out, nil
}

func setName(dst *string, n *avbaseName) {
	if *dst == "" && n != nil {
		*dst = clean(n.Name)
	}
}

var photoDigits = regexp.MustCompile(`\d+$`)

// romanFromPhoto reads the name from FANZA's photo file, ".../isikawa_mio.jpg".
func romanFromPhoto(u string) string {
	base := photoDigits.ReplaceAllString(strings.TrimSuffix(path.Base(u), ".jpg"), "")
	if base == "" || strings.ContainsAny(base, "0123456789") {
		return ""
	}
	return romanName(base)
}

// ---- JavBus: English genres and romanized names ----

type javbus struct{ *site }

func (javbus) ID() string { return "javbus" }

func (j javbus) Lookup(ctx context.Context, code Code) ([]Work, error) {
	if code.Shop != "" {
		return nil, nil
	}
	page, err := j.do(ctx, http.MethodGet, "/en/"+code.String(), nil,
		map[string]string{"Cookie": "existmag=all; age=verified; dv=1"})
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseJavBus(page, code)
}

// skipGenres are format and storefront tags, not genres.
var skipGenres = map[string]bool{
	"hi-def": true, "4k": true, "dmm exclusive": true, "multiplesubmit": true, "hd": true,
	"digital mosaic": true, "blu-ray": true, "dvd": true,
}

func parseJavBus(page string, code Code) ([]Work, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return nil, err
	}
	info := doc.Find("div.info")
	if info.Length() == 0 {
		// The age page, a block page or a redesign: not a "no such title".
		return nil, errors.New("javbus did not return a title page")
	}
	var w Work
	matched := false
	info.Find("p").Each(func(_ int, p *goquery.Selection) {
		header := clean(p.Find("span.header").First().Text())
		value := clean(strings.TrimPrefix(clean(p.Text()), header))
		switch header {
		case "ID:":
			matched = sameCode(value, code)
		case "Release Date:":
			w.Date = isoDate(value)
		case "Length:":
			w.Runtime = firstInt(value)
		case "Director:":
			w.Director = value
		case "Studio:":
			w.Studio = value
		case "Label:":
			w.Label = value
		case "Series:":
			w.Series = value
		}
	})
	if !matched {
		return nil, nil
	}
	w.Title = clean(doc.Find("a.bigImage img").AttrOr("title", ""))
	info.Find("span.genre label a").Each(func(_ int, a *goquery.Selection) {
		if g := clean(a.Text()); g != "" && !skipGenres[strings.ToLower(g)] {
			w.Genres = append(w.Genres, g)
		}
	})
	doc.Find("div.star-name a").Each(func(_ int, a *goquery.Selection) {
		if n := clean(a.Text()); n != "" {
			w.Cast = append(w.Cast, Person{Name: n, Roman: romanOrEmpty(n)})
		}
	})
	return []Work{w}, nil
}

func romanOrEmpty(n string) string {
	for _, r := range n {
		if r > 0x7f {
			return ""
		}
	}
	return romanName(n)
}

// ---- Jav321: second listing, plots and small posters ----

type jav321 struct{ *site }

func (jav321) ID() string { return "jav321" }

func (j jav321) Lookup(ctx context.Context, code Code) ([]Work, error) {
	if code.Shop != "" {
		return nil, nil
	}
	page, err := j.do(ctx, http.MethodPost, "/search", url.Values{"sn": {code.String()}}, nil)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseJav321(page, code)
}

func parseJav321(page string, code Code) ([]Work, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return nil, err
	}
	head := doc.Find("div.panel-heading h3").First()
	fields := map[string]string{}
	doc.Find("div.panel-body").First().Find("div.col-md-9 b").Each(func(_ int, b *goquery.Selection) {
		var sb strings.Builder
		for n := b.Get(0).NextSibling; n != nil && n.Data != "b"; n = n.NextSibling {
			sb.WriteString(goquery.NewDocumentFromNode(n).Text() + " ")
		}
		fields[clean(b.Text())] = clean(strings.TrimLeft(strings.TrimSpace(sb.String()), ":"))
	})
	if fields["品番"] == "" {
		if doc.Find("div.alert").Length() > 0 || strings.Contains(page, `name="sn"`) {
			return nil, nil
		}
		return nil, errors.New("jav321 did not return a title page")
	}
	if !sameCode(fields["品番"], code) {
		return nil, nil
	}
	w := Work{
		Title:   clean(strings.TrimSuffix(clean(head.Text()), clean(head.Find("small").Text()))),
		Date:    isoDate(fields["配信開始日"]),
		Runtime: firstInt(fields["収録時間"]),
		Studio:  fields["メーカー"],
		Series:  fields["シリーズ"],
	}
	body := doc.Find("div.panel-body").First()
	body.ChildrenFiltered("div.row").Each(func(_ int, row *goquery.Selection) {
		col := row.ChildrenFiltered("div.col-md-12")
		if col.Find("video,script,img").Length() > 0 {
			return
		}
		if t := clean(col.Text()); len(t) > len(w.Overview) {
			w.Overview = t
		}
	})
	if img := body.Find("div.col-md-3 img").AttrOr("src", ""); strings.Contains(img, "dmm.co.jp") {
		w.Posters = []string{img}
		if strings.HasSuffix(img, "ps.jpg") {
			w.Covers = []string{strings.TrimSuffix(img, "ps.jpg") + "pl.jpg"}
		}
	}
	seen := map[string]bool{}
	doc.Find("div.panel-body b").First().Parent().Find(`a[href^="/star/"]`).Each(func(_ int, a *goquery.Selection) {
		if n := clean(a.Text()); n != "" && !seen[n] {
			seen[n] = true
			w.Cast = append(w.Cast, Person{Name: n})
		}
	})
	return []Work{w}, nil
}

// ---- helpers ----

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

var brRE = regexp.MustCompile(`(?i)<br\s*/?>`)

func cleanHTML(s string) string {
	s = brRE.ReplaceAllString(s, "\n")
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s))
	if err != nil {
		return ""
	}
	var lines []string
	for _, l := range strings.Split(doc.Text(), "\n") {
		if l = clean(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

var intRE = regexp.MustCompile(`\d+`)

func firstInt(s string) int {
	n := 0
	fmt.Sscanf(intRE.FindString(s), "%d", &n)
	return n
}

var clockRE = regexp.MustCompile(`(\d+):(\d\d):\d\d`)

// minutes reads a running time written as 148, "148", "115分" or "01:55:00".
func minutes(s string) int {
	if m := clockRE.FindStringSubmatch(s); m != nil {
		return firstInt(m[1])*60 + firstInt(m[2])
	}
	return firstInt(s)
}

var isoRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

func isoDate(s string) string {
	d := isoRE.FindString(s)
	if _, err := time.Parse(time.DateOnly, d); err != nil {
		return ""
	}
	return d
}

// jsDate reads AVBase's "Fri Feb 27 2026 09:00:00 GMT+0900 (Japan …)".
func jsDate(s string) string {
	f := strings.Fields(s)
	if len(f) < 4 {
		return isoDate(s)
	}
	t, err := time.Parse("Jan 2 2006", strings.Join(f[1:4], " "))
	if err != nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// ---- FC2 Content Market: the shop itself, for FC2-PPV numbers ----

type fc2 struct{ *site }

func (fc2) ID() string { return "fc2" }

func (f fc2) Lookup(ctx context.Context, code Code) ([]Work, error) {
	page, err := f.do(ctx, http.MethodGet, "/article/"+code.Number+"/", nil, nil)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseFC2(page, code)
}

var fc2DateRE = regexp.MustCompile(`(\d{4})/(\d{2})/(\d{2})`)

func parseFC2(page string, code Code) ([]Work, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return nil, err
	}
	var product struct {
		Type        string `json:"@type"`
		ID          string `json:"productID"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Image       struct {
			URL string `json:"url"`
		} `json:"image"`
	}
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		return json.Unmarshal([]byte(s.Text()), &product) != nil || product.Type != "Product"
	})
	if product.Type != "Product" {
		// A withdrawn article gets a page that says so, with status 200.
		if strings.Contains(doc.Find("title").Text(), "見つかりません") {
			return nil, nil
		}
		return nil, errors.New("fc2 did not return an article page")
	}
	if product.ID != code.Number {
		return nil, nil
	}
	w := Work{
		Title:    clean(product.Name),
		Overview: strings.TrimSpace(strings.ReplaceAll(product.Description, "\r\n", "\n")),
		Studio:   clean(doc.Find("a[data-article-seller-name]").First().Text()),
		Runtime:  lengthMinutes(clean(doc.Find("p.items_article_info").First().Text())),
	}
	doc.Find("div.items_article_softDevice p").Each(func(_ int, p *goquery.Selection) {
		if m := fc2DateRE.FindStringSubmatch(p.Text()); m != nil && w.Date == "" {
			w.Date = m[1] + "-" + m[2] + "-" + m[3]
		}
	})
	doc.Find("section.items_article_TagArea a[data-tag]").Each(func(_ int, a *goquery.Selection) {
		if g := clean(a.AttrOr("data-tag", "")); g != "" && !slices.Contains(w.Genres, g) {
			w.Genres = append(w.Genres, g)
		}
	})
	if product.Image.URL != "" {
		w.Posters = []string{product.Image.URL}
		w.Covers = w.Posters
	}
	return []Work{w}, nil
}

// lengthMinutes rounds "21:40" or "01:03:05" to minutes.
func lengthMinutes(s string) int {
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return 0
	}
	sec := 0
	for _, p := range parts {
		sec = sec*60 + firstInt(p)
	}
	return (sec + 30) / 60
}
