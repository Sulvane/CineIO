package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	cinemanaBaseURL = "https://cinemana.shabakaty.com/api/android"
	imdbSuggestURL  = "https://v3.sg.media-imdb.com/suggestion/a"
	animeMappingURL = "https://arm.haglund.dev/api/v2/imdb"
	anilistURL      = "https://graphql.anilist.co/"

	upstreamUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

	cinemanaTimeout = 30 * time.Second
	imdbTimeout     = 15 * time.Second
	animeMapTimeout = 10 * time.Second
	anilistTimeout  = 10 * time.Second
	subtitleTimeout = 30 * time.Second

	// maxJSONBytes bounds metadata responses; subtitles are streamed instead.
	maxJSONBytes = 4 << 20
	// maxPreallocBytes limits buffer pre-sizing based on Content-Length.
	maxPreallocBytes = 256 << 10
)

const anilistQuery = "query($idMal:Int){Media(idMal:$idMal,type:ANIME){title{romaji english native} synonyms}}"

var errResponseTooLarge = errors.New("upstream response too large")

// scalar decodes a JSON string, number, boolean, null, or nested value into a
// string so callers do not need to care about the upstream's loose typing.
type scalar string

func (s *scalar) UnmarshalJSON(data []byte) error {
	// encoding/json has already validated the value before calling us.
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*s = ""
		return nil
	}
	switch data[0] {
	case '"':
		if len(data) >= 2 && data[len(data)-1] == '"' {
			inner := data[1 : len(data)-1]
			if bytes.IndexByte(inner, '\\') < 0 && utf8.Valid(inner) {
				*s = scalar(inner)
				return nil
			}
		}
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*s = scalar(value)
	case '{', '[':
		*s = ""
	default:
		*s = scalar(data)
	}
	return nil
}

type candidate struct {
	ID      scalar `json:"nb"`
	Kind    scalar `json:"kind"`
	Ref     scalar `json:"imdbUrlRef"`
	Year    scalar `json:"year"`
	English scalar `json:"en_title"`
	Other   scalar `json:"other_title"`
	Arabic  scalar `json:"ar_title"`
}

type translation struct {
	URL       string `json:"file"`
	Language  string `json:"type"`
	Extension string `json:"extention"`
}

type videoInfo struct {
	ID           scalar        `json:"nb"`
	Translations []translation `json:"translations"`
}

type episode struct {
	ID     scalar `json:"nb"`
	Season scalar `json:"season"`
	Number scalar `json:"episodeNummer"`
	Flag   scalar `json:"episode_flag"`
}

type videoFile struct {
	URL        string `json:"videoUrl"`
	Resolution scalar `json:"resolution"`
	Name       scalar `json:"name"`
}

// client is immutable after construction apart from the concurrency-safe
// *http.Client it wraps, so it can be shared across goroutines.
type client struct {
	h *http.Client
}

func newClient(h *http.Client) *client {
	if h == nil {
		h = &http.Client{Timeout: 30 * time.Second}
	}
	return &client{h: h}
}

func (c *client) newRequest(ctx context.Context, timeout time.Duration, method, rawURL string, body []byte) (*http.Request, context.CancelFunc, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, reader)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Header.Set("User-Agent", upstreamUserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, cancel, nil
}

