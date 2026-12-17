package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

var errSubTimestamp = errors.New("invalid subtitle timestamp")

// subtitleSources picks the best Cinemana subtitle per language (VTT > SRT > ASS).
func subtitleSources(info *videoInfo) map[string]translation {
	preferred := map[string]int{"ar": 9, "en": 9}
	chosen := map[string]translation{}
	var special translation
	specialRank := 9
	hasSpecial := false
	if info != nil {
		for _, t := range info.Translations {
			if t.URL == "" {
				continue
			}
			lang := strings.ToLower(t.Language)
			ext := strings.ToLower(t.Extension)
			rank := 9
			switch ext {
			case "vtt":
				rank = 0
			case "srt":
				rank = 1
			case "ass":
				rank = 2
			}
			if lang == "ar" || lang == "en" {
				if rank < preferred[lang] {
					preferred[lang] = rank
					chosen[lang] = translation{URL: t.URL, Language: lang, Extension: ext}
				}
			} else if lang == "sp" && (!hasSpecial || rank < specialRank) {
				hasSpecial, specialRank = true, rank
				special = translation{URL: t.URL, Language: "ar", Extension: ext}
			}
		}
	}
	if _, ok := chosen["ar"]; !ok && hasSpecial {
		chosen["ar"] = special
	}
	return chosen
}

// subSplitter splits CRLF/CR/LF lines; VTT additionally splits on Python splitlines boundaries.
type subSplitter struct {
	splitlines bool
	lastTerm   bool
}

func (sp *subSplitter) split(data []byte, atEOF bool) (int, []byte, error) {
	for i := 0; i < len(data); {
		b := data[i]
		if b == '\n' {
			sp.lastTerm = true
			return i + 1, data[:i], nil
		}
		if b == '\r' {
			if i+1 < len(data) {
				sp.lastTerm = true
				if data[i+1] == '\n' {
					return i + 2, data[:i], nil
				}
				return i + 1, data[:i], nil
			}
			if !atEOF {
				return 0, nil, nil
			}
			sp.lastTerm = true
			return i + 1, data[:i], nil
		}
		if sp.splitlines {
			if b == '\v' || b == '\f' || (b >= 0x1c && b <= 0x1e) {
				sp.lastTerm = true
				return i + 1, data[:i], nil
			}
			if b == 0xc2 {
				if i+1 >= len(data) {
					if !atEOF {
						return 0, nil, nil
					}
				} else if data[i+1] == 0x85 {
					sp.lastTerm = true
					return i + 2, data[:i], nil
				}
			} else if b == 0xe2 {
				if i+1 >= len(data) || (data[i+1] == 0x80 && i+2 >= len(data)) {
					if !atEOF {
						return 0, nil, nil
					}
				} else if i+2 < len(data) && data[i+1] == 0x80 && (data[i+2] == 0xa8 || data[i+2] == 0xa9) {
					sp.lastTerm = true
					return i + 3, data[:i], nil
				}
			}
		}
		i++
	}
	if atEOF && len(data) > 0 {
		sp.lastTerm = false
		return len(data), data, nil
	}
	return 0, nil, nil
}

func subNewScanner(r io.Reader, splitlines bool) (*bufio.Scanner, *subSplitter) {
	sp := &subSplitter{splitlines: splitlines}
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	sc.Split(sp.split)
	return sc, sp
}

func subStripBOM(b []byte) []byte {
	for len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		b = b[3:]
	}
	return b
}

// subDecodePy mimics Python's UTF-8 errors="replace" maximal-subpart decoding.
func subDecodePy(src, dst []byte) []byte {
	for i := 0; i < len(src); {
		b0 := src[i]
		if b0 < 0x80 {
			dst = append(dst, b0)
			i++
			continue
		}
		n := 0
		lo, hi := byte(0x80), byte(0xbf)
		switch {
		case b0 >= 0xc2 && b0 <= 0xdf:
			n = 2
		case b0 == 0xe0:
			n, lo = 3, 0xa0
		case b0 >= 0xe1 && b0 <= 0xec, b0 >= 0xee && b0 <= 0xef:
			n = 3
		case b0 == 0xed:
			n, hi = 3, 0x9f
		case b0 == 0xf0:
			n, lo = 4, 0x90
		case b0 >= 0xf1 && b0 <= 0xf3:
			n = 4
		case b0 == 0xf4:
			n, hi = 4, 0x8f
		default:
			dst = append(dst, 0xef, 0xbf, 0xbd)
			i++
			continue
		}
		j := 1
		for ; j < n; j++ {
			if i+j >= len(src) {
				break
			}
			b := src[i+j]
			if (j == 1 && (b < lo || b > hi)) || (j > 1 && (b < 0x80 || b > 0xbf)) {
				break
			}
		}
		if j == n {
			dst = append(dst, src[i:i+n]...)
			i += n
		} else {
			dst = append(dst, 0xef, 0xbf, 0xbd)
			i += j
		}
	}
	return dst
}

