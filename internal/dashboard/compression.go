package dashboard

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// Only fixed bytes from the embedded filesystem are compressed. In
// particular, no API responses, credentials or user-specific HTML are
// passed to this writer. A forwarding-only Node never creates a compressor.
type staticEncoder struct {
	mu     sync.Mutex
	files  map[string][]byte
	writer *gzip.Writer
}

func (c *staticEncoder) encode(name string, raw []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := c.files[name]; b != nil {
		return b
	}
	var dst bytes.Buffer
	if c.writer == nil {
		c.files = make(map[string][]byte)
		c.writer = gzip.NewWriter(&dst)
	} else {
		c.writer.Reset(&dst)
	}
	if _, err := c.writer.Write(raw); err != nil {
		return nil
	}
	if err := c.writer.Close(); err != nil {
		return nil
	}
	c.writer.Reset(io.Discard)
	b := dst.Bytes()
	c.files[name] = b
	return b
}

var compressed staticEncoder

// Explicit gzip preferences override a wildcard. Range requests normally
// refer to bytes of the uncompressed asset and must keep that representation.
func encoding(r *http.Request) (useGzip, allowIdentity bool) {
	compress, plain, other := -1.0, -1.0, -1.0
	for _, header := range r.Header.Values("Accept-Encoding") {
		for element := range strings.SplitSeq(header, ",") {
			coding, params, hasParams := strings.Cut(element, ";")
			quality := 1.0
			if hasParams {
				k, value, ok := strings.Cut(strings.TrimSpace(params), "=")
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") || err != nil || !(q >= 0 && q <= 1) {
					q = 0
				}
				quality = q
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
				compress = quality
			case "identity":
				plain = quality
			case "*":
				other = quality
			}
		}
	}
	if compress < 0 {
		compress = other
	}
	allowIdentity = plain > 0 || plain < 0 && other != 0
	return compress > 0 && compress >= plain && (r.Header.Get("Range") == "" || !allowIdentity), allowIdentity
}
