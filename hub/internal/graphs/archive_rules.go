package graphs

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
)

// Reuse the compressor and its buffer across revisions of one graph.
type packer struct {
	buf bytes.Buffer
	w   *gzip.Writer
}

func newPacker() *packer {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return &packer{w: w}
}

// The returned slice is valid until the next call. Small snapshots can cost
// more compressed, in which case we keep the original text.
func (p *packer) pack(body []byte) []byte {
	p.buf.Reset()
	p.w.Reset(&p.buf)
	// bytes.Buffer writes always succeed.
	_, _ = p.w.Write(body)
	_ = p.w.Close()
	if p.buf.Len() >= len(body) {
		return nil
	}
	return p.buf.Bytes()
}

func unpackSnapshot(data []byte) (string, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	defer r.Close()
	// Canonical JSON can expand short escapes into six-byte Unicode escapes.
	const maxBody = 3 * SnapshotBody
	b, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxBody {
		return "", errors.New("oversized stored snapshot")
	}
	return string(b), nil
}
