package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	jsonCT     = "application/json"
	movieInfo  = `{"nb":"555","translations":[{"file":"https://subs.test/555-ar.srt","type":"ar","extention":"srt"},{"file":"https://subs.test/555-ar.vtt","type":"ar","extention":"vtt"},{"file":"https://subs.test/555-en.srt","type":"en","extention":"srt"},{"file":"https://subs.test/555-sp.ass","type":"sp","extention":"ass"}]}`
	info556    = `{"nb":"556","translations":[{"file":"https://subs.test/556.vtt","type":"ar","extention":"vtt"}]}`
	files555   = `[{"videoUrl":"https://cdn.test/555-1080.mp4?x=1&y=2","resolution":"1080p","name":"Inception"},{"videoUrl":"https://cdn.test/555-720.mp4","resolution":"","name":"720p"},{"videoUrl":"https://cdn.test/555-unk.mp4","resolution":"","name":""},{"videoUrl":"","resolution":"4K"}]`
	vttFixture = "WEBVTT\n\n00:01.000 --> 00:02.500\nHello VTT\n"
	srtFixture = "1\r\n00:00:01,000 --> 00:00:02,500\r\nHello SRT\r\n"
	assFixture = "[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:01.00,0:00:03.50,Default,,0,0,0,,{\\i1}Hello{\\i0}\\NWorld\n"
)

type replyFixture struct {
	status      int
	contentType string
	body        string
}

var fixtures = map[string]replyFixture{
	"v3.sg.media-imdb.com/suggestion/a/tt1375666.json":      {200, jsonCT, `{"d":[{"id":"tt1375666","l":"Inception","y":2010}]}`},
	"v3.sg.media-imdb.com/suggestion/a/tt0903747.json":      {200, jsonCT, `{"d":[{"id":"tt0903747","l":"Breaking Bad","y":2008}]}`},
	"v3.sg.media-imdb.com/suggestion/a/tt5000000.json":      {500, jsonCT, `{}`},
	"cinemana.shabakaty.com/api/android/videoSeason/id/900": {200, jsonCT, `[{"nb":"901","season":"1","episodeNummer":"1","episode_flag":"0000"},{"nb":"902","season":"1","episodeNummer":"2","episode_flag":"0000"}]`},
	"subs.test/555-ar.vtt":                                  {200, "text/plain", vttFixture},
	"subs.test/555-ar.srt":                                  {200, "text/plain", "1\n00:00:05,000 --> 00:00:06,000\nWrong Arabic\n"},
	"subs.test/555-en.srt":                                  {200, "text/plain", srtFixture},
	"subs.test/902.ass":                                     {200, "text/plain", assFixture},
	"subs.test/556.vtt":                                     {500, "text/plain", "boom"},
}

var (
	infoByID  = map[string]string{"555": movieInfo, "556": info556, "900": `{"nb":"900","translations":[]}`, "901": `{"nb":"901","translations":[]}`, "902": `{"nb":"902","translations":[{"file":"https://subs.test/902.ass","type":"sp","extention":"ass"}]}`}
	filesByID = map[string]string{"555": files555, "901": `[{"videoUrl":"https://cdn.test/901.mp4","resolution":"720p"}]`, "902": `[{"videoUrl":"https://cdn.test/902.mp4","resolution":"720p"}]`}
)

type upstream struct {
	mu           sync.Mutex
	hits         []string
	subtitleHook func(*http.Request) *http.Response
}