type subLineCleaner struct {
	first      bool
	stripStart bool
	stripEach  bool
	buf        []byte
}

func (c *subLineCleaner) clean(raw []byte) []byte {
	if (c.stripStart && c.first) || c.stripEach {
		raw = subStripBOM(raw)
	}
	c.first = false
	if utf8.Valid(raw) {
		return raw
	}
	c.buf = subDecodePy(raw, c.buf[:0])
	return c.buf
}

func subRuneAt(b []byte, i int) (rune, int) {
	if b[i] < 0x80 {
		return rune(b[i]), 1
	}
	return utf8.DecodeRune(b[i:])
}

func subIsSpaceRune(r rune) bool {
	if r < 128 {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0x1c, 0x1d, 0x1e, 0x1f:
			return true
		}
		return false
	}
	return unicode.IsSpace(r)
}

func subPyStripBytes(b []byte) []byte {
	start, end, seen := 0, 0, false
	for i := 0; i < len(b); {
		r, sz := subRuneAt(b, i)
		if !subIsSpaceRune(r) {
			if !seen {
				start, seen = i, true
			}
			end = i + sz
		}
		i += sz
	}
	if !seen {
		return b[:0]
	}
	return b[start:end]
}

func subIsDigitRune(r rune) bool {
	if r >= '0' && r <= '9' {
		return true
	}
	return r >= 128 && unicode.IsDigit(r)
}

func subDigitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	if r < 128 || !unicode.IsDigit(r) {
		return 0, false
	}
	for _, rg := range unicode.Digit.R16 {
		if rg.Stride == 1 && uint32(r) >= uint32(rg.Lo) && uint32(r) <= uint32(rg.Hi) {
			return int((uint32(r) - uint32(rg.Lo)) % 10), true
		}
	}
	for _, rg := range unicode.Digit.R32 {
		if rg.Stride == 1 && uint32(r) >= rg.Lo && uint32(r) <= rg.Hi {
			return int((uint32(r) - rg.Lo) % 10), true
		}
	}
	return 0, false
}

func subDigitAt(b []byte, i int) (int, int, bool) {
	c := b[i]
	if c >= '0' && c <= '9' {
		return int(c - '0'), 1, true
	}
	if c < 0x80 {
		return 0, 0, false
	}
	r, sz := utf8.DecodeRune(b[i:])
	v, ok := subDigitValue(r)
	return v, sz, ok
}

func subTakeNDigits(b []byte, p, n int) (int, bool) {
	for k := 0; k < n; k++ {
		if p >= len(b) {
			return p, false
		}
		c := b[p]
		if c >= '0' && c <= '9' {
			p++
			continue
		}
		if c < 0x80 {
			return p, false
		}
		_, sz, ok := subDigitAt(b, p)
		if !ok {
			return p, false
		}
		p += sz
	}
	return p, true
}

