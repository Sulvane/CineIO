package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	contentTypeJSON = "application/json"
	contentTypeVTT  = "text/vtt; charset=utf-8"
	emptyVTT        = "WEBVTT\n\n"

	// Leaves a small margin below main.go's 2m WriteTimeout so chained
	// upstream calls are cancelled before the server cuts the response off.
	handlerTimeout = 110 * time.Second
)

type manifestDoc struct {
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Logo        string   `json:"logo"`
	Resources   []string `json:"resources"`
	Types       []string `json:"types"`
	IDPrefixes  []string `json:"idPrefixes"`
	Catalogs    []string `json:"catalogs"`
}

var addonManifest = manifestDoc{
	ID:          "org.cinemana.stremio",
	Version:     "1.2.3",
	Name:        "Cinemana",
	Description: "Direct MP4 streams and subtitles from Shabakaty's Cinemana",
	Logo:        "https://cinemana.shabakaty.com/favicon.ico",
	Resources:   []string{"stream", "subtitles"},
	Types:       []string{"movie", "series"},
	IDPrefixes:  []string{"tt"},
	Catalogs:    []string{},
}

var manifestJSON = func() []byte {
	data, err := json.Marshal(addonManifest)
	if err != nil {
		panic(err)
	}
	return data
}()

type behaviorHints struct {
	NotWebReady bool   `json:"notWebReady"`
	BingeGroup  string `json:"bingeGroup"`
}

type subtitleTrack struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Lang  string `json:"lang"`
	Label string `json:"label"`
}

type streamItem struct {
	URL           string          `json:"url"`
	Title         string          `json:"title"`
	Name          string          `json:"name"`
	BehaviorHints behaviorHints   `json:"behaviorHints"`
	Subtitles     []subtitleTrack `json:"subtitles,omitempty"`
}

type streamsResponse struct {
	Streams []streamItem `json:"streams"`
}