func reply(req *http.Request, status int, contentType, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func (u *upstream) RoundTrip(req *http.Request) (*http.Response, error) {
	u.mu.Lock()
	u.hits = append(u.hits, req.URL.Host+" "+req.URL.RequestURI())
	u.mu.Unlock()
	if req.URL.Host == "subs.test" && u.subtitleHook != nil {
		if resp := u.subtitleHook(req); resp != nil {
			return resp, nil
		}
	}
	if f, ok := fixtures[req.URL.Host+req.URL.Path]; ok {
		return reply(req, f.status, f.contentType, f.body)
	}
	path := req.URL.Path
	switch {
	case path == "/api/android/AdvancedSearch":
		if q := req.URL.Query(); q.Get("page") == "0" {
			switch q.Get("videoTitle") {
			case "Inception":
				return reply(req, 200, jsonCT, `[{"nb":"555","kind":"1","en_title":"Inception","year":"2010","imdbUrlRef":"https://www.imdb.com/title/tt1375666/"}]`)
			case "Breaking Bad":
				return reply(req, 200, jsonCT, `[{"nb":"900","kind":"2","en_title":"Breaking Bad","year":"2008","imdbUrlRef":"https://www.imdb.com/title/tt0903747/"}]`)
			}
		}
		return reply(req, 200, jsonCT, `[]`)
	case strings.HasPrefix(path, "/api/android/video/V/2/"):
		return reply(req, 200, jsonCT, `[]`)
	case strings.HasPrefix(path, "/api/android/allVideoInfo/id/"):
		if body, ok := infoByID[strings.TrimPrefix(path, "/api/android/allVideoInfo/id/")]; ok {
			return reply(req, 200, jsonCT, body)
		}
	case strings.HasPrefix(path, "/api/android/transcoddedFiles/id/"):
		if body, ok := filesByID[strings.TrimPrefix(path, "/api/android/transcoddedFiles/id/")]; ok {
			return reply(req, 200, jsonCT, body)
		}
		return reply(req, 200, jsonCT, `[]`)
	case req.URL.Host == "v3.sg.media-imdb.com":
		return reply(req, 200, jsonCT, `{"d":[]}`)
	}
	return reply(req, 404, "text/plain", "not found")
}

func (u *upstream) has(parts ...string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, h := range u.hits {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(h, p)
		}
		if ok {
			return true
		}
	}
	return false
}

func (u *upstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.hits)
}

type track struct{ ID, URL, Lang, Label string }

type hints struct {
	NotWebReady bool
	BingeGroup  string
}

type stream struct {
	URL, Title, Name string
	BehaviorHints    hints
	Subtitles        []track
}

type streamsBody struct{ Streams []stream }
type subtitlesBody struct{ Subtitles []track }

func newTestServer(publicURL string) (*upstream, http.Handler) {
	up := &upstream{}
	return up, newServer(newClient(&http.Client{Transport: up}), publicURL)
}