func subHasPrefixFoldASCII(s []byte, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

func subEqualFoldASCII(s []byte, target string) bool {
	return len(s) == len(target) && subHasPrefixFoldASCII(s, target)
}

func subBWWrite(bw *bufio.Writer, b []byte) error {
	_, err := bw.Write(b)
	return err
}

func subBWString(bw *bufio.Writer, s string) error {
	_, err := bw.WriteString(s)
	return err
}

func subAppendInt2(dst []byte, digits []byte) ([]byte, error) {
	if len(digits) == 0 {
		return dst, errSubTimestamp
	}
	firstNZ, sig := -1, 0
	for p := 0; p < len(digits); {
		v, sz, ok := subDigitAt(digits, p)
		if !ok {
			return dst, errSubTimestamp
		}
		if firstNZ < 0 && v != 0 {
			firstNZ = p
		}
		if firstNZ >= 0 {
			sig++
		}
		p += sz
	}
	if firstNZ < 0 {
		return append(dst, '0', '0'), nil
	}
	if sig < 2 {
		dst = append(dst, '0')
	}
	for p := firstNZ; p < len(digits); {
		v, sz, _ := subDigitAt(digits, p)
		dst = append(dst, byte('0'+v))
		p += sz
	}
	return dst, nil
}

func subAppendVTTTimestamp(dst, value []byte) ([]byte, error) {
	trimmed := subPyStripBytes(value)
	c1 := bytes.IndexByte(trimmed, ':')
	if c1 < 0 {
		return append(dst, trimmed...), nil
	}
	var hours, minutes, seconds []byte
	if c2rel := bytes.IndexByte(trimmed[c1+1:], ':'); c2rel < 0 {
		hours, minutes, seconds = []byte{'0'}, trimmed[:c1], trimmed[c1+1:]
	} else {
		c2 := c1 + 1 + c2rel
		if bytes.IndexByte(trimmed[c2+1:], ':') >= 0 {
			return append(dst, trimmed...), nil
		}
		hours, minutes, seconds = trimmed[:c1], trimmed[c1+1:c2], trimmed[c2+1:]
	}
	sep := -1
	for i := 0; i < len(seconds); i++ {
		if seconds[i] == '.' || seconds[i] == ',' {
			sep = i
			break
		}
	}
	secPart, frac := seconds, []byte(nil)
	if sep >= 0 {
		secPart, frac = seconds[:sep], seconds[sep+1:]
	}
	var err error
	if dst, err = subAppendInt2(dst, hours); err != nil {
		return dst, err
	}
	dst = append(dst, ':')
	if dst, err = subAppendInt2(dst, minutes); err != nil {
		return dst, err
	}
	dst = append(dst, ':')
	if dst, err = subAppendInt2(dst, secPart); err != nil {
		return dst, err
	}
	dst = append(dst, '.')
	count := 0
	for p := 0; p < len(frac) && count < 3; {
		r, sz := subRuneAt(frac, p)
		if r == ',' {
			dst = append(dst, '.')
		} else {
			dst = append(dst, frac[p:p+sz]...)
		}
		p += sz
		count++
	}
	for ; count < 3; count++ {
		dst = append(dst, '0')
	}
	return dst, nil
}

func subTimingRuneAt(b []byte, i int) (bool, int) {
	c := b[i]
	if c < 0x80 {
		return c == ':' || c == '.' || c == ',' || (c >= '0' && c <= '9'), 1
	}
	r, sz := utf8.DecodeRune(b[i:])
	return r == ':' || r == '.' || r == ',' || subIsDigitRune(r), sz
}

func subSkipSpace(b []byte, i int) int {
	for i < len(b) {
		r, sz := subRuneAt(b, i)
		if !subIsSpaceRune(r) {
			break
		}
		i += sz
	}
	return i
}

func subContainsArrow(b []byte) bool {
	return bytes.Index(b, []byte("-->")) >= 0
}

func subNormalizeTimingLineBytes(line []byte, scratch *[]byte) ([]byte, error) {
	i := 0
	for i < len(line) {
		ok, sz := subTimingRuneAt(line, i)
		if !ok {
			break
		}
		i += sz
	}
	if i == 0 {
		return line, nil
	}
	j := subSkipSpace(line, i)
	if j+3 > len(line) || line[j] != '-' || line[j+1] != '-' || line[j+2] != '>' {
		return line, nil
	}
	j = subSkipSpace(line, j+3)
	k := j
	for k < len(line) {
		ok, sz := subTimingRuneAt(line, k)
		if !ok {
			break
		}
		k += sz
	}
	if k == j {
		return line, nil
	}
	buf := (*scratch)[:0]
	var err error
	if buf, err = subAppendVTTTimestamp(buf, line[:i]); err != nil {
		return nil, err
	}
	buf = append(buf, line[i:j]...)
	if buf, err = subAppendVTTTimestamp(buf, line[j:k]); err != nil {
		return nil, err
	}
	buf = append(buf, line[k:]...)
	*scratch = buf
	return buf, nil
}

func subVTTProxy(bw *bufio.Writer, sc *bufio.Scanner) error {
	if err := subBWString(bw, "WEBVTT\n\n"); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	cleaner := subLineCleaner{first: true, stripEach: true}
	headerDone := false
	var scratch []byte
	for sc.Scan() {
		line := cleaner.clean(sc.Bytes())
		if !headerDone {
			if len(subPyStripBytes(line)) == 0 {
				headerDone = true
			}
			continue
		}
		if subContainsArrow(line) {
			var err error
			if line, err = subNormalizeTimingLineBytes(line, &scratch); err != nil {
				return err
			}
		}
		if err := subBWWrite(bw, line); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
		if err := bw.Flush(); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return bw.Flush()
}

func subMatchSRTTime(b []byte, pos int) (end, comma int, ok bool) {
	p, ok := subTakeNDigits(b, pos, 2)
	if !ok || p >= len(b) || b[p] != ':' {
		return 0, 0, false
	}
	p++
	if p, ok = subTakeNDigits(b, p, 2); !ok || p >= len(b) || b[p] != ':' {
		return 0, 0, false
	}
	p++
	if p, ok = subTakeNDigits(b, p, 2); !ok || p >= len(b) || b[p] != ',' {
		return 0, 0, false
	}
	comma = p
	p++
	if p, ok = subTakeNDigits(b, p, 3); !ok {
		return 0, 0, false
	}
	return p, comma, true
}

func subSRTDotTimings(work []byte) []byte {
	for i := 0; i < len(work); {
		c := work[i]
		if c < 0x80 && (c < '0' || c > '9') {
			i++
			continue
		}
		if end, comma, ok := subMatchSRTTime(work, i); ok {
			work[comma] = '.'
			i = end
			continue
		}
		_, sz := subRuneAt(work, i)
		i += sz
	}
	return work
}

func subIsSRTIndexLine(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for i := 0; i < len(b); {
		c := b[i]
		if c >= '0' && c <= '9' {
			i++
			continue
		}
		if c < 0x80 {
			return false
		}
		_, sz, ok := subDigitAt(b, i)
		if !ok {
			return false
		}
		i += sz
	}
	return true
}

func subIsSRTTimingPrefix(b []byte) bool {
	p, ok := subTakeNDigits(b, 0, 2)
	if !ok || p >= len(b) || b[p] != ':' {
		return false
	}
	p++
	if p, ok = subTakeNDigits(b, p, 2); !ok || p >= len(b) || b[p] != ':' {
		return false
	}
	p++
	if p, ok = subTakeNDigits(b, p, 2); !ok || p >= len(b) || b[p] != '.' {
		return false
	}
	p++
	if p, ok = subTakeNDigits(b, p, 3); !ok || p+4 > len(b) {
		return false
	}
	return b[p] == ' ' && b[p+1] == '-' && b[p+2] == '-' && b[p+3] == '>'
}

const subWebVTT = "WEBVTT"

var subNewline = []byte{'\n'}

type subSRTEmitter struct {
	w       *bufio.Writer
	decided bool
	started bool
	ws      []byte
	matched int
}

func (e *subSRTEmitter) emit(s []byte) error {
	if e.decided {
		return subBWWrite(e.w, s)
	}
	for i := 0; i < len(s); {
		r, sz := subRuneAt(s, i)
		if !e.started {
			if subIsSpaceRune(r) {
				if len(e.ws) < 4096 { // Bound whitespace buffered while looking for WEBVTT.
					e.ws = append(e.ws, s[i:i+sz]...)
				}
				i += sz
				continue
			}
			e.started = true
		}
		if e.matched < 6 && r == rune(subWebVTT[e.matched]) {
			e.matched++
			i += sz
			if e.matched == 6 {
				e.decided = true
				if err := subBWWrite(e.w, e.ws); err != nil {
					return err
				}
				if err := subBWString(e.w, subWebVTT); err != nil {
					return err
				}
				return subBWWrite(e.w, s[i:])
			}
			continue
		}
		e.decided = true
		if err := subBWString(e.w, "WEBVTT\n\n"); err != nil {
			return err
		}
		ws := e.ws
		for len(ws) > 0 && ws[0] == '\n' {
			ws = ws[1:]
		}
		if err := subBWWrite(e.w, ws); err != nil {
			return err
		}
		if err := subBWString(e.w, subWebVTT[:e.matched]); err != nil {
			return err
		}
		return subBWWrite(e.w, s[i:])
	}
	return nil
}

func (e *subSRTEmitter) finish() error {
	if e.decided {
		return nil
	}
	e.decided = true
	if err := subBWString(e.w, "WEBVTT\n\n"); err != nil {
		return err
	}
	ws := e.ws
	for len(ws) > 0 && ws[0] == '\n' {
		ws = ws[1:]
	}
	if err := subBWWrite(e.w, ws); err != nil {
		return err
	}
	return subBWString(e.w, subWebVTT[:e.matched])
}

func subSRTToVTT(bw *bufio.Writer, sc *bufio.Scanner, sp *subSplitter) error {
	em := &subSRTEmitter{w: bw}
	cleaner := subLineCleaner{first: true, stripStart: true}
	var work, pending []byte
	hasPending := false
	for sc.Scan() {
		work = append(work[:0], cleaner.clean(sc.Bytes())...)
		work = subSRTDotTimings(work)
		if hasPending {
			if subIsSRTTimingPrefix(work) {
				hasPending = false
			} else {
				hasPending = false
				if err := em.emit(pending); err != nil {
					return err
				}
				if err := em.emit(subNewline); err != nil {
					return err
				}
			}
		}
		if sp.lastTerm && subIsSRTIndexLine(work) {
			pending = append(pending[:0], work...)
			hasPending = true
			if err := bw.Flush(); err != nil {
				return err
			}
			continue
		}
		if err := em.emit(work); err != nil {
			return err
		}
		if sp.lastTerm {
			if err := em.emit(subNewline); err != nil {
				return err
			}
		}
		if err := bw.Flush(); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if hasPending {
		if err := em.emit(pending); err != nil {
			return err
		}
		if err := em.emit(subNewline); err != nil {
			return err
		}
	}
	if err := em.finish(); err != nil {
		return err
	}
	return bw.Flush()
}

type subASSFields struct {
	count, start, end, text int
}

func subParseASSFormat(rest []byte) subASSFields {
	f := subASSFields{start: -1, end: -1, text: -1}
	idx, seg := 0, 0
	for i := 0; i <= len(rest); i++ {
		if i != len(rest) && rest[i] != ',' {
			continue
		}
		field := subPyStripBytes(rest[seg:i])
		switch {
		case subEqualFoldASCII(field, "start"):
			f.start = idx
		case subEqualFoldASCII(field, "end"):
			f.end = idx
		case subEqualFoldASCII(field, "text"):
			f.text = idx
		}
		idx++
		seg = i + 1
	}
	f.count = idx
	return f
}

func subExtractASSFields(rest []byte, f subASSFields) (start, end, text []byte, ok bool) {
	if f.count <= 0 {
		return nil, nil, nil, false
	}
	idx, seg := 0, 0
	for i := 0; i < len(rest) && idx < f.count-1; i++ {
		if rest[i] != ',' {
			continue
		}
		piece := rest[seg:i]
		switch idx {
		case f.start:
			start = piece
		case f.end:
			end = piece
		case f.text:
			text = piece
		}
		idx++
		seg = i + 1
	}
	piece := rest[seg:]
	switch idx {
	case f.start:
		start = piece
	case f.end:
		end = piece
	case f.text:
		text = piece
	}
	idx++
	if idx < f.count {
		return nil, nil, nil, false
	}
	return start, end, text, true
}

func subAppendASSTimestamp(dst, value []byte) ([]byte, bool) {
	s := subPyStripBytes(value)
	p := 0
	for p < len(s) {
		c := s[p]
		if c >= '0' && c <= '9' {
			p++
			continue
		}
		if c < 0x80 {
			break
		}
		_, sz, ok := subDigitAt(s, p)
		if !ok {
			break
		}
		p += sz
	}
	if p == 0 {
		return dst, false
	}
	hours := s[:p]
	if p >= len(s) || s[p] != ':' {
		return dst, false
	}
	p++
	minStart := p
	for k := 0; k < 2; k++ {
		if p >= len(s) {
			return dst, false
		}
		c := s[p]
		if c >= '0' && c <= '9' {
			p++
			continue
		}
		if c < 0x80 {
			return dst, false
		}
		_, sz, ok := subDigitAt(s, p)
		if !ok {
			return dst, false
		}
		p += sz
	}
	minutes := s[minStart:p]
	if p >= len(s) || s[p] != ':' {
		return dst, false
	}
	p++
	secStart := p
	for k := 0; k < 2; k++ {
		if p >= len(s) {
			return dst, false
		}
		c := s[p]
		if c >= '0' && c <= '9' {
			p++
			continue
		}
		if c < 0x80 {
			return dst, false
		}
		_, sz, ok := subDigitAt(s, p)
		if !ok {
			return dst, false
		}
		p += sz
	}
	seconds := s[secStart:p]
	if p >= len(s) || (s[p] != '.' && s[p] != ',') {
		return dst, false
	}
	p++
	var vals [3]int
	count := 0
	for p < len(s) && count < 3 {
		c := s[p]
		if c >= '0' && c <= '9' {
			vals[count] = int(c - '0')
			count++
			p++
			continue
		}
		if c < 0x80 {
			break
		}
		v, sz, ok := subDigitAt(s, p)
		if !ok {
			break
		}
		vals[count] = v
		count++
		p += sz
	}
	if count == 0 {
		return dst, false
	}
	var err error
	if dst, err = subAppendInt2(dst, hours); err != nil {
		return dst, false
	}
	dst = append(dst, ':')
	dst = append(dst, minutes...)
	dst = append(dst, ':')
	dst = append(dst, seconds...)
	dst = append(dst, '.')
	for i := 0; i < count; i++ {
		dst = append(dst, byte('0'+vals[i]))
	}
	for i := count; i < 3; i++ {
		dst = append(dst, '0')
	}
	return dst, true
}

func subASSToVTT(bw *bufio.Writer, sc *bufio.Scanner) error {
	if err := subBWString(bw, "WEBVTT\n\n"); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	cleaner := subLineCleaner{first: true, stripStart: true}
	var fields subASSFields
	hasFields, inEvents, anyCue := false, false, false
	var body, out, startBuf, endBuf []byte
	for sc.Scan() {
		line := cleaner.clean(sc.Bytes())
		stripped := subPyStripBytes(line)
		if len(stripped) >= 2 && stripped[0] == '[' && stripped[len(stripped)-1] == ']' {
			inEvents = subEqualFoldASCII(stripped, "[events]")
			continue
		}
		if !inEvents {
			continue
		}
		if subHasPrefixFoldASCII(stripped, "format:") {
			fields = subParseASSFormat(stripped[len("format:"):])
			hasFields = true
			continue
		}
		if !subHasPrefixFoldASCII(stripped, "dialogue:") || !hasFields || fields.count == 0 {
			continue
		}
		startV, endV, textV, ok := subExtractASSFields(stripped[len("dialogue:"):], fields)
		if !ok {
			continue
		}
		startBuf, ok = subAppendASSTimestamp(startBuf[:0], startV)
		if !ok {
			continue
		}
		endBuf, ok = subAppendASSTimestamp(endBuf[:0], endV)
		if !ok {
			continue
		}
		body = body[:0]
		rem := textV
		for {
			l := bytes.IndexByte(rem, '{')
			if l < 0 {
				break
			}
			r := bytes.IndexByte(rem[l:], '}')
			if r < 0 {
				break
			}
			body = append(body, rem[:l]...)
			rem = rem[l+r+1:]
		}
		body = append(body, rem...)
		w := 0
		for r := 0; r < len(body); {
			if body[r] == '\\' && r+1 < len(body) {
				switch body[r+1] {
				case 'N', 'n':
					body[w] = '\n'
					w++
					r += 2
					continue
				case 'h':
					body[w] = ' '
					w++
					r += 2
					continue
				}
			}
			body[w] = body[r]
			w++
			r++
		}
		body = subPyStripBytes(body[:w])
		if len(body) == 0 {
			continue
		}
		out = out[:0]
		if anyCue {
			out = append(out, '\n', '\n')
		}
		out = append(out, startBuf...)
		out = append(out, " --> "...)
		out = append(out, endBuf...)
		out = append(out, '\n')
		out = append(out, body...)
		if err := subBWWrite(bw, out); err != nil {
			return err
		}
		if err := bw.Flush(); err != nil {
			return err
		}
		anyCue = true
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if anyCue {
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// writeVTT streams a subtitle as WebVTT, matching the Python add-on's HTTP output.
func writeVTT(w io.Writer, r io.Reader, extension string) error {
	bw := bufio.NewWriter(w)
	switch extension {
	case "vtt":
		sc, _ := subNewScanner(r, true)
		return subVTTProxy(bw, sc)
	case "ass", "ssa":
		sc, _ := subNewScanner(r, false)
		return subASSToVTT(bw, sc)
	default:
		sc, sp := subNewScanner(r, false)
		return subSRTToVTT(bw, sc, sp)
	}
}
