package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type clientTestRT func(*http.Request) (*http.Response, error)

func (f clientTestRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func clientTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func newClientForTest(fn clientTestRT) *client { return newClient(&http.Client{Transport: fn}) }

func TestClientScalar(t *testing.T) {
	cases := []struct{ in, want string }{
		{`"hello"`, "hello"}, {`"世界"`, "世界"}, {`"a\nb"`, "a\nb"},
		{"\"bad\xff\"", "bad\ufffd"}, {`42`, "42"}, {`3.5`, "3.5"},
		{`true`, "true"}, {`null`, ""}, {`{"a":1}`, ""}, {`[1]`, ""},
	}
	for _, tc := range cases {
		var got scalar
		if err := json.Unmarshal([]byte(tc.in), &got); err != nil || string(got) != tc.want {
			t.Errorf("scalar(%s) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestClientNewClient(t *testing.T) {
	def, custom := newClient(nil), &http.Client{}
	if def == nil || def.h == nil || def.h.Timeout <= 0 || newClient(custom).h != custom || custom.Timeout != 0 {
		t.Fatal("newClient did not create/preserve a sane client")
	}
}

func TestClientLookup(t *testing.T) {
	var req *http.Request
	c := newClientForTest(func(r *http.Request) (*http.Response, error) {
		req = r
		return clientTestResponse(200, `{"d":[{"id":"tt9","l":"Wrong","y":1990},{"id":"tt1","l":"Title","y":2001}]}`), nil
	})
	title, year := c.lookup(context.Background(), "tt1")
	if title != "Title" || year != "2001" || req.Method != "GET" ||
		req.URL.String() != imdbSuggestURL+"/tt1.json" || req.Header.Get("User-Agent") != upstreamUserAgent {
		t.Fatalf("lookup = (%q, %q) via %s %s", title, year, req.Method, req.URL)
	}
}

func TestClientMALID(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`[{"myanimelist":null},{"myanimelist":5114}]`, "5114"}, {`{"myanimelist":"987"}`, "987"}, {`[]`, ""},
	} {
		var req *http.Request
		c := newClientForTest(func(r *http.Request) (*http.Response, error) {
			req = r
			return clientTestResponse(200, tc.body), nil
		})
		if got := c.malID(context.Background(), "tt1"); got != tc.want || req.URL.String() != animeMappingURL+"?id=tt1" {
			t.Errorf("malID(%s) = %q via %s, want %q", tc.body, got, req.URL, tc.want)
		}
	}
}

func TestClientAliases(t *testing.T) {
	var req *http.Request
	var payload struct {
		Query     string                     `json:"query"`
		Variables map[string]json.RawMessage `json:"variables"`
	}
	c := newClientForTest(func(r *http.Request) (*http.Response, error) {
		req = r
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		return clientTestResponse(200, `{"data":{"Media":{"title":{"romaji":"R","native":"N","english":null},"synonyms":["R","S"]}}}`), nil
	})
	got := c.aliases(context.Background(), "16498")
	if strings.Join(got, "|") != "R|N|S" || req.Method != "POST" || req.URL.Host != "graphql.anilist.co" ||
		req.Header.Get("Content-Type") != "application/json" ||
		payload.Query != anilistQuery || string(payload.Variables["idMal"]) != "16498" {
		t.Fatalf("aliases = %#v, payload = %+v, req = %s %s", got, payload, req.Method, req.URL)
	}
	if len(c.aliases(context.Background(), "bad")) != 0 {
		t.Fatal("aliases(bad) should be empty")
	}
}

func TestClientSearchPage(t *testing.T) {
	var queries []url.Values
	c := newClientForTest(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/android/AdvancedSearch" {
			t.Errorf("path = %q", r.URL.Path)
		}
		queries = append(queries, r.URL.Query())
		return clientTestResponse(200, `[{"nb":101,"kind":1,"imdbUrlRef":"ref","year":1999,"en_title":"EN","other_title":null,"ar_title":"AR"},{"nb":"102","kind":"2"},null]`), nil
	})
	got := c.searchPage(context.Background(), "The Matrix", "movie", "1999", 2, false)
	wantQuery := url.Values{"level": {"0"}, "videoTitle": {"The Matrix"}, "sort": {"desc"}, "page": {"2"}, "type": {"movie"}, "year": {"1999,1999"}}
	if len(got) != 3 || got[0] != (candidate{"101", "1", "ref", "1999", "EN", "", "AR"}) || got[1].ID != "102" ||
		got[2] != (candidate{}) || queries[0].Encode() != wantQuery.Encode() {
		t.Fatalf("candidates = %#v, query = %v", got, queries[0])
	}
	_ = c.searchPage(context.Background(), "T", "series", "", 0, false)
	if _, ok := queries[1]["year"]; ok || queries[1].Get("type") != "series" {
		t.Fatalf("query without year = %v", queries[1])
	}

	title := "~~~???x"
	keyword := url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(title)))
	wantPath := "/api/android/video/V/2/itemsPerPage/20/video_title_search/" + keyword + "/itemsPerPage/12/pageNumber/3/level/0"
	var gotPath, rawQuery string
	c = newClientForTest(func(r *http.Request) (*http.Response, error) {
		gotPath, rawQuery = r.URL.EscapedPath(), r.URL.RawQuery
		return clientTestResponse(200, `[{"nb":1,"kind":1},{"nb":"2","kind":2}]`), nil
	})
	got = c.searchPage(context.Background(), title, "series", "2003", 3, true)
	if gotPath != wantPath || rawQuery != "" || len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Fatalf("path = %q, query = %q, candidates = %#v", gotPath, rawQuery, got)
	}
}