func doReq(h http.Handler, method, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func check(t *testing.T, rec *httptest.ResponseRecorder, status int, cache string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, status, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("CORS origin = %q", got)
	}
	if vary := rec.Header().Get("Vary"); vary != "" {
		t.Errorf("Vary without Origin = %q", vary)
	}
	if cache != "" && rec.Header().Get("Cache-Control") != cache {
		t.Errorf("Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), cache)
	}
}

func wantTracks(base, id string, langs ...string) []track {
	out := make([]track, 0, len(langs))
	for _, lang := range langs {
		label := "Arabic (Cinemana)"
		if lang == "en" {
			label = "English (Cinemana)"
		}
		out = append(out, track{"cinemana-" + lang + "-" + id, base + "/subtitle-files/" + id + "/" + lang + ".vtt", lang, label})
	}
	return out
}

func TestServerManifestProtocolAndErrors(t *testing.T) {
	up, h := newTestServer("")
	for _, target := range []string{"/manifest.json", "/cfg/manifest.json"} {
		rec := doReq(h, "GET", target)
		check(t, rec, 200, "")
		doc := decode[manifestDoc](t, rec)
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), jsonCT) || doc.ID != "org.cinemana.stremio" || doc.Version != "1.2.3" || doc.Name != "Cinemana" || doc.Description != "Direct MP4 streams and subtitles from Shabakaty's Cinemana" || doc.Logo != "https://cinemana.shabakaty.com/favicon.ico" || strings.Join(doc.Resources, ",") != "stream,subtitles" || strings.Join(doc.Types, ",") != "movie,series" || strings.Join(doc.IDPrefixes, ",") != "tt" || doc.Catalogs == nil {
			t.Errorf("%s manifest mismatch: %+v", target, doc)
		}
		if cl := rec.Header().Get("Content-Length"); cl != strconv.Itoa(len(manifestJSON)) || rec.Body.String() != string(manifestJSON) {
			t.Errorf("%s manifest content-length=%q body=%q", target, cl, rec.Body.String())
		}
	}
	if head := doReq(h, "HEAD", "/manifest.json"); head.Body.Len() != 0 || !strings.HasPrefix(head.Header().Get("Content-Type"), jsonCT) || head.Header().Get("Content-Length") != strconv.Itoa(len(manifestJSON)) {
		t.Errorf("HEAD manifest body=%q CT=%q CL=%q", head.Body.String(), head.Header().Get("Content-Type"), head.Header().Get("Content-Length"))
	}
	origin := "https://web.stremio.test"
	originRec := doReq(h, "GET", "/manifest.json", "Origin", origin)
	if originRec.Code != 200 || originRec.Header().Get("Access-Control-Allow-Origin") != origin || originRec.Header().Get("Vary") != "Origin" {
		t.Errorf("Origin response status=%d headers=%v", originRec.Code, originRec.Header())
	}
	for _, target := range []string{"/manifest.json", "/cfg/manifest.json", "/stream/movie/tt1375666.json", "/subtitles/movie/tt1375666.json", "/subtitle-files/555/ar.vtt", "/cfg/subtitles/555/ar.vtt"} {
		rec := doReq(h, "OPTIONS", target, "Access-Control-Request-Headers", "content-type, x-test")
		check(t, rec, 200, "")
		if rec.Header().Get("Access-Control-Allow-Methods") != "GET, HEAD, OPTIONS" || rec.Header().Get("Access-Control-Allow-Headers") != "content-type, x-test" || rec.Body.Len() != 0 {
			t.Errorf("OPTIONS %s headers=%v body=%q", target, rec.Header(), rec.Body.String())
		}
	}
	for _, tc := range []struct {
		method, target string
		status         int
	}{
		{"GET", "/", 404}, {"GET", "/missing", 404}, {"GET", "/stream/movie/tt1", 404}, {"GET", "/stream/movie/.json", 404},
		{"GET", "/stream//movie/tt1.json", 404}, {"GET", "/manifest.json/", 404}, {"GET", "/stream/movie/tt1.vtt", 404},
		{"POST", "/missing", 404}, {"HEAD", "/missing", 404}, {"POST", "/manifest.json", 405}, {"PUT", "/manifest.json", 405},
		{"DELETE", "/stream/movie/tt1375666.json", 405},
	} {
		rec := doReq(h, tc.method, tc.target)
		check(t, rec, tc.status, "")
		if tc.status == 405 && rec.Header().Get("Allow") != "GET, HEAD, OPTIONS" {
			t.Errorf("%s %s Allow = %q", tc.method, tc.target, rec.Header().Get("Allow"))
		}
		if tc.method == "HEAD" {
			if rec.Body.Len() != 0 {
				t.Errorf("HEAD %s returned body", tc.target)
			}
		} else if !strings.HasPrefix(rec.Header().Get("Content-Type"), jsonCT) || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s %s error response = %q", tc.method, tc.target, rec.Body.String())
		}
	}
	if up.count() != 0 {
		t.Errorf("protocol/error requests hit upstream %d times", up.count())
	}
}

