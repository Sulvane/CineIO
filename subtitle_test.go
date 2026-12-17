package main

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestSubtitleSources(t *testing.T) {
	tests := []struct {
		name string
		info *videoInfo
		want map[string]translation
	}{
		{
			name: "nil info",
			info: nil,
			want: map[string]translation{},
		},
		{
			name: "no translations",
			info: &videoInfo{},
			want: map[string]translation{},
		},
		{
			name: "prefers vtt then srt then ass and lowercases",
			info: &videoInfo{Translations: []translation{
				{URL: "ar-ass", Language: "ar", Extension: "ASS"},
				{URL: "ar-srt", Language: "AR", Extension: "SRT"},
				{URL: "en-srt", Language: "en", Extension: "srt"},
				{URL: "en-vtt", Language: "EN", Extension: "VTT"},
			}},
			want: map[string]translation{
				"ar": {URL: "ar-srt", Language: "ar", Extension: "srt"},
				"en": {URL: "en-vtt", Language: "en", Extension: "vtt"},
			},
		},
		{
			name: "ties keep the first source",
			info: &videoInfo{Translations: []translation{
				{URL: "ar-first", Language: "ar", Extension: "vtt"},
				{URL: "ar-second", Language: "ar", Extension: "vtt"},
				{URL: "en-first", Language: "en", Extension: "srt"},
				{URL: "en-second", Language: "en", Extension: "srt"},
			}},
			want: map[string]translation{
				"ar": {URL: "ar-first", Language: "ar", Extension: "vtt"},
				"en": {URL: "en-first", Language: "en", Extension: "srt"},
			},
		},
		{
			name: "unknown extensions are ignored for ar and en",
			info: &videoInfo{Translations: []translation{
				{URL: "ar-txt", Language: "ar", Extension: "txt"},
				{URL: "en-xyz", Language: "en", Extension: "xyz"},
			}},
			want: map[string]translation{},
		},
		{
			name: "empty urls and unsupported languages are ignored",
			info: &videoInfo{Translations: []translation{
				{URL: "", Language: "ar", Extension: "vtt"},
				{URL: "fr-vtt", Language: "fr", Extension: "vtt"},
				{URL: "en-vtt", Language: "en", Extension: "vtt"},
			}},
			want: map[string]translation{
				"en": {URL: "en-vtt", Language: "en", Extension: "vtt"},
			},
		},
		{
			name: "special track fills missing arabic with its best source",
			info: &videoInfo{Translations: []translation{
				{URL: "sp-srt", Language: "sp", Extension: "srt"},
				{URL: "sp-vtt", Language: "SP", Extension: "VTT"},
				{URL: "sp-vtt-2", Language: "sp", Extension: "vtt"},
			}},
			want: map[string]translation{
				"ar": {URL: "sp-vtt", Language: "ar", Extension: "vtt"},
			},
		},
		{
			name: "special track does not override arabic",
			info: &videoInfo{Translations: []translation{
				{URL: "ar-srt", Language: "ar", Extension: "srt"},
				{URL: "sp-vtt", Language: "sp", Extension: "vtt"},
			}},
			want: map[string]translation{
				"ar": {URL: "ar-srt", Language: "ar", Extension: "srt"},
			},
		},
		{
			name: "special track accepts an unknown extension",
			info: &videoInfo{Translations: []translation{
				{URL: "sp-txt", Language: "sp", Extension: "TXT"},
			}},
			want: map[string]translation{
				"ar": {URL: "sp-txt", Language: "ar", Extension: "txt"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := subtitleSources(tc.info)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("subtitleSources() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestWriteVTT(t *testing.T) {
	tests := []struct {
		name string
		ext  string
		in   string
		want string
	}{
		{
			name: "vtt empty",
			ext:  "vtt",
			in:   "",
			want: "WEBVTT\n\n",
		},
		{
			name: "vtt proxy skips BOM header and normalizes timing",
			ext:  "vtt",
			in:   "\ufeffWEBVTT\r\n\r\n\ufeff00:01,5 --> 00:02,25 align:start\r\nHello\r\n",
			want: "WEBVTT\n\n00:00:01.500 --> 00:00:02.250 align:start\nHello\n",
		},
		{
			name: "vtt proxy needs a blank line after the header",
			ext:  "vtt",
			in:   "WEBVTT\n00:01 --> 00:02\n",
			want: "WEBVTT\n\n",
		},
		{
			name: "vtt timing formats and cue settings",
			ext:  "vtt",
			in: "WEBVTT\n\n" +
				"00:01.2-->00:02.345\n" +
				"1:2:3,4 --> 1:02:03.4567\n" +
				"00:01:02:03 --> 00:02\n" +
				" 00:01 --> 00:02\n" +
				"00:01 --> foo\n" +
				"00:01 -->   00:02  x\n",
			want: "WEBVTT\n\n" +
				"00:00:01.200-->00:00:02.345\n" +
				"01:02:03.400 --> 01:02:03.456\n" +
				"00:01:02:03 --> 00:00:02.000\n" +
				" 00:01 --> 00:02\n" +
				"00:01 --> foo\n" +
				"00:00:01.000 -->   00:00:02.000  x\n",
		},
		{
			name: "vtt unicode line separators and BOM per line",
			ext:  "vtt",
			in:   "WEBVTT\u2028\u202800:01 --> 00:02\u2028\ufeffHi\u2028",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n",
		},
		{
			name: "vtt invalid utf8 uses Python replacement subparts",
			ext:  "vtt",
			in:   "WEBVTT\n\nHi\xff\xe0\xa0there\n",
			want: "WEBVTT\n\nHi\ufffd\ufffdthere\n",
		},
		{
			name: "vtt arrow in cue text is left alone",
			ext:  "vtt",
			in:   "WEBVTT\n\nhello --> world\n",
			want: "WEBVTT\n\nhello --> world\n",
		},
		{
			name: "srt BOM CRLF cue indices and trailing newline",
			ext:  "srt",
			in:   "\ufeff1\r\n00:00:01,000 --> 00:00:02,500\r\nHello\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nWorld",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.500\nHello\n\n00:00:03.000 --> 00:00:04.000\nWorld",
		},
		{
			name: "srt existing WEBVTT with leading whitespace is kept",
			ext:  "srt",
			in:   "  WEBVTT\n\n1\n00:00:01,000 --> 00:00:02,000\nHi\n",
			want: "  WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n",
		},
		{
			name: "srt prepended header strips only leading newlines",
			ext:  "srt",
			in:   "\n\n1\n00:00:01,000 --> 00:00:02,000\nHi\n",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n",
		},
		{
			name: "srt keeps cue index without exact timing prefix",
			ext:  "srt",
			in:   "1\n00:00:01,000-->00:00:02,000\nx\n",
			want: "WEBVTT\n\n1\n00:00:01.000-->00:00:02.000\nx\n",
		},
		{
			name: "srt removes only the index before timing",
			ext:  "srt",
			in:   "1\n2\n00:00:01,000 --> 00:00:02,000\nx\n",
			want: "WEBVTT\n\n1\n00:00:01.000 --> 00:00:02.000\nx\n",
		},
		{
			name: "srt normalizes timestamp patterns inside text",
			ext:  "srt",
			in:   "00:00:01,000 --> 00:00:02,000\nsee 00:00:03,123 here\n",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nsee 00:00:03.123 here\n",
		},
		{
			name: "srt empty",
			ext:  "srt",
			in:   "",
			want: "WEBVTT\n\n",
		},
		{
			name: "srt whitespace only",
			ext:  "srt",
			in:   "   \n",
			want: "WEBVTT\n\n   \n",
		},
		{
			name: "srt invalid utf8 and BOM",
			ext:  "srt",
			in:   "\xef\xbb\xbf1\r\n00:00:01,000 --> 00:00:02,000\r\nHi\xff\xc3\xa9\r\n",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\ufffdé\n",
		},
		{
			name: "srt repeated BOM",
			ext:  "srt",
			in:   "\xef\xbb\xbf\xef\xbb\xbf1\n00:00:01,000 --> 00:00:02,000\nx",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nx",
		},
		{
			name: "srt CR line endings",
			ext:  "srt",
			in:   "1\r00:00:01,000 --> 00:00:02,000\rHi\r",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n",
		},
		{
			name: "unknown extension falls back to srt",
			ext:  "txt",
			in:   "1\n00:00:01,000 --> 00:00:02,000\nhi\n",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nhi\n",
		},
		{
			name: "ass BOM CRLF tags and escapes",
			ext:  "ass",
			in: "\ufeff[Script Info]\r\nTitle: X\r\n\r\n[Events]\r\nFormat: Start, End, Text\r\n" +
				"Dialogue: 0:00:01.50,0:00:02.5,Hello, world!\r\n" +
				"Dialogue: 0:00:03.0,0:00:04.123,{\\i1}Styled{\\i0} text\\Nline2\\nline3\\hline4\r\n",
			want: "WEBVTT\n\n00:00:01.500 --> 00:00:02.500\nHello, world!\n\n" +
				"00:00:03.000 --> 00:00:04.123\nStyled text\nline2\nline3 line4\n",
		},
		{
			name: "ass format fields are case insensitive and order independent",
			ext:  "ass",
			in:   "[events]\nFORMAT: START, END, TEXT\nDialogue: 0:00:01.05,0:00:02.0,Hi, with comma\n",
			want: "WEBVTT\n\n00:00:01.050 --> 00:00:02.000\nHi, with comma\n",
		},
		{
			name: "ssa uses ass conversion",
			ext:  "ssa",
			in:   "[Events]\nFormat: Start, End, Text\nDialogue: 0:00:01.1,0:00:02.2,one\\Ntwo\n",
			want: "WEBVTT\n\n00:00:01.100 --> 00:00:02.200\none\ntwo\n",
		},
		{
			name: "ass skips malformed and empty cues",
			ext:  "ass",
			in: "[Events]\nFormat: Start, End, Text\n" +
				"Dialogue: 0:00:01.1,0:00:02.2\n" +
				"Dialogue: bad,0:00:02.2,x\n" +
				"Dialogue: 0:00:01.1,0:00:02.2,   {\\b1}   \n" +
				"Dialogue: 0:00:01.1,0:00:02.2,ok\n",
			want: "WEBVTT\n\n00:00:01.100 --> 00:00:02.200\nok\n",
		},
		{
			name: "ass ignores lines outside events",
			ext:  "ass",
			in: "[Script Info]\nDialogue: 0:00:01.0,0:00:02.0,x\n" +
				"[Events]\nFormat: Start, End, Text\n" +
				"Dialogue: 0:00:01.0,0:00:02.0,one\n" +
				"[Other]\nDialogue: 0:00:03.0,0:00:04.0,two\n",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\none\n",
		},
		{
			name: "ass timestamp formats and trailing junk",
			ext:  "ass",
			in: "[Events]\nFormat: Start, End, Text\n" +
				"Dialogue: 000:00:01.5x,0:00:02.9999,one\n" +
				"Dialogue: 0:00:01.0,0:00:02.0,two\n" +
				"Dialogue: 0:0:01.1,0:00:02.0,three\n",
			want: "WEBVTT\n\n00:00:01.500 --> 00:00:02.999\none\n\n" +
				"00:00:01.000 --> 00:00:02.000\ntwo\n",
		},
		{
			name: "ass nested and unclosed braces",
			ext:  "ass",
			in:   "[Events]\nFormat: Start, End, Text\nDialogue: 0:00:01.1,0:00:02.2,{\\i1}bold{\\i0} and {unclosed\n",
			want: "WEBVTT\n\n00:00:01.100 --> 00:00:02.200\nbold and {unclosed\n",
		},
		{
			name: "ass invalid utf8",
			ext:  "ass",
			in:   "[Events]\nFormat: Start, End, Text\nDialogue: 0:00:01.0,0:00:02.0,Hi\xffthere\n",
			want: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\ufffdthere\n",
		},
		{
			name: "ass empty and no events",
			ext:  "ass",
			in:   "[Script Info]\nTitle: X\n",
			want: "WEBVTT\n\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := writeVTT(&buf, strings.NewReader(tc.in), tc.ext); err != nil {
				t.Fatalf("writeVTT() error = %v", err)
			}
			if got := buf.String(); got != tc.want {
				t.Fatalf("writeVTT() = %q, want %q", got, tc.want)
			}
		})
	}
}

type subTestOneByteReader struct {
	data []byte
	pos  int
}

func (r *subTestOneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestWriteVTTChunkBoundaries(t *testing.T) {
	tests := []struct {
		name string
		ext  string
		in   string
	}{
		{
			name: "vtt multibyte and invalid",
			ext:  "vtt",
			in:   "WEBVTT\r\n\r\n00:01,5 --> 00:02,25\r\nHi \xc3\xa9 \xff \xe0\xa0 there\r\n",
		},
		{
			name: "srt multibyte and invalid",
			ext:  "srt",
			in:   "\xef\xbb\xbf1\r\n00:00:01,000 --> 00:00:02,000\r\nHi \xc3\xa9 \xff \xe0\xa0 there\r\n",
		},
		{
			name: "ass multibyte and invalid",
			ext:  "ass",
			in:   "[Events]\r\nFormat: Start, End, Text\r\nDialogue: 0:00:01.0,0:00:02.0,Hi \xc3\xa9 \xff \xe0\xa0 there\r\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var whole bytes.Buffer
			if err := writeVTT(&whole, strings.NewReader(tc.in), tc.ext); err != nil {
				t.Fatalf("whole writeVTT() error = %v", err)
			}
			var chunked bytes.Buffer
			if err := writeVTT(&chunked, &subTestOneByteReader{data: []byte(tc.in)}, tc.ext); err != nil {
				t.Fatalf("chunked writeVTT() error = %v", err)
			}
			if chunked.String() != whole.String() {
				t.Fatalf("chunked output = %q, want %q", chunked.String(), whole.String())
			}
		})
	}
}

type subTestErrReader struct {
	data []byte
	pos  int
	err  error
}

func (r *subTestErrReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, r.err
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

func TestWriteVTTReadErrors(t *testing.T) {
	sentinel := errors.New("read failed")
	tests := []struct {
		name     string
		ext      string
		data     string
		wantHead string
	}{
		{name: "vtt writes header before reading", ext: "vtt", data: "", wantHead: "WEBVTT\n\n"},
		{name: "vtt streams complete lines before error", ext: "vtt", data: "WEBVTT\n\n00:01 --> 00:02\nHi\n", wantHead: "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n"},
		{name: "srt errors before header", ext: "srt", data: "", wantHead: ""},
		{name: "ass writes header", ext: "ass", data: "", wantHead: "WEBVTT\n\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			err := writeVTT(&buf, &subTestErrReader{data: []byte(tc.data), err: sentinel}, tc.ext)
			if !errors.Is(err, sentinel) {
				t.Fatalf("writeVTT() error = %v, want %v", err, sentinel)
			}
			if got := buf.String(); got != tc.wantHead {
				t.Fatalf("writeVTT() partial output = %q, want %q", got, tc.wantHead)
			}
		})
	}
}

type subTestFailWriter struct {
	err error
}

func (w *subTestFailWriter) Write(p []byte) (int, error) {
	return 0, w.err
}

type subTestShortWriter struct{}

func (subTestShortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}

func TestWriteVTTWriteErrors(t *testing.T) {
	for _, ext := range []string{"vtt", "srt", "ass"} {
		t.Run(ext, func(t *testing.T) {
			sentinel := errors.New("write failed")
			err := writeVTT(&subTestFailWriter{err: sentinel}, strings.NewReader("x"), ext)
			if !errors.Is(err, sentinel) {
				t.Fatalf("writeVTT() error = %v, want %v", err, sentinel)
			}
		})
	}
	if err := writeVTT(subTestShortWriter{}, strings.NewReader("x"), "vtt"); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short writeVTT() error = %v, want %v", err, io.ErrShortWrite)
	}
}

type subTestObservingWriter struct {
	buf    bytes.Buffer
	reads  *int
	before int
	seen   bool
}

func (w *subTestObservingWriter) Write(p []byte) (int, error) {
	if !w.seen {
		w.seen = true
		w.before = *w.reads
	}
	return w.buf.Write(p)
}

type subTestCountingReader struct {
	r     io.Reader
	reads int
}

func (r *subTestCountingReader) Read(p []byte) (int, error) {
	r.reads++
	return r.r.Read(p)
}

func TestWriteVTTVTTWritesHeaderBeforeReading(t *testing.T) {
	cr := &subTestCountingReader{r: strings.NewReader("WEBVTT\n\n00:01 --> 00:02\nHi\n")}
	w := &subTestObservingWriter{reads: &cr.reads}
	if err := writeVTT(w, cr, "vtt"); err != nil {
		t.Fatalf("writeVTT() error = %v", err)
	}
	if w.before != 0 {
		t.Fatalf("first write happened after %d reads, want 0", w.before)
	}
	want := "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHi\n"
	if got := w.buf.String(); got != want {
		t.Fatalf("writeVTT() = %q, want %q", got, want)
	}
}
