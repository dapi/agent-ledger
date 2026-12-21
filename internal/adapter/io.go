package adapter

import (
	"bufio"
	"errors"
	"io"
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
)

// Line is one record of a line-oriented source file.
type Line struct {
	No    int // 1-based
	Bytes []byte
}

// Lines streams the lines of r without a length limit; session files contain
// single lines of many megabytes. The trailing newline is stripped.
func Lines(r io.Reader) iter.Seq2[Line, error] {
	return func(yield func(Line, error) bool) {
		br := bufio.NewReaderSize(r, 1<<20)
		no := 0
		for {
			b, err := br.ReadBytes('\n')
			if len(b) > 0 {
				no++
				b = trimEOL(b)
				if !yield(Line{No: no, Bytes: b}, nil) {
					return
				}
			}
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				yield(Line{}, err)
				return
			}
		}
	}
}

func trimEOL(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
		if n := len(b); n > 0 && b[n-1] == '\r' {
			b = b[:n-1]
		}
	}
	return b
}

// Decode wraps rc with a decompressor chosen by the file name: ".zst" files
// are zstd; everything else is returned as is.
func Decode(path string, rc io.ReadCloser) (io.ReadCloser, error) {
	if !strings.HasSuffix(path, ".zst") {
		return rc, nil
	}
	dec, err := zstd.NewReader(rc, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(1<<31))
	if err != nil {
		rc.Close()
		return nil, err
	}
	return &zstdReadCloser{dec: dec, src: rc}, nil
}

type zstdReadCloser struct {
	dec *zstd.Decoder
	src io.ReadCloser
}

func (z *zstdReadCloser) Read(p []byte) (int, error) { return z.dec.Read(p) }
func (z *zstdReadCloser) Close() error {
	z.dec.Close()
	return z.src.Close()
}

// Summarize returns the first non-empty line of text, cut to max runes.
func Summarize(text string, max int) string {
	line := FirstLine(text)
	if utf8.RuneCountInString(line) <= max {
		return line
	}
	r := []rune(line)
	return string(r[:max]) + "…"
}

// FirstLine returns the first non-empty trimmed line of text.
func FirstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			return t
		}
	}
	return ""
}