func TestServerMovieAndSeriesFlows(t *testing.T) {
	up, h := newTestServer("")
	base := "http://example.com"
	movieTracks := wantTracks(base, "555", "ar", "en")
	hint := hints{false, "cinemana"}

	rec := doReq(h, "GET", "/stream/movie/tt1375666.json")
	check(t, rec, 200, "no-store")
	raw := rec.Body.String()
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), jsonCT) || !strings.Contains(raw, "https://cdn.test/555-1080.mp4?x=1&y=2") || strings.Contains(raw, `\u0026`) {
		t.Errorf("movie stream headers/URL escaping wrong: %q CT=%q", raw, rec.Header().Get("Content-Type"))
	}
	wantMovie := []stream{
		{"https://cdn.test/555-1080.mp4?x=1&y=2", "1080p - Cinemana", "Cinemana 1080p", hint, movieTracks},
		{"https://cdn.test/555-720.mp4", "720p - Cinemana", "Cinemana 720p", hint, movieTracks},
		{"https://cdn.test/555-unk.mp4", "unknown - Cinemana", "Cinemana unknown", hint, movieTracks},
	}
	if got := decode[streamsBody](t, rec).Streams; !reflect.DeepEqual(got, wantMovie) {
		t.Errorf("movie streams:\n got %#v\nwant %#v", got, wantMovie)
	}
	if !up.has("/suggestion/a/tt1375666.json") || !up.has("/allVideoInfo/id/555") || !up.has("/transcoddedFiles/id/555") || !up.has("/api/android/AdvancedSearch", "videoTitle=Inception") {
		t.Errorf("missing movie upstream requests: %v", up.hits)
	}

	for _, target := range []string{"/subtitles/movie/tt1375666.json", "/subtitles/movie/tt0000000.json?videoID=tt1375666"} {
		rec = doReq(h, "GET", target)
		check(t, rec, 200, "no-store")
		if got := decode[subtitlesBody](t, rec).Subtitles; !reflect.DeepEqual(got, movieTracks) {
			t.Errorf("%s subtitles: %#v", target, got)
		}
	}
	if up.has("/suggestion/a/tt0000000.json") {
		t.Error("videoID override resolved the path item ID")
	}

	rec = doReq(h, "GET", "/stream/series/tt0903747:1:2.json")
	check(t, rec, 200, "no-store")
	ep2Tracks := []track{{"cinemana-ar-902", base + "/subtitle-files/902/ar.vtt", "ar", "Arabic (Cinemana)"}}
	wantSeries := []stream{{"https://cdn.test/902.mp4", "720p - Cinemana", "Cinemana 720p", hint, ep2Tracks}}
	if got := decode[streamsBody](t, rec).Streams; !reflect.DeepEqual(got, wantSeries) {
		t.Errorf("series stream: %#v", got)
	}
	if !up.has("/suggestion/a/tt0903747.json") || !up.has("/allVideoInfo/id/900") || !up.has("/videoSeason/id/900") || !up.has("/allVideoInfo/id/902") || !up.has("/transcoddedFiles/id/902") {
		t.Errorf("missing series upstream requests: %v", up.hits)
	}
	rec = doReq(h, "GET", "/subtitles/series/tt0903747:1:2.json")
	check(t, rec, 200, "no-store")
	if got := decode[subtitlesBody](t, rec).Subtitles; !reflect.DeepEqual(got, ep2Tracks) {
		t.Errorf("series subtitles: %#v", got)
	}
	rec = doReq(h, "GET", "/stream/series/tt0903747.json")
	check(t, rec, 200, "no-store")
	wantDefault := []stream{{"https://cdn.test/901.mp4", "720p - Cinemana", "Cinemana 720p", hint, nil}}
	if got := decode[streamsBody](t, rec).Streams; !reflect.DeepEqual(got, wantDefault) {
		t.Errorf("default episode stream: %#v", got)
	}
	rec = doReq(h, "GET", "/stream/series/tt0903747:1:9.json")
	check(t, rec, 200, "no-store")
	if !strings.Contains(rec.Body.String(), `"streams":[]`) {
		t.Errorf("missing episode body = %q", rec.Body.String())
	}

	emptyUp, emptyH := newTestServer("")
	for _, tc := range []struct{ target, field string }{{"/stream/movie/tt9999999.json", "streams"}, {"/subtitles/movie/tt9999999.json", "subtitles"}, {"/stream/movie/tt5000000.json", "streams"}, {"/subtitles/movie/tt5000000.json", "subtitles"}} {
		rr := doReq(emptyH, "GET", tc.target)
		check(t, rr, 200, "no-store")
		if !strings.Contains(rr.Body.String(), `"`+tc.field+`":[]`) {
			t.Errorf("%s body = %q", tc.target, rr.Body.String())
		}
	}
	if !emptyUp.has("/suggestion/a/tt5000000.json") {
		t.Error("upstream 500 lookup was not attempted")
	}
	mediaUp, mediaH := newTestServer("")
	rr := doReq(mediaH, "GET", "/stream/anime/tt1375666.json")
	check(t, rr, 200, "no-store")
	if !strings.Contains(rr.Body.String(), `"streams":[]`) || mediaUp.count() != 0 {
		t.Errorf("unsupported media: body=%q upstream=%d", rr.Body.String(), mediaUp.count())
	}
}

