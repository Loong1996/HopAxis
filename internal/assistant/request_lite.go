//go:build hopaxis_lite

package assistant

import (
	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
	"io"
	"net/http"
)

func (p Provider) request(req *http.Request, limit int64) ([]byte, error) {
	op := ModelRequest{Managed: p.managed, Local: p.local, Endpoint: p.endpoint, Model: p.model, Key: p.key, Models: req.Method == http.MethodGet}
	if req.Body != nil {
		defer req.Body.Close()
		b, e := io.ReadAll(io.LimitReader(req.Body, 1<<20+1))
		if e != nil || len(b) > 1<<20 {
			return nil, unavailable
		}
		op.Body = b
	}
	var out []byte
	if e := nativepack.Call(req.Context(), nativepack.Models, op, &out); e != nil {
		return nil, e
	}
	if int64(len(out)) > limit {
		return nil, unavailable
	}
	return out, nil
}