func TestClientCinemanaDetails(t *testing.T) {
	var paths []string
	c := newClientForTest(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/android/allVideoInfo/id/777":
			return clientTestResponse(200, `{"nb":777,"translations":[{"file":"f.vtt","type":"en","extention":"vtt"}]}`), nil
		case "/api/android/videoSeason/id/9":
			return clientTestResponse(200, `[{"nb":501,"season":1,"episodeNummer":"1","episode_flag":10},{"nb":"502","season":"2","episodeNummer":2}]`), nil
		case "/api/android/transcoddedFiles/id/42":
			return clientTestResponse(200, `[{"videoUrl":"https://cdn/1080.mp4","resolution":"1080p","name":"Full HD"},{"videoUrl":"https://cdn/720.mp4","resolution":null,"name":720}]`), nil
		}
		return clientTestResponse(500, `[]`), nil
	})
	info, episodes, files := c.info(context.Background(), "777"), c.episodes(context.Background(), "9"), c.files(context.Background(), "42")
	wantPaths := []string{"/api/android/allVideoInfo/id/777", "/api/android/videoSeason/id/9", "/api/android/transcoddedFiles/id/42"}
	if strings.Join(paths, "|") != strings.Join(wantPaths, "|") || info == nil || info.ID != "777" ||
		len(info.Translations) != 1 || info.Translations[0] != (translation{"f.vtt", "en", "vtt"}) ||
		len(episodes) != 2 || episodes[0] != (episode{"501", "1", "1", "10"}) || episodes[1] != (episode{"502", "2", "2", ""}) ||
		len(files) != 2 || files[0] != (videoFile{"https://cdn/1080.mp4", "1080p", "Full HD"}) || files[1] != (videoFile{"https://cdn/720.mp4", "", "720"}) {
		t.Fatalf("paths = %v, info = %+v, episodes = %#v, files = %#v", paths, info, episodes, files)
	}
}

func TestClientFailures(t *testing.T) {
	failures := map[string]clientTestRT{
		"status":  func(*http.Request) (*http.Response, error) { return clientTestResponse(500, `[]`), nil },
		"network": func(*http.Request) (*http.Response, error) { return nil, errors.New("down") },
		"json":    func(*http.Request) (*http.Response, error) { return clientTestResponse(200, `{`), nil },
	}
	for name, rt := range failures {
		t.Run(name, func(t *testing.T) {
			c, ctx := newClientForTest(rt), context.Background()
			if c.info(ctx, "1") != nil || c.malID(ctx, "tt1") != "" || len(c.aliases(ctx, "1")) != 0 ||
				len(c.searchPage(ctx, "x", "movie", "", 0, false)) != 0 || len(c.episodes(ctx, "1")) != 0 || len(c.files(ctx, "1")) != 0 {
				t.Error("failed request did not yield empty result")
			}
			if title, year := c.lookup(ctx, "tt1"); title != "" || year != "" {
				t.Errorf("lookup = (%q, %q)", title, year)
			}
		})
	}
	for _, tc := range []struct {
		contentLength int64
		body          string
	}{{0, strings.Repeat(" ", int(maxJSONBytes)+1)}, {maxJSONBytes + 1, "[]"}} {
		c := newClientForTest(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: tc.contentLength, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		if title, year := c.lookup(context.Background(), "tt1"); title != "" || year != "" {
			t.Errorf("oversized response returned (%q, %q)", title, year)
		}
	}
}

func TestClientCancellation(t *testing.T) {
	started := make(chan struct{})
	c := newClientForTest(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	var title string
	done := make(chan struct{})
	go func() { title, _ = c.lookup(ctx, "tt1"); close(done) }()
	<-started
	cancel()
	<-done
	if title != "" {
		t.Fatalf("canceled lookup returned %q", title)
	}
}

func TestClientSubtitle(t *testing.T) {
	const body = "1\r\n00:00:01,000 --> 00:00:02,000\r\nHi\r\n"
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		ua = r.Header.Get("User-Agent")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	rc, err := newClient(nil).subtitle(context.Background(), srv.URL+"/sub.srt")
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(rc)
	closeErr := rc.Close()
	if readErr != nil || closeErr != nil || string(data) != body || ua != upstreamUserAgent {
		t.Fatalf("data = %q, errors = (%v, %v), ua = %q", data, readErr, closeErr, ua)
	}
	if rc, err := newClient(nil).subtitle(context.Background(), srv.URL+"/missing"); err == nil || rc != nil {
		t.Fatalf("subtitle 404 = (%v, %v), want (nil, error)", rc, err)
	}
}

func TestClientConcurrent(t *testing.T) {
	c := newClientForTest(func(*http.Request) (*http.Response, error) {
		return clientTestResponse(200, `{"d":[{"id":"tt1","l":"Title","y":2000}]}`), nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if title, year := c.lookup(context.Background(), "tt1"); title != "Title" || year != "2000" {
				t.Errorf("lookup = (%q, %q)", title, year)
			}
		}()
	}
	wg.Wait()
}