func TestServerSubtitleFiles(t *testing.T) {
	up, h := newTestServer("")
	for _, target := range []string{"/subtitle-files/555/ar.vtt", "/cfg/subtitle-files/555/ar.vtt", "/subtitles/555/ar.vtt", "/cfg/subtitles/555/ar.vtt", "/subtitle-files/555/AR.vtt"} {
		rec := doReq(h, "GET", target)
		check(t, rec, 200, "")
		body := rec.Body.String()
		if rec.Header().Get("Content-Type") != contentTypeVTT || strings.Contains(body, "Wrong Arabic") || !strings.Contains(body, "WEBVTT") || !strings.Contains(body, "00:00:01.000 --> 00:00:02.500") || !strings.Contains(body, "Hello VTT") {
			t.Errorf("%s body=%q CT=%q", target, body, rec.Header().Get("Content-Type"))
		}
	}
	up.mu.Lock()
	for _, hit := range up.hits {
		if strings.HasPrefix(hit, "subs.test ") && !strings.HasPrefix(hit, "subs.test /555-ar.vtt") {
			t.Errorf("unexpected Arabic source %s", hit)
		}
	}
	up.mu.Unlock()
	for _, tc := range []struct {
		target string
		wants  []string
		avoids []string
	}{
		{"/subtitle-files/555/en.vtt", []string{"WEBVTT", "00:00:01.000 --> 00:00:02.500", "Hello SRT"}, []string{"00:00:01,000"}},
		{"/subtitle-files/902/ar.vtt", []string{"WEBVTT", "00:00:01.000 --> 00:00:03.500", "Hello\nWorld"}, []string{`{\i1}`}},
	} {
		rec := doReq(h, "GET", tc.target)
		check(t, rec, 200, "")
		body := rec.Body.String()
		for _, want := range tc.wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q: %q", tc.target, want, body)
			}
		}
		for _, avoid := range tc.avoids {
			if strings.Contains(body, avoid) {
				t.Errorf("%s contains %q: %q", tc.target, avoid, body)
			}
		}
	}
	before := up.count()
	rec := doReq(h, "GET", "/subtitle-files/555/de.vtt")
	check(t, rec, 200, "")
	if rec.Body.String() != emptyVTT || rec.Header().Get("Content-Type") != contentTypeVTT || rec.Header().Get("Content-Length") != "8" || up.count() != before {
		t.Errorf("unsupported lang response=%q CT=%q CL=%q", rec.Body.String(), rec.Header().Get("Content-Type"), rec.Header().Get("Content-Length"))
	}
	for _, target := range []string{"/subtitle-files/999/ar.vtt", "/subtitle-files/556/ar.vtt"} {
		rec = doReq(h, "GET", target)
		check(t, rec, 200, "")
		if rec.Body.String() != emptyVTT || rec.Header().Get("Content-Type") != contentTypeVTT {
			t.Errorf("%s fallback body=%q CT=%q", target, rec.Body.String(), rec.Header().Get("Content-Type"))
		}
	}
	before = up.count()
	head := doReq(h, "HEAD", "/subtitle-files/555/ar.vtt")
	check(t, head, 200, "")
	if head.Body.Len() != 0 || head.Header().Get("Content-Type") != contentTypeVTT || head.Header().Get("Content-Length") != "" || up.count() != before {
		t.Errorf("HEAD subtitle body=%d CT=%q CL=%q upstreamDelta=%d", head.Body.Len(), head.Header().Get("Content-Type"), head.Header().Get("Content-Length"), up.count()-before)
	}
}

type chunkReader struct {
	chunks chan string
	cur    string
}

func (r *chunkReader) Read(p []byte) (int, error) {
	for len(r.cur) == 0 {
		chunk, ok := <-r.chunks
		if !ok {
			return 0, io.EOF
		}
		r.cur = chunk
	}
	n := copy(p, r.cur)
	r.cur = r.cur[n:]
	return n, nil
}