type subtitlesResponse struct {
	Subtitles []subtitleTrack `json:"subtitles"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type apiServer struct {
	client    *client
	resolver  *resolver
	publicURL string
}

func newServer(c *client, publicURL string) http.Handler {
	if c == nil {
		c = newClient(nil)
	}
	return &apiServer{
		client:    c,
		resolver:  newResolver(c),
		publicURL: strings.TrimRight(publicURL, "/"),
	}
}

type routeKind uint8

const (
	routeMissing routeKind = iota
	routeManifest
	routeStream
	routeSubtitles
	routeSubtitleFile
)

type routeMatch struct {
	kind      routeKind
	mediaType string
	itemID    string
	videoID   string
	lang      string
}

// matchRoute covers every Flask alias, including the optional one-segment
// config prefix, by removing that prefix once before matching the resource.
func matchRoute(path string) routeMatch {
	rest, ok := strings.CutPrefix(path, "/")
	if !ok {
		return routeMatch{}
	}
	parts := strings.SplitN(rest, "/", 5)
	if len(parts) == 5 {
		return routeMatch{}
	}
	for _, part := range parts {
		if part == "" {
			return routeMatch{}
		}
	}
	if len(parts) == 2 && parts[1] == "manifest.json" {
		parts = parts[1:]
	} else if len(parts) == 4 {
		parts = parts[1:]
	}
	switch len(parts) {
	case 1:
		if parts[0] == "manifest.json" {
			return routeMatch{kind: routeManifest}
		}
	case 3:
		switch parts[0] {
		case "stream":
			if itemID, ok := strings.CutSuffix(parts[2], ".json"); ok && itemID != "" {
				return routeMatch{kind: routeStream, mediaType: parts[1], itemID: itemID}
			}
		case "subtitles":
			if itemID, ok := strings.CutSuffix(parts[2], ".json"); ok && itemID != "" {
				return routeMatch{kind: routeSubtitles, mediaType: parts[1], itemID: itemID}
			}
			if lang, ok := strings.CutSuffix(parts[2], ".vtt"); ok && lang != "" {
				return routeMatch{kind: routeSubtitleFile, videoID: parts[1], lang: lang}
			}
		case "subtitle-files":
			if lang, ok := strings.CutSuffix(parts[2], ".vtt"); ok && lang != "" {
				return routeMatch{kind: routeSubtitleFile, videoID: parts[1], lang: lang}
			}
		}
	}
	return routeMatch{}
}

func requestPathPrefix(path string) string {
	parts := strings.SplitN(strings.Trim(path, "/"), "/", 3)
	if len(parts) >= 2 && (parts[1] == "stream" || parts[1] == "subtitles" || parts[1] == "subtitle-files") {
		return "/" + parts[0]
	}
	return ""
}

func firstHeaderValue(r *http.Request, name string) string {
	value := r.Header.Get(name)
	if comma := strings.IndexByte(value, ','); comma >= 0 {
		value = value[:comma]
	}
	return strings.TrimSpace(value)
}

func (s *apiServer) baseURL(r *http.Request) string {
	if s.publicURL != "" {
		return s.publicURL
	}
	scheme := firstHeaderValue(r, "X-Forwarded-Proto")
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	host := firstHeaderValue(r, "X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	prefix := strings.TrimRight(firstHeaderValue(r, "X-Forwarded-Prefix"), "/")
	return scheme + "://" + host + prefix + requestPathPrefix(r.URL.Path)
}

func (s *apiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	} else {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}

	match := matchRoute(r.URL.Path)
	if match.kind == routeMissing {
		writeJSON(w, r, http.StatusNotFound, errorResponse{Error: "not found"})
		return
	}
	if r.Method == http.MethodOptions {
		writePreflight(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		writeJSON(w, r, http.StatusMethodNotAllowed, errorResponse{Error: "method not allowed"})
		return
	}
	if match.kind == routeManifest {
		writeManifest(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), handlerTimeout)
	defer cancel()
	r = r.WithContext(ctx)

	switch match.kind {
	case routeStream:
		s.handleStream(w, r, match)
	case routeSubtitles:
		s.handleSubtitles(w, r, match)
	case routeSubtitleFile:
		s.handleSubtitleFile(w, r, match)
	}
}

func writeManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("Content-Length", strconv.Itoa(len(manifestJSON)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(manifestJSON)
	}
}

func writePreflight(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Allow", "GET, HEAD, OPTIONS")
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	allowHeaders := strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers"))
	if allowHeaders == "" {
		allowHeaders = "Content-Type"
	}
	h.Set("Access-Control-Allow-Headers", allowHeaders)
	w.WriteHeader(http.StatusOK) // Flask's automatic OPTIONS response is 200.
}

func (s *apiServer) resolveTracks(ctx context.Context, r *http.Request, mediaType, itemID string) (string, []subtitleTrack) {
	videoID := s.resolver.resolve(ctx, mediaType, itemID)
	if videoID == "" {
		return "", []subtitleTrack{}
	}
	info := s.client.info(ctx, videoID)
	return videoID, buildSubtitleTracks(s.baseURL(r), videoID, info)
}

func (s *apiServer) handleStream(w http.ResponseWriter, r *http.Request, match routeMatch) {
	ctx := r.Context()
	videoID, tracks := s.resolveTracks(ctx, r, match.mediaType, match.itemID)
	streams := []streamItem{}
	if videoID != "" {
		streams = buildStreams(s.client.files(ctx, videoID), tracks)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, streamsResponse{Streams: streams})
}

func (s *apiServer) handleSubtitles(w http.ResponseWriter, r *http.Request, match routeMatch) {
	itemID := match.itemID
	// Some clients send the episode/video ID as an extra argument.
	if override := r.URL.Query().Get("videoID"); override != "" {
		itemID = override
	}
	_, tracks := s.resolveTracks(r.Context(), r, match.mediaType, itemID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, subtitlesResponse{Subtitles: tracks})
}

func (s *apiServer) handleSubtitleFile(w http.ResponseWriter, r *http.Request, match routeMatch) {
	if r.Method == http.MethodHead {
		writeEmptyVTT(w, r)
		return
	}
	lang := strings.ToLower(match.lang)
	if lang != "ar" && lang != "en" {
		writeEmptyVTT(w, r)
		return
	}

	ctx := r.Context()
	info := s.client.info(ctx, match.videoID)
	source, ok := subtitleSources(info)[lang]
	if !ok || source.URL == "" {
		writeEmptyVTT(w, r)
		return
	}
	upstream, err := s.client.subtitle(ctx, source.URL)
	if err != nil {
		if upstream != nil {
			_ = upstream.Close()
		}
		writeEmptyVTT(w, r)
		return
	}
	if upstream == nil {
		writeEmptyVTT(w, r)
		return
	}
	defer upstream.Close()

	w.Header().Set("Content-Type", contentTypeVTT)
	w.WriteHeader(http.StatusOK)
	// Stream conversion straight to the response. Once output has started, a
	// read/convert error only truncates this response; never append a fallback
	// header or write a second status.
	_ = writeVTT(w, upstream, source.Extension)
}

func writeEmptyVTT(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", contentTypeVTT)
	if r.Method == http.MethodHead {
		// GET may stream a full subtitle, so don't advertise the empty length.
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(emptyVTT)))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, emptyVTT)
}

func buildSubtitleTracks(baseURL, videoID string, info *videoInfo) []subtitleTrack {
	sources := subtitleSources(info)
	tracks := make([]subtitleTrack, 0, 2)
	for _, language := range []string{"ar", "en"} {
		if _, ok := sources[language]; !ok {
			continue
		}
		label := "Arabic (Cinemana)"
		if language == "en" {
			label = "English (Cinemana)"
		}
		tracks = append(tracks, subtitleTrack{
			ID:    fmt.Sprintf("cinemana-%s-%s", language, videoID),
			URL:   baseURL + "/subtitle-files/" + videoID + "/" + language + ".vtt",
			Lang:  language,
			Label: label,
		})
	}
	return tracks
}

func buildStreams(files []videoFile, subtitles []subtitleTrack) []streamItem {
	streams := make([]streamItem, 0, len(files))
	for _, file := range files {
		if file.URL == "" {
			continue
		}
		quality := string(file.Resolution)
		if quality == "" {
			quality = string(file.Name)
		}
		if quality == "" {
			quality = "unknown"
		}
		item := streamItem{
			URL:   file.URL,
			Title: quality + " - Cinemana",
			Name:  "Cinemana " + quality,
			BehaviorHints: behaviorHints{
				NotWebReady: false,
				BingeGroup:  "cinemana",
			},
		}
		if len(subtitles) > 0 {
			item.Subtitles = subtitles
		}
		streams = append(streams, item)
	}
	return streams
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}
