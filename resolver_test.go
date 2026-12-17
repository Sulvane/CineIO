package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type resolverFake struct {
	lookupFn  func(string) (string, string)
	malFn     func(string) string
	aliasFn   func(string) []string
	searchFn  func(string, string, string, int, bool) []candidate
	infoFn    func(string) *videoInfo
	episodeFn func(string) []episode
}

func (f *resolverFake) lookup(_ context.Context, imdb string) (string, string) {
	return f.lookupFn(imdb)
}
func (f *resolverFake) malID(_ context.Context, imdb string) string     { return f.malFn(imdb) }
func (f *resolverFake) aliases(_ context.Context, mal string) []string  { return f.aliasFn(mal) }
func (f *resolverFake) info(_ context.Context, id string) *videoInfo    { return f.infoFn(id) }
func (f *resolverFake) episodes(_ context.Context, id string) []episode { return f.episodeFn(id) }
func (f *resolverFake) searchPage(_ context.Context, title, mediaType, year string, page int, simple bool) []candidate {
	return f.searchFn(title, mediaType, year, page, simple)
}

func testResolver(f *resolverFake) *resolver {
	if f.lookupFn == nil {
		f.lookupFn = func(string) (string, string) { return "", "" }
	}
	if f.malFn == nil {
		f.malFn = func(string) string { return "" }
	}
	if f.aliasFn == nil {
		f.aliasFn = func(string) []string { return nil }
	}
	if f.searchFn == nil {
		f.searchFn = func(string, string, string, int, bool) []candidate { return nil }
	}
	if f.infoFn == nil {
		f.infoFn = func(string) *videoInfo { return nil }
	}
	if f.episodeFn == nil {
		f.episodeFn = func(string) []episode { return nil }
	}
	r := newResolver(nil)
	r.c = f
	return r
}

func cand(id, kind, ref, year, english string) candidate {
	return candidate{ID: scalar(id), Kind: scalar(kind), Ref: scalar(ref), Year: scalar(year), English: scalar(english)}
}

func infoOK(id string) *videoInfo { return &videoInfo{ID: scalar(id)} }

