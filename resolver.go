package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxSearchPages, searchPageSize                    = 5, 12
	resolveTTL                                        = 6 * time.Hour
	resolveCacheLimit, malCacheLimit, aliasCacheLimit = 512, 1024, 256
	maxCacheKey, maxCachedAliases                     = 256, 64
)

var (
	nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)
	imdbRe     = regexp.MustCompile(`tt[0-9]+`)
	malRe      = regexp.MustCompile(`myanimelist\.net/anime/([0-9]+)`)
)

type resolverClient interface {
	lookup(ctx context.Context, imdb string) (title, year string)
	malID(ctx context.Context, imdb string) string
	aliases(ctx context.Context, mal string) []string
	searchPage(ctx context.Context, title, mediaType, year string, page int, simple bool) []candidate
	info(ctx context.Context, id string) *videoInfo
	episodes(ctx context.Context, id string) []episode
}

type resolver struct {
	c        resolverClient
	now      func() time.Time
	resolved *cache[string]
	mal      *cache[string]
	aliases  *cache[[]string]
}

func newResolver(c *client) *resolver {
	r := &resolver{c: c, now: time.Now}
	now := func() time.Time { return r.now() }
	r.resolved = newCache[string](resolveCacheLimit, resolveTTL, now)
	r.mal = newCache[string](malCacheLimit, 0, now)
	r.aliases = newCache[[]string](aliasCacheLimit, 0, now)
	return r
}

func (r *resolver) resolve(ctx context.Context, mediaType, itemID string) string {
	if (mediaType != "movie" && mediaType != "series") || ctx.Err() != nil {
		return ""
	}
	key := ""
	if len(mediaType)+len(itemID)+1 <= maxCacheKey {
		key = mediaType + "\x00" + itemID
	}
	if key != "" {
		if cached, ok := r.resolved.get(key); ok {
			return cached
		}
	}
	parts := strings.SplitN(itemID, ":", 4)
	title, year := r.c.lookup(ctx, parts[0])
	if title == "" {
		return ""
	}
	info := r.findMatch(ctx, parts[0], title, mediaType, year)
	if info == nil || ctx.Err() != nil {
		return ""
	}
	out := string(info.ID)
	if mediaType == "series" {
		if out == "" {
			return ""
		}
		season, episode := "1", "1"
		if len(parts) > 1 {
			season = parts[1]
		}
		if len(parts) > 2 {
			episode = parts[2]
		}
		out = r.findEpisode(ctx, out, season, episode)
	}
	if ctx.Err() != nil {
		return ""
	}
	if out != "" && key != "" && len(out) <= maxCacheKey {
		r.resolved.set(key, out)
	}
	return out
}

func keyFor(value string) string {
	if len(value) > maxCacheKey {
		return ""
	}
	return strings.Clone(value)
}

func (r *resolver) findMatch(ctx context.Context, imdbID, title, mediaType, year string) *videoInfo {
	titles := make([]string, 0, 8)
	requested := make(map[string]struct{})
	addTitles := func(values []string) {
		for _, value := range values {
			for _, candidate := range [2]string{value, firstTitlePart(value)} {
				candidate = strings.TrimSpace(candidate)
				key := normalizeTitle(candidate)
				if key == "" {
					continue
				}
				if _, seen := requested[key]; seen {
					continue
				}
				requested[key] = struct{}{}
				titles = append(titles, candidate)
			}
		}
	}
	addTitles([]string{title})

	malID, malChecked := "", false
	match := func(item candidate) *videoInfo {
		if !malChecked && extractMalID(string(item.Ref)) != "" {
			malChecked = true
			malID = r.malID(ctx, imdbID)
		}
		if !infoMatches(item, imdbID, malID, requested, mediaType, year) || ctx.Err() != nil {
			return nil
		}
		info := r.c.info(ctx, string(item.ID))
		if info != nil && (info.ID != "" || len(info.Translations) > 0) {
			return info
		}
		return nil
	}

	if info := r.matchTitles(ctx, titles, mediaType, year, match); info != nil || ctx.Err() != nil {
		return info
	}
	start := len(titles)
	if !malChecked {
		malID = r.malID(ctx, imdbID)
		malChecked = true
	}
	if malID != "" {
		addTitles(r.aliasesFor(ctx, malID))
	}
	if ctx.Err() != nil || len(titles) == start {
		return nil
	}
	return r.matchTitles(ctx, titles[start:], mediaType, year, match)
}

func (r *resolver) malID(ctx context.Context, imdbID string) string {
	key := keyFor(imdbID)
	if key != "" {
		if cached, ok := r.mal.get(key); ok {
			return cached
		}
	}
	id := r.c.malID(ctx, imdbID)
	if ctx.Err() != nil {
		return ""
	}
	if key != "" && len(id) <= maxCacheKey {
		r.mal.set(key, id)
	}
	return id
}

