package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
)

func TestExtractCode(t *testing.T) {
	for in, want := range map[string]string{
		"MIDA-533":                           "MIDA-533",
		"mida00533":                          "MIDA-533",
		"MOODYZ #MIDA-533 - MIDA-533":        "MIDA-533",
		"S1 NO 1 STYLE #SNOS-267 - SNOS-267": "SNOS-267",
		"Arina Hashimoto-SSNI-436-javguru":   "SSNI-436",
		"CJOD-358-LTX":                       "CJOD-358",
		"476MLA-276":                         "476MLA-276",
		"SONE-200ch":                         "SONE-200",
		"Honnaka #HMN-737 - 筋肉 竹内":           "HMN-737",
		"Young Libertines #975 - Camel Toe":  "",
		"Some Movie Part-02":                 "",
		"Blade Runner 2049":                  "",
		"FC2-PPV-1234567":                    "FC2-PPV-1234567",
		"fc2ppv 1234567 sample":              "FC2-PPV-1234567",
		"FC2 #FC2-PPV-1234567 - A Title":     "FC2-PPV-1234567",
		"FC2-1234567_1":                      "FC2-PPV-1234567",
	} {
		c, ok := ExtractCode(in)
		got := ""
		if ok {
			got = c.Shop + c.String()
		}
		if got != want {
			t.Errorf("ExtractCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRomanName(t *testing.T) {
	for in, want := range map[string]string{
		"Isikawa mio": "Mio Ishikawa", "suzumura_airi": "Airi Suzumura", "fujii shiho": "Shiho Fujii",
		"tuzii honoka": "Honoka Tsujii", "Hatano chihiro": "Chihiro Hatano", "Rion": "Rion",
	} {
		if got := romanName(in); got != want {
			t.Errorf("romanName(%q) = %q, want %q", in, got, want)
		}
	}
}

// Invented pages with the structure each site uses.
const (
	avPage = `<html><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[
{"work_id":"ABC-123A","title":"Another cut","min_date":"Fri Feb 27 2026 09:00:00 GMT+0900 (Japan Standard Time)","actors":[],"products":[]},
{"work_id":"ABC-123","title":" 見本  作品 ","min_date":"Fri Feb 27 2026 09:00:00 GMT+0900 (Japan Standard Time)",
"actors":[{"name":"見本花子","image_url":"https://pics.dmm.co.jp/mono/actjpgs/mihon_hanako2.jpg"}],
"products":[{"image_url":"https://pics.dmm.co.jp/digital/video/abc00123/abc00123pl.jpg","thumbnail_url":"https://pics.dmm.co.jp/digital/video/abc00123/abc00123ps.jpg",
"maker":{"name":"Sample Studio"},"label":{"name":"Sample Label"},"series":null,
"iteminfo":{"director":"見本太郎","description":"一行目<br>二行目","volume":"115分"}}]}]}}}</script></html>`
	avNone = `<html><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[]}}}</script></html>`

	jbPage = `<html><a class="bigImage"><img title="見本作品"></a><div class="info">
<p><span class="header">ID:</span> <span>ABC-123</span></p>
<p><span class="header">Release Date:</span> 2026-02-27</p>
<p><span class="header">Length:</span> 115min</p>
<p><span class="header">Studio:</span> <a>Sample Studio</a></p>
<p><span class="genre"><label><a>Drama</a></label></span><span class="genre"><label><a>Hi-Def</a></label></span></p></div>
<div class="star-name"><a>Mihon Hanako</a></div></html>`

	j3Page = `<html><div class="panel-heading"><h3>見本作品 <small>abc00123</small></h3></div><div class="panel-body">
<div class="row"><div class="col-md-3"><img src="https://pics.dmm.co.jp/digital/video/abc00123/abc00123ps.jpg"></div>
<div class="col-md-9"><b>出演者</b>: <a href="/star/1/1">見本花子</a><br><b>メーカー</b>: <a>Sample Studio</a><br><b>品番</b>: abc-123<br>
<b>配信開始日</b>: 2026-02-27<br><b>収録時間</b>: 115 minutes<br></div></div>
<div class="row"><div class="col-md-12">見本のあらすじ</div></div></div></html>`
	j3None = `<html><div class="alert">not found</div></html>`
)

func TestSitePages(t *testing.T) {
	code, _ := ExtractCode("ABC-123")
	other, _ := ExtractCode("ZZZZ-999")
	small, big := "https://pics.dmm.co.jp/digital/video/abc00123/abc00123ps.jpg", "https://pics.dmm.co.jp/digital/video/abc00123/abc00123pl.jpg"
	for site, c := range map[string]struct {
		parse      func(string, Code) ([]Work, error)
		page, none string
		want       Work
	}{
		"avbase": {parseAVBase, avPage, avNone, Work{Title: "見本 作品", Date: "2026-02-27", Runtime: 115, Studio: "Sample Studio", Label: "Sample Label",
			Director: "見本太郎", Overview: "一行目\n二行目", Posters: []string{small}, Covers: []string{big},
			Cast: []Person{{Name: "見本花子", Roman: "Hanako Mihon", Photo: "https://pics.dmm.co.jp/mono/actjpgs/mihon_hanako2.jpg"}}}},
		"javbus": {parseJavBus, jbPage, "", Work{Title: "見本作品", Date: "2026-02-27", Runtime: 115, Studio: "Sample Studio",
			Genres: []string{"Drama"}, Cast: []Person{{Name: "Mihon Hanako", Roman: "Hanako Mihon"}}}},
		"jav321": {parseJav321, j3Page, j3None, Work{Title: "見本作品", Date: "2026-02-27", Runtime: 115, Studio: "Sample Studio",
			Overview: "見本のあらすじ", Posters: []string{small}, Covers: []string{big}, Cast: []Person{{Name: "見本花子"}}}},
	} {
		if w, err := c.parse(c.page, code); err != nil || len(w) != 1 || !reflect.DeepEqual(w[0], c.want) {
			t.Errorf("%s: %+v, %v\nwant %+v", site, w, err, c.want)
		}
		// A page for another title must never be taken for this one.
		if w, _ := c.parse(c.page, other); len(w) != 0 {
			t.Errorf("%s accepted for the wrong code", site)
		}
		if c.none != "" { // JavBus answers 404
			if w, err := c.parse(c.none, other); err != nil || len(w) != 0 {
				t.Errorf("%s missing title: %d works, %v", site, len(w), err)
			}
		}
		if _, err := c.parse("<html><title>Just a moment...</title></html>", code); err == nil {
			t.Errorf("%s: a block page must be an error, not a missing title", site)
		}
	}
}

type fake struct {
	id    string
	works []Work
	err   error
}

func (f fake) ID() string                                   { return f.id }
func (f fake) Lookup(context.Context, Code) ([]Work, error) { return f.works, f.err }

func search(s *server, q string) (*pluginv1.SearchMetadataResponse, error) {
	return s.Search(context.Background(), &pluginv1.SearchMetadataRequest{Query: q, ItemType: "movie"})
}

func TestPluginsSpeakOnlyForTheirSites(t *testing.T) {
	_, main := configured("", NewLookup(fake{id: "avbase", works: []Work{{Title: "あいうえお", Date: "2027-01-01"}}}, fake{id: "javbus"}))
	_, bus := configured("javbus", main.lookup)
	if r, err := search(main, "ABC-123"); err != nil || len(r.Results) != 1 {
		t.Fatalf("main: %v %v", r, err)
	}
	if r, err := search(bus, "ABC-123"); err != nil || len(r.Results) != 0 {
		t.Fatalf("JavBus vouched for a title it does not list: %v %v", r, err)
	}
}

func TestOutageIsNotMissing(t *testing.T) {
	_, bus := configured("javbus", NewLookup(fake{id: "avbase"}, fake{id: "javbus", err: errors.New("503")}))
	if _, err := search(bus, "ABC-123"); status.Code(err) != codes.Unavailable {
		t.Fatalf("got %v, want Unavailable", err)
	}
}

func TestSlowDownIsObeyed(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	bus := javbus{newSite(srv.URL, 0)}
	for range 5 {
		if _, err := bus.Lookup(context.Background(), Code{Label: "ABC", Number: "123"}); err == nil {
			t.Fatal("a refused request must be an error")
		}
	}
	if hits != 1 {
		t.Fatalf("site was asked %d times after refusing", hits)
	}
}

func TestShortPauseIsWaitedOut(t *testing.T) {
	s := newSite("", 0)
	s.pause("5") // the shortest pause
	start := time.Now()
	if err := s.wait(context.Background()); err != nil || time.Since(start) < 4900*time.Millisecond {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
}

func TestSharedCode(t *testing.T) {
	prestige, eiten := Work{Title: "天然成分由来 美女汁", Date: "2023-12-22"}, Work{Title: "爆乳水着コレクション", Date: "2009-03-06"}
	lookup := NewLookup(fake{id: "avbase", works: []Work{eiten, prestige}}, fake{id: "javbus", works: []Work{{Title: "天然成分由来 美女汁 120", Date: "2023-12-15"}}})
	_, main := configured("", lookup)
	_, bus := configured("javbus", lookup)
	a, _ := search(main, "ABF-068")
	b, _ := search(bus, "ABF-068")
	if len(a.Results) != 2 || len(b.Results) != 1 || b.Results[0].OriginalTitle != prestige.Title {
		t.Fatalf("main %v\nbus %v", a, b)
	}
	m, err := main.GetMetadata(context.Background(), &pluginv1.GetMetadataRequest{ProviderId: a.Results[0].ProviderId, ItemType: "movie"})
	if err != nil || m.Item.OriginalTitle != eiten.Title {
		t.Fatalf("ID did not select its film: %v %v", m, err)
	}
}

func TestJavBusAddsGenresByMainID(t *testing.T) {
	w := Work{Title: "あいうえお", Date: "2026-02-27", Cast: []Person{{Name: "石川澪"}}}
	g := w
	g.Genres = []string{"Drama"}
	_, bus := configured("javbus", NewLookup(fake{id: "avbase", works: []Work{w}}, fake{id: "javbus", works: []Work{g}}))
	ids, _ := structpb.NewStruct(map[string]any{"jav": "ABC-123@2026-02-27"})
	m, err := bus.GetMetadata(context.Background(), &pluginv1.GetMetadataRequest{ItemType: "movie", ProviderIds: ids})
	if err != nil || len(m.GetItem().GetGenres()) != 1 || len(m.Item.People) != 0 {
		t.Fatalf("%v %v", m, err)
	}
}

func TestHighRes(t *testing.T) {
	for in, want := range map[string]string{
		"https://pics.dmm.co.jp/mono/movie/adult/118abf364/118abf364ps.jpg": "https://awsimgsrc.dmm.co.jp/pics_dig/mono/movie/118abf364/118abf364ps.jpg",
		"https://pics.dmm.co.jp/digital/video/cawb00073/cawb00073ps.jpg":    "https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/cawb00073/cawb00073ps.jpg",
		"https://pic.duga.jp/unsecure/prestige/7254/noauth/jacket.jpg":      "",
	} {
		if got := highRes(in); got != want {
			t.Errorf("highRes(%s) = %s", in, got)
		}
	}
}

func TestManifests(t *testing.T) {
	for _, b := range [][]byte{manifestMain, manifestJavBus} {
		if _, err := manifest.LoadWithChecksum(b, "0.1.0"); err != nil {
			t.Error(err)
		}
	}
}

// TestLive asks the real sites about the names in JAV_LIVE_NAMES, a file with
// one per line. It is skipped unless that is set.
func TestLive(t *testing.T) {
	file := os.Getenv("JAV_LIVE_NAMES")
	if file == "" {
		t.Skip("JAV_LIVE_NAMES is not set")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	_, main := configured("", defaultLookup(""))
	_, bus := configured("javbus", defaultLookup("javbus"))
	both, total := 0, 0
	for sc := bufio.NewScanner(f); sc.Scan(); {
		name := strings.TrimSpace(sc.Text())
		start := time.Now()
		a, errA := search(main, name)
		b, errB := search(bus, name)
		total++
		if len(a.GetResults()) == 0 {
			fmt.Printf("%-45.45s NONE  %v %v\n", name, errA, errB)
			continue
		}
		id := a.Results[0].ProviderId
		m, _ := main.GetMetadata(context.Background(), &pluginv1.GetMetadataRequest{ProviderId: id, ItemType: "movie"})
		it := m.GetItem()
		if len(a.Results) == 1 && len(b.GetResults()) == 1 && a.Results[0].Year == b.Results[0].Year {
			both++
		}
		var cast []string
		for _, p := range it.GetPeople() {
			cast = append(cast, p.Name)
		}
		fmt.Printf("%-45.45s %d/%d %s plot=%d genres=%d hdposter=%t cover=%t %s %v %v %.1fs\n", name, len(a.Results), len(b.GetResults()), id,
			len(it.Overview), len(it.Genres), strings.Contains(it.PosterPath, "awsimgsrc"), it.BackdropPath != "", strings.Join(cast, ", "), errA, errB, time.Since(start).Seconds())
	}
	fmt.Printf("confirmed by both plugins: %d of %d\n", both, total)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFirstImage(t *testing.T) {
	const (
		small = "https://pics.dmm.co.jp/digital/video/abc00123/abc00123ps.jpg"
		large = "https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/abc00123/abc00123ps.jpg"
		mg    = "https://image.mgstage.com/images/sample/abc/123/h1_abc-123.jpg"
		du    = "https://pic.duga.jp/unsecure/sample/123/noauth/jacket_240.jpg"
	)
	for _, x := range []struct {
		missing []string
		want    string
	}{
		{nil, large}, {[]string{large}, mg}, {[]string{large, mg}, du}, {[]string{large, mg, du}, small}, {[]string{large, mg, du, small}, ""},
	} {
		l := &Lookup{images: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			if slices.Contains(x.missing, r.URL.String()) {
				w.WriteHeader(http.StatusNotFound)
			} else {
				w.Header().Set("Content-Type", "image/jpeg")
			}
			return w.Result(), nil
		})}}
		if got := l.firstImage(context.Background(), []string{du, small, mg}); got != x.want {
			t.Errorf("without %v: %s", x.missing, got)
		}
	}
	if artRank("https://shop.example.com/scene.jpg") != notPortrait {
		t.Error("an unknown shop's thumbnail is no poster")
	}
}

const fc2Page = `<html><head><title>FC2-PPV-1234567 見本</title><script type="application/ld+json">{"@type":"Product","productID":"1234567","name":"見本の題名","description":"一行目\r\n二行目","image":{"url":"https://example.com/1.jpg","@type":"ImageObject"}}</script></head>
<body><p class="items_article_info">01:03:05</p><a data-article-seller-name>見本チャンネル</a>
<div class="items_article_softDevice"><ul><li>PC</li></ul></div><div class="items_article_softDevice"><p>販売日 : 2026/04/08</p></div>
<section class="items_article_TagArea"><a data-tag="見本">見本</a><a data-tag="見本">見本</a><a data-tag="例">例</a></section></body></html>`

func TestFC2(t *testing.T) {
	code, _ := ExtractCode("FC2-PPV-1234567")
	got, err := parseFC2(fc2Page, code)
	want := []Work{{Title: "見本の題名", Overview: "一行目\n二行目", Date: "2026-04-08", Runtime: 63, Studio: "見本チャンネル", Genres: []string{"見本", "例"},
		Posters: []string{"https://example.com/1.jpg"}, Covers: []string{"https://example.com/1.jpg"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	other, _ := ExtractCode("FC2-PPV-7654321")
	if got, err := parseFC2(fc2Page, other); got != nil || err != nil {
		t.Error("took another article's page", got, err)
	}
	if got, err := parseFC2("<title>お探しの商品が見つかりませんでした</title>", code); got != nil || err != nil {
		t.Error("a withdrawn article is an answer, not an error", got, err)
	}
	if _, err := parseFC2("<title>Just a moment</title>", code); err == nil {
		t.Error("an unknown page must be an error")
	}
	if lengthMinutes("21:40") != 22 {
		t.Error("mm:ss read wrongly")
	}

	// Only FC2 is asked about its numbers, and only about those.
	for _, v := range []string{"", "javbus"} {
		asked := map[string]bool{}
		rec := func(id string) Source { return recorder{id, asked} }
		l := NewLookup(rec("avbase"), rec("fc2"), rec("javbus"))
		_, srv := configured(v, l)
		for q, wantID := range map[string]string{"FC2-PPV-1234567": "FC2-PPV-1234567@2026-04-08"} {
			r, err := srv.Search(context.Background(), &pluginv1.SearchMetadataRequest{Query: q, ItemType: "movie"})
			if err != nil || len(r.Results) != 1 || r.Results[0].ProviderId != wantID {
				t.Errorf("%q: %v %v", v, r, err)
			}
		}
		if len(asked) != 1 || !asked["fc2"] {
			t.Errorf("%q asked %v", v, asked)
		}
	}
}

type recorder struct {
	id    string
	asked map[string]bool
}

func (r recorder) ID() string { return r.id }

func (r recorder) Lookup(context.Context, Code) ([]Work, error) {
	r.asked[r.id] = true
	return []Work{{Title: "見本の題名", Date: "2026-04-08"}}, nil
}