func eq[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestResolverMatching(t *testing.T) {
	eq(t, normalizeTitle("  Spider-Man: No Way Home!! "), "spider man no way home")
	eq(t, normalizeTitle("فيلم عربي"), "")
	for in, want := range map[string]string{"A: B": "A", "A-B": "A", "A–B": "A", "A B": "A B"} {
		eq(t, firstTitlePart(in), want)
	}
	eq(t, extractImdbID("https://imdb.com/title/tt0133093/"), "tt0133093")
	eq(t, extractMalID("https://myanimelist.net/anime/42/X"), "42")
	cases := []struct {
		info        candidate
		mal         string
		requested   map[string]struct{}
		media, year string
		want        bool
	}{
		{candidate{Ref: "tt1234567", Year: "1900"}, "", map[string]struct{}{"film": {}}, "movie", "2020", true},
		{candidate{Ref: "tt9999999", English: "Film"}, "", map[string]struct{}{"film": {}}, "movie", "2020", false},
		{candidate{Ref: "myanimelist.net/anime/42", Year: "1900"}, "42", nil, "movie", "2020", true},
		{candidate{Ref: "myanimelist.net/anime/42", English: "Film"}, "43", map[string]struct{}{"film": {}}, "movie", "2020", false},
		{candidate{Ref: "myanimelist.net/anime/42", English: "Film"}, "", map[string]struct{}{"film": {}}, "movie", "", true},
		{candidate{Ref: "https://example.com/x", English: "Film"}, "", map[string]struct{}{"film": {}}, "movie", "", false},
		{candidate{Other: "Alt", Arabic: "Film"}, "", map[string]struct{}{"alt": {}, "film": {}}, "movie", "", true},
		{candidate{Year: "2021-01-01", English: "Film"}, "", map[string]struct{}{"film": {}}, "movie", "2020", true},
		{candidate{Year: "2022", English: "Film"}, "", map[string]struct{}{"film": {}}, "movie", "2020", false},
		{candidate{Year: "abcd", English: "Film"}, "", map[string]struct{}{"film": {}}, "movie", "2020", true},
		{candidate{Year: "1999", English: "Film"}, "", map[string]struct{}{"film": {}}, "series", "2020", true},
	}
	for _, tc := range cases {
		eq(t, infoMatches(tc.info, "tt1234567", tc.mal, tc.requested, tc.media, tc.year), tc.want)
	}
}

func TestResolverSearch(t *testing.T) {
	ctx := context.Background()
	calls, secondYear, infoCalls := 0, "unset", 0
	r := testResolver(&resolverFake{
		lookupFn: func(string) (string, string) { return "Film", "2020" },
		searchFn: func(title, mediaType, year string, page int, simple bool) []candidate {
			calls++
			if calls == 2 {
				secondYear = year
			}
			if !simple && year != "" {
				return []candidate{cand("wrong", "2", "", "2020", "Film")}
			}
			if !simple {
				return []candidate{cand("bad", "1", "", "", "Film"), cand("empty", "1", "", "", "Film"), cand("good", "1", "tt1234567", "2020", "Film")}
			}
			return nil
		},
		infoFn: func(id string) *videoInfo {
			infoCalls++
			if id == "empty" {
				return &videoInfo{}
			}
			if id == "good" {
				return infoOK(id)
			}
			return nil
		},
	})
	eq(t, r.resolve(ctx, "movie", "tt1234567"), "good")
	eq(t, calls, 2)
	eq(t, secondYear, "")
	eq(t, infoCalls, 3)

	var titles []string
	var simples []bool
	r = testResolver(&resolverFake{
		lookupFn: func(string) (string, string) { return "Alpha: Beta", "" },
		searchFn: func(title, mediaType, year string, page int, simple bool) []candidate {
			titles, simples = append(titles, title), append(simples, simple)
			if simple && title == "Alpha: Beta" {
				return []candidate{cand("a1", "1", "tt7654321", "", "Alpha")}
			}
			return nil
		},
		infoFn: infoOK,
	})
	eq(t, r.resolve(ctx, "movie", "tt7654321"), "a1")
	eq(t, len(titles), 3)
	eq(t, titles[1], "Alpha")
	eq(t, simples[2], true)

	calls = 0
	var infos []string
	r = testResolver(&resolverFake{
		lookupFn: func(string) (string, string) { return "Film", "2020" },
		searchFn: func(title, mediaType, year string, page int, simple bool) []candidate {
			calls++
			if simple || page > 1 {
				return nil
			}
			items := make([]candidate, 12)
			for i := range items {
				items[i] = cand("filler", "1", "tt9999999", "1999", "Other")
			}
			if page == 1 {
				items[5] = cand("match", "1", "tt1234567", "2020", "Film")
			}
			return items
		},
		infoFn: func(id string) *videoInfo { infos = append(infos, id); return infoOK(id) },
	})
	eq(t, r.resolve(ctx, "movie", "tt1234567"), "match")
	eq(t, calls, 2)
	eq(t, len(infos), 1)

	mals, aliases := 0, 0
	titles = nil
	r = testResolver(&resolverFake{
		lookupFn: func(string) (string, string) { return "Main", "2020" },
		malFn:    func(string) string { mals++; return "77" },
		aliasFn:  func(string) []string { aliases++; return []string{"NativeTitle", "NativeTitle", ""} },
		searchFn: func(title, mediaType, year string, page int, simple bool) []candidate {
			titles = append(titles, title)
			if !simple && title == "Main" {
				return []candidate{{ID: "shared", Kind: "1", Ref: "https://myanimelist.net/anime/42", Year: "2020", English: "Main"}}
			}
			if !simple && title == "NativeTitle" {
				return []candidate{{ID: "shared", Kind: "1", Year: "2020", English: "NativeTitle"}}
			}
			return nil
		},
		infoFn: infoOK,
	})
	eq(t, r.resolve(ctx, "movie", "tt1234567"), "shared")
	eq(t, mals, 1)
	eq(t, aliases, 1)
	eq(t, len(titles), 3)
	eq(t, titles[2], "NativeTitle")
}

func TestResolverSeriesAndFlags(t *testing.T) {
	flags := []struct {
		number, flag string
		wanted       int
		want         bool
	}{
		{"5", "0010", 6, true}, {"5", "0010", 7, false}, {"5", "1010", 6, true}, {"5", "0020", 7, true},
		{"5", "0100", 7, true}, {"5", "0001", 4, true}, {"5", "1001", 4, true}, {"5", "", 5, true},
		{"", "0010", 1, true}, {"bad", "0000", 0, false},
	}
	for _, tc := range flags {
		eq(t, episodeHas(episode{Number: scalar(tc.number), Flag: scalar(tc.flag)}, tc.wanted), tc.want)
	}
	episodes := []episode{
		{ID: "s2e5", Season: "2", Number: "5", Flag: "0010"},
		{ID: "s2e8", Season: "2", Number: "8", Flag: "0020"},
		{ID: "s3e1", Season: "3", Number: "2", Flag: "0001"},
		{ID: "s1e1", Season: "1", Number: "1", Flag: "0000"},
	}
	r := testResolver(&resolverFake{
		lookupFn: func(string) (string, string) { return "Show", "2020" },
		searchFn: func(title, mediaType, year string, page int, simple bool) []candidate {
			if !simple {
				return []candidate{{ID: "series-1", Kind: "2", Year: "2020", English: "Show"}}
			}
			return nil
		},
		infoFn:    infoOK,
		episodeFn: func(string) []episode { return episodes },
	})
	cases := map[string]string{
		"tt5555555:2:6": "s2e5", "tt5555555:2:7": "", "tt5555555:2:10": "s2e8",
		"tt5555555:3:1": "s3e1", "tt5555555": "s1e1", "tt5555555:1": "s1e1",
		"tt5555555:2:abc": "", "tt5555555:2:5:extra": "s2e5",
	}
	for itemID, want := range cases {
		eq(t, r.resolve(context.Background(), "series", itemID), want)
	}
}

func TestResolverCaching(t *testing.T) {
	ctx := context.Background()
	lookups := 0
	fail := testResolver(&resolverFake{lookupFn: func(string) (string, string) { lookups++; return "", "" }})
	fail.resolve(ctx, "movie", "tt1")
	fail.resolve(ctx, "movie", "tt1")
	eq(t, lookups, 2)

	lookups = 0
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	r := testResolver(&resolverFake{
		lookupFn: func(string) (string, string) { lookups++; return "Film", "2020" },
		searchFn: func(title, mediaType, year string, page int, simple bool) []candidate {
			if !simple && year != "" {
				return []candidate{cand("vid", "1", "tt1", "2020", "Film")}
			}
			return nil
		},
		infoFn: infoOK,
	})
	r.now = func() time.Time { return now }
	eq(t, r.resolve(ctx, "movie", "tt1"), "vid")
	eq(t, r.resolve(ctx, "movie", "tt1"), "vid")
	eq(t, lookups, 1)
	now = now.Add(resolveTTL)
	r.resolve(ctx, "movie", "tt1")
	eq(t, lookups, 2)

	mals, aliases := 0, 0
	r = testResolver(&resolverFake{
		malFn:   func(string) string { mals++; return "" },
		aliasFn: func(string) []string { aliases++; return nil },
	})
	r.malID(ctx, "tt1")
	r.malID(ctx, "tt1")
	eq(t, mals, 1)
	r = testResolver(&resolverFake{aliasFn: func(string) []string { aliases++; return nil }})
	r.aliasesFor(ctx, "9")
	r.aliasesFor(ctx, "9")
	eq(t, aliases, 1)

	cctx, cancel := context.WithCancel(ctx)
	mals = 0
	r = testResolver(&resolverFake{malFn: func(string) string { mals++; cancel(); return "3" }})
	eq(t, r.malID(cctx, "tt1"), "")
	eq(t, r.malID(ctx, "tt1"), "3")
	eq(t, mals, 2)
	cctx, cancel = context.WithCancel(ctx)
	aliases = 0
	r = testResolver(&resolverFake{
		aliasFn: func(string) []string {
			aliases++
			if aliases == 1 {
				cancel()
			}
			return []string{"Alias"}
		},
	})
	eq(t, len(r.aliasesFor(cctx, "9")), 0)
	eq(t, len(r.aliasesFor(ctx, "9")), 1)
	eq(t, aliases, 2)

	r = testResolver(&resolverFake{
		malFn:   func(string) string { return "42" },
		aliasFn: func(string) []string { return []string{"Alias"} },
	})
	for i := 0; i < malCacheLimit+5; i++ {
		r.malID(ctx, fmt.Sprintf("tt-%d", i))
	}
	eq(t, r.mal.order.Len(), malCacheLimit)
	_, ok := r.mal.get("tt-0")
	eq(t, ok, false)
	r.malID(ctx, strings.Repeat("x", maxCacheKey+1))
	eq(t, r.mal.order.Len(), malCacheLimit)
	c := newCache[int](8, time.Hour, time.Now)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				key := fmt.Sprintf("k-%d", (g+i)%20)
				c.set(key, i)
				c.get(key)
			}
		}(g)
	}
	wg.Wait()
	eq(t, c.order.Len(), 8)
}
