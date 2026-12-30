package control

import (
	"context"
	"log"
	"time"
)

// The per-node cleanup in sampleResources cannot age out a permanently
// disconnected or deleted host. Keep that path cheap and sweep leftovers.
func (s *Server) expireHostSamples(ctx context.Context, now time.Time) error {
	_, e := s.db.ExecContext(ctx, "DELETE FROM observe_samples WHERE minute<=?", now.Unix()/60-hostHistoryMinutes)
	return e
}
func init() {
	register(module{App: "observe", Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(15 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				if e := s.expireHostSamples(ctx, now); e != nil && ctx.Err() == nil {
					log.Printf("清理主机资源历史失败，%v", e)
				}
			}
		}
	}})
}