func (r *resolver) aliasesFor(ctx context.Context, malID string) []string {
	key := keyFor(malID)
	if key != "" {
		if cached, ok := r.aliases.get(key); ok {
			return cached
		}
	}
	values := r.c.aliases(ctx, malID)
	if ctx.Err() != nil {
		return nil
	}
	if key != "" && cap(values) <= maxCachedAliases {
		size := 0
		for _, v := range values {
			size += len(v)
		}
		if size > 4096 {
			return values
		}
		r.aliases.set(key, values)
	}
	return values
}

func (r *resolver) matchTitles(ctx context.Context, titles []string, mediaType, year string, match func(candidate) *videoInfo) *videoInfo {
	seen := make(map[string]struct{})
	for _, title := range titles {
		info, found := r.searchPages(ctx, title, mediaType, year, false, seen, match)
		if info != nil || ctx.Err() != nil {
			return info
		}
		if !found && year != "" {
			info, _ = r.searchPages(ctx, title, mediaType, "", false, seen, match)
			if info != nil || ctx.Err() != nil {
				return info
			}
		}
	}
	for _, title := range titles {
		info, _ := r.searchPages(ctx, title, mediaType, "", true, seen, match)
		if info != nil || ctx.Err() != nil {
			return info
		}
	}
	return nil
}

func (r *resolver) searchPages(ctx context.Context, title, mediaType, year string, simple bool, seen map[string]struct{}, match func(candidate) *videoInfo) (*videoInfo, bool) {
	found := false
	for page := 0; page < maxSearchPages; page++ {
		if ctx.Err() != nil {
			return nil, found
		}
		items := r.c.searchPage(ctx, title, mediaType, year, page, simple)
		for _, item := range items {
			if (mediaType == "movie" && string(item.Kind) != "1") || (mediaType == "series" && string(item.Kind) != "2") {
				continue
			}
			found = true
			id := string(item.ID)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			if info := match(item); info != nil {
				return info, found
			}
		}
		if len(items) < searchPageSize {
			break
		}
	}
	return nil, found
}

func (r *resolver) findEpisode(ctx context.Context, seriesID, season, episode string) string {
	wanted, ok := parseInt(episode)
	if !ok {
		return ""
	}
	for _, item := range r.c.episodes(ctx, seriesID) {
		if string(item.Season) == season && episodeHas(item, wanted) {
			return string(item.ID)
		}
	}
	return ""
}

func episodeHas(item episode, wanted int) bool {
	text := string(item.Number)
	if text == "" {
		text = "0"
	}
	number, ok := parseInt(text)
	if !ok {
		return false
	}
	switch string(item.Flag) {
	case "0010", "1010":
		return wanted == number || wanted == number+1
	case "0020", "0100":
		return wanted == number || wanted == number+1 || wanted == number+2
	case "0001", "1001":
		return wanted == number-1
	default:
		return wanted == number
	}
}

func parseInt(value string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	return n, err == nil
}

func normalizeTitle(title string) string {
	return strings.TrimSpace(nonAlnumRe.ReplaceAllString(strings.ToLower(title), " "))
}

func firstTitlePart(value string) string {
	if i := strings.IndexAny(value, ":-–"); i >= 0 {
		return value[:i]
	}
	return value
}

func extractImdbID(value string) string {
	return imdbRe.FindString(value)
}

func extractMalID(value string) string {
	match := malRe.FindStringSubmatch(value)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

func infoMatches(info candidate, imdbID, malID string, requested map[string]struct{}, mediaType, year string) bool {
	ref := string(info.Ref)
	if refImdb := extractImdbID(ref); refImdb != "" {
		return refImdb == imdbID
	}
	refMal := extractMalID(ref)
	if refMal != "" && malID != "" {
		return refMal == malID
	}
	if ref != "" && refMal == "" {
		return false
	}
	matched := false
	for _, value := range [3]string{string(info.English), string(info.Other), string(info.Arabic)} {
		if _, ok := requested[normalizeTitle(value)]; ok {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	if mediaType != "movie" || year == "" || info.Year == "" {
		return true
	}
	requestedYear, ok1 := intPrefix4(year)
	infoYear, ok2 := intPrefix4(string(info.Year))
	return !ok1 || !ok2 || (requestedYear >= infoYear-1 && requestedYear <= infoYear+1)
}

func intPrefix4(value string) (int, bool) {
	if len(value) > 4 {
		value = value[:4]
	}
	return parseInt(value)
}
