package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MinMediaBase64 is the shortest inline image worth moving out of raw.
const MinMediaBase64 = 256

var (
	imagePrefix = []byte("data:image/")
	base64Mark  = []byte(";base64,")
	// mediaRefMark is what an extracted image leaves in raw;
	// ledger.inline_media reverses it.
	mediaRefMark = []byte(";ledger-sha256,")
	isMime       [256]bool
	isBase64     [256]bool
)

func init() {
	for _, c := range []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789") {
		isMime[c], isBase64[c] = true, true
	}
	for _, c := range []byte(".+-") {
		isMime[c] = true
	}
	isBase64['+'], isBase64['/'] = true, true
}

// nextImage finds the next data:image/<subtype>;base64,<data> in rec at or
// after from. It returns the match bounds and the mime type and base64
// text, or start < 0.
func nextImage(rec []byte, from int) (start, end int, mime, b64 []byte) {
	for {
		i := bytes.Index(rec[from:], imagePrefix)
		if i < 0 {
			return -1, -1, nil, nil
		}
		start = from + i
		j := start + len(imagePrefix)
		for j < len(rec) && isMime[rec[j]] {
			j++
		}
		if j == start+len(imagePrefix) || !bytes.HasPrefix(rec[j:], base64Mark) {
			from = start + 1
			continue
		}
		mime = rec[start+len("data:") : j]
		k := j + len(base64Mark)
		d := k
		for k < len(rec) && isBase64[rec[k]] {
			k++
		}
		for n := 0; n < 2 && k < len(rec) && rec[k] == '='; n++ {
			k++
		}
		return start, k, mime, rec[d:k]
	}
}

// mediaWriter moves inline images out of records into ledger.media.
type mediaWriter struct {
	pool *pgxpool.Pool
	seen map[[32]byte]bool
}

// extract replaces each inline base64 image in rec with a reference and
// stores the image. A record that already contains a reference is left as
// is, so that restoring it cannot change its text. Only images whose base64
// re-encodes to the same text are moved, which makes the restore exact.
func (m *mediaWriter) extract(ctx context.Context, rec []byte) ([]byte, bool, error) {
	if !bytes.Contains(rec, []byte("data:image/")) || bytes.Contains(rec, mediaRefMark) {
		return rec, false, nil
	}
	var out []byte
	last := 0
	for from := 0; ; {
		start, end, mime, b64 := nextImage(rec, from)
		if start < 0 {
			break
		}
		from = end
		if len(b64) < MinMediaBase64 {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(string(b64))
		if err != nil || base64.StdEncoding.EncodeToString(data) != string(b64) {
			continue
		}
		sum := sha256.Sum256(data)
		if !m.seen[sum] {
			if _, err := m.pool.Exec(ctx, `INSERT INTO ledger.media (sha256, mime, size_bytes, data)
				VALUES ($1, $2, $3, $4) ON CONFLICT (sha256) DO NOTHING`, sum[:], string(mime), len(data), data); err != nil {
				return nil, false, err
			}
			m.seen[sum] = true
		}
		if out == nil {
			out = make([]byte, 0, len(rec))
		}
		out = append(out, rec[last:start]...)
		out = append(out, "data:"...)
		out = append(out, mime...)
		out = append(out, mediaRefMark...)
		out = hex.AppendEncode(out, sum[:])
		last = end
	}
	if out == nil {
		return rec, false, nil
	}
	return append(out, rec[last:]...), true, nil
}
