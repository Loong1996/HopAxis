package managementrelay

import (
	"io"
	"sync/atomic"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Traffic measures forwarded TLS records at the front's controller-facing
// hop. It deliberately excludes the IX's own link, SSH framing and probes.
func (s *Service) Traffic() spec.BytePair {
	return spec.BytePair{In: s.received.Load(), Out: s.sent.Load()}
}

type countedWriter struct {
	io.Writer
	count *atomic.Uint64
}

func (w countedWriter) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	w.count.Add(uint64(n))
	return n, err
}