func (c *client) fetch(ctx context.Context, timeout time.Duration, method, rawURL string, body []byte) ([]byte, error) {
	req, cancel, err := c.newRequest(ctx, timeout, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	defer cancel()

	resp, err := c.h.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	return readLimited(resp.Body, resp.ContentLength, maxJSONBytes)
}

func (c *client) fetchJSON(ctx context.Context, timeout time.Duration, method, rawURL string, body []byte, out any) error {
	data, err := c.fetch(ctx, timeout, method, rawURL, body)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func readLimited(r io.Reader, contentLength, limit int64) ([]byte, error) {
	if contentLength > limit {
		return nil, errResponseTooLarge
	}
	var buf bytes.Buffer
	if contentLength > 0 {
		buf.Grow(int(min(contentLength, int64(maxPreallocBytes))))
	}
	n, err := buf.ReadFrom(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if n > limit {
		return nil, errResponseTooLarge
	}
	return buf.Bytes(), nil
}

func (c *client) lookup(ctx context.Context, imdb string) (title, year string) {
	target := imdbSuggestURL + "/" + url.PathEscape(imdb) + ".json"
	var payload struct {
		Results []struct {
			ID    scalar `json:"id"`
			Title scalar `json:"l"`
			Year  scalar `json:"y"`
		} `json:"d"`
	}
	if err := c.fetchJSON(ctx, imdbTimeout, http.MethodGet, target, nil, &payload); err != nil {
		return "", ""
	}
	for _, item := range payload.Results {
		if string(item.ID) == imdb && item.Title != "" {
			return string(item.Title), string(item.Year)
		}
	}
	return "", ""
}

func (c *client) malID(ctx context.Context, imdb string) string {
	target := animeMappingURL + "?id=" + url.QueryEscape(imdb)
	data, err := c.fetch(ctx, animeMapTimeout, http.MethodGet, target, nil)
	if err != nil {
		return ""
	}
	type mapping struct {
		MyAnimeList scalar `json:"myanimelist"`
	}
	var entries []mapping
	if err := json.Unmarshal(data, &entries); err != nil {
		var single mapping
		if err := json.Unmarshal(data, &single); err != nil {
			return ""
		}
		entries = []mapping{single}
	}
	for _, entry := range entries {
		if entry.MyAnimeList != "" {
			return string(entry.MyAnimeList)
		}
	}
	return ""
}

func (c *client) aliases(ctx context.Context, mal string) []string {
	id, err := strconv.Atoi(strings.TrimSpace(mal))
	if err != nil {
		return []string{}
	}

	requestBody, err := json.Marshal(map[string]any{
		"query":     anilistQuery,
		"variables": map[string]int{"idMal": id},
	})
	if err != nil {
		return []string{}
	}

	var response struct {
		Data struct {
			Media struct {
				Title struct {
					Romaji  scalar `json:"romaji"`
					English scalar `json:"english"`
					Native  scalar `json:"native"`
				} `json:"title"`
				Synonyms []scalar `json:"synonyms"`
			} `json:"Media"`
		} `json:"data"`
	}
	if err := c.fetchJSON(ctx, anilistTimeout, http.MethodPost, anilistURL, requestBody, &response); err != nil {
		return []string{}
	}

	values := []scalar{
		response.Data.Media.Title.Romaji,
		response.Data.Media.Title.English,
		response.Data.Media.Title.Native,
	}
	values = append(values, response.Data.Media.Synonyms...)

	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		text := string(value)
		if _, ok := seen[text]; text != "" && !ok {
			seen[text] = struct{}{}
			result = append(result, text)
		}
	}
	return result
}

func (c *client) searchPage(ctx context.Context, title, mediaType, year string, page int, simple bool) []candidate {
	var target string
	if simple {
		keyword := url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(title)))
		target = fmt.Sprintf(
			"%s/video/V/2/itemsPerPage/20/video_title_search/%s/itemsPerPage/12/pageNumber/%d/level/0",
			cinemanaBaseURL, keyword, page,
		)
	} else {
		params := url.Values{}
		params.Set("level", "0")
		params.Set("videoTitle", title)
		params.Set("sort", "desc")
		params.Set("page", strconv.Itoa(page))
		params.Set("type", mediaType)
		if year != "" {
			params.Set("year", year+","+year)
		}
		target = cinemanaBaseURL + "/AdvancedSearch?" + params.Encode()
	}

	var items []candidate
	if err := c.fetchJSON(ctx, cinemanaTimeout, http.MethodGet, target, nil, &items); err != nil || items == nil {
		return []candidate{}
	}
	return items
}

func (c *client) info(ctx context.Context, id string) *videoInfo {
	target := cinemanaBaseURL + "/allVideoInfo/id/" + url.PathEscape(id)
	var result *videoInfo
	if err := c.fetchJSON(ctx, cinemanaTimeout, http.MethodGet, target, nil, &result); err != nil || result == nil {
		return nil
	}
	if result.Translations == nil {
		result.Translations = []translation{}
	}
	return result
}

func (c *client) episodes(ctx context.Context, id string) []episode {
	target := cinemanaBaseURL + "/videoSeason/id/" + url.PathEscape(id)
	var items []episode
	if err := c.fetchJSON(ctx, cinemanaTimeout, http.MethodGet, target, nil, &items); err != nil || items == nil {
		return []episode{}
	}
	return items
}

func (c *client) files(ctx context.Context, id string) []videoFile {
	target := cinemanaBaseURL + "/transcoddedFiles/id/" + url.PathEscape(id)
	var items []videoFile
	if err := c.fetchJSON(ctx, cinemanaTimeout, http.MethodGet, target, nil, &items); err != nil || items == nil {
		return []videoFile{}
	}
	return items
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *cancelReadCloser) Close() error {
	err := r.ReadCloser.Close()
	r.cancel()
	return err
}

func (c *client) subtitle(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	req, cancel, err := c.newRequest(ctx, subtitleTimeout, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.h.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	return &cancelReadCloser{ReadCloser: resp.Body, cancel: cancel}, nil
}