func (r *chunkReader) Close() error { return nil }

type signalWriter struct {
	*httptest.ResponseRecorder
	wrote chan struct{}
	once  sync.Once
}

func (w *signalWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	w.once.Do(func() { close(w.wrote) })
	return n, err
}

// A promoted ResponseRecorder.WriteString would bypass Write and hide the
// first streamed write from this test.
func (w *signalWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func TestSubtitleFileStreamsIncrementally(t *testing.T) {
	up, h := newTestServer("")
	chunks := make(chan string)
	up.subtitleHook = func(req *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/vtt"}}, Body: &chunkReader{chunks: chunks}, Request: req}
	}
	w := &signalWriter{ResponseRecorder: httptest.NewRecorder(), wrote: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(w, httptest.NewRequest("GET", "/subtitle-files/555/ar.vtt", nil))
		close(done)
	}()
	// If the handler buffers until EOF, the first write never happens and this times out.
	chunks <- "WEBVTT\n\n00:01.000 --> 00:02.500\nFirst\n"
	select {
	case <-w.wrote:
	case <-time.After(2 * time.Second):
		close(chunks)
		<-done
		t.Fatal("subtitle output was buffered until upstream completed")
	}
	chunks <- "00:03.000 --> 00:04.000\nSecond\n"
	close(chunks)
	<-done
	body := w.Body.String()
	if !strings.Contains(body, "First") || !strings.Contains(body, "Second") || w.Code != 200 || w.Header().Get("Content-Type") != contentTypeVTT {
		t.Errorf("streamed response status=%d CT=%q body=%q", w.Code, w.Header().Get("Content-Type"), body)
	}
}

func TestServerGeneratedURLs(t *testing.T) {
	_, h := newTestServer("")
	for _, tc := range []struct {
		name, target, base string
		headers            []string
	}{
		{"forwarded", "/subtitles/movie/tt1375666.json", "https://addon.example.com/stremio", []string{"X-Forwarded-Proto", "https, http", "X-Forwarded-Host", "addon.example.com, internal:5069", "X-Forwarded-Prefix", "/stremio/"}},
		{"config prefix", "/abc123/subtitles/movie/tt1375666.json", "http://example.com/abc123", nil},
		{"config plus forwarded", "/abc123/subtitles/movie/tt1375666.json", "https://proxy.example.com/edge/abc123", []string{"X-Forwarded-Proto", "https", "X-Forwarded-Host", "proxy.example.com", "X-Forwarded-Prefix", "/edge/"}},
		{"https direct", "https://direct.example.com/subtitles/movie/tt1375666.json", "https://direct.example.com", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReq(h, "GET", tc.target, tc.headers...)
			check(t, rec, 200, "no-store")
			want := wantTracks(tc.base, "555", "ar", "en")
			if got := decode[subtitlesBody](t, rec).Subtitles; !reflect.DeepEqual(got, want) {
				t.Errorf("tracks:\n got %#v\nwant %#v", got, want)
			}
		})
	}
	rec := doReq(h, "GET", "/abc123/stream/movie/tt1375666.json")
	check(t, rec, 200, "no-store")
	if streams := decode[streamsBody](t, rec).Streams; len(streams) != 3 || !reflect.DeepEqual(streams[0].Subtitles, wantTracks("http://example.com/abc123", "555", "ar", "en")) {
		t.Errorf("config-prefixed stream tracks mismatch: %#v", streams)
	}
	_, publicH := newTestServer("https://public.example.com/")
	rec = doReq(publicH, "GET", "/abc123/subtitles/movie/tt1375666.json", "X-Forwarded-Proto", "http", "X-Forwarded-Host", "ignored.test", "X-Forwarded-Prefix", "/ignored")
	check(t, rec, 200, "no-store")
	if got, want := decode[subtitlesBody](t, rec).Subtitles, wantTracks("https://public.example.com", "555", "ar", "en"); !reflect.DeepEqual(got, want) {
		t.Errorf("PUBLIC_URL tracks mismatch: %#v", got)
	}
}
