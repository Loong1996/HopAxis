package control

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Private controller, local TLS and deterministic scheduler ticks. No Node
// on the fixture receives a listener for a disabled imported service.
func TestBatchTaskScale(t *testing.T) {
	if os.Getenv("HOPAXIS_SCALE") != "1" {
		t.Skip("set HOPAXIS_SCALE=1 to exercise 1000 and 5000 service batches")
	}
	for _, count := range []int{1000, 5000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := newMemberSite(t)
			items := make([]batchInput, count)
			for i := range items {
				items[i].Add = &spec.Service{Name: fmt.Sprintf("批量 %04d", i), Target: fmt.Sprintf("127.0.0.1:%d", 2000+i), TemplateID: "primary", Disabled: true}
			}
			payload, err := json.Marshal(map[string]any{"operation": "add", "revision": 3, "items": items})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			p := batchCall[batchPreview](t, f.admin, "/preview", string(payload))
			preview := time.Since(start)
			if len(p.Items) != count || p.Items[count-1].State != "queued" {
				t.Fatal("incomplete preview")
			}
			start = time.Now()
			b := batchConfirm(t, f, p)
			admit := time.Since(start)
			start = time.Now()
			steps := 0
			var slowest time.Duration
			for ; steps < count; steps++ {
				list, err := loadBatchIndex(f.s.db)
				if err != nil {
					t.Fatal(err)
				}
				if !list.active() {
					break
				}
				begin := time.Now()
				if err := f.s.batchStep(); err != nil {
					t.Fatal(err)
				}
				slowest = max(slowest, time.Since(begin))
			}
			run := time.Since(start)
			b = batchCall[batchDetail](t, f.admin, "/"+b.ID, "")
			cur, err := current(f.s.db)
			if err != nil || b.Counts["succeeded"] != count || len(cur.Catalog.Services) != count+2 ||
				len(cur.Plan.Listeners) != 2 || steps != (count+batchBlock-1)/batchBlock || cur.Revision != 3+int64(steps) {
				t.Fatal(err, b.batchSummary, len(cur.Catalog.Services), len(cur.Plan.Listeners), steps, cur.Revision)
			}
			seen := map[string]bool{}
			for i, r := range b.Items {
				if !r.Service.Disabled || r.Job == "" || r.Service.ID != cur.Catalog.Services[i+2].ID || seen[r.Service.ID] {
					t.Fatal("bad receipt", i)
				}
				seen[r.Service.ID] = true
			}
			// Verify paging and persisted order across the full directory.
			q := batchDirectoryQuery{Action: "page", Size: 25, Kind: "ordinary", Page: count / 25}
			var window struct {
				Rules []struct{ ID string }
				Total int
				Stamp string
			}
			raw := inventoryPost(t, f.admin, "/batch-directory", q, 200)
			settlementCheck(t, json.Unmarshal(raw, &window))
			if window.Total != count+2 || len(window.Rules) != 2 {
				t.Fatal("bad final page")
			}
			q.Move = window.Rules[1].ID
			q.Position = 1
			q.Stamp = window.Stamp
			q.Action = "move"
			inventoryPost(t, f.admin, "/batch-directory", q, 200)
			q.Action = "page"
			q.Page = 0
			settlementCheck(t, json.Unmarshal(inventoryPost(t, f.admin, "/batch-directory", q, 200), &window))
			if len(window.Rules) != 25 || window.Rules[0].ID != q.Move {
				t.Fatal("cross-page move lost")
			}
			t.Logf("directory total=%d last page bytes=%d", window.Total, len(raw))
			var size int64
			files, _ := filepath.Glob(filepath.Join(f.s.options.DataDir, "controller.db*"))
			for _, path := range files {
				if st, e := os.Stat(path); e == nil {
					size += st.Size()
				}
			}
			t.Logf("items=%d request=%d bytes preview=%v confirm=%v dispatch=%v ticks=%d slowest=%v database+wal=%.2f MiB", count, len(payload), preview, admit, run, steps, slowest, float64(size)/(1<<20))
		})
	}
}

// Validate large automatic allocations without opening any actual ports.
func TestBatchTaskScaleActivePreview(t *testing.T) {
	if os.Getenv("HOPAXIS_SCALE") != "1" {
		t.Skip("set HOPAXIS_SCALE=1 to exercise automatic allocation")
	}
	f := newMemberSite(t)
	cur, err := current(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	cur.Catalog.Nodes[0].Pool = "20001-26001"
	job := submit(t, f.s, cur.Catalog, cur.Revision)
	for _, count := range []int{1000, 5000} {
		items := make([]batchInput, count)
		for i := range items {
			items[i].Add = &spec.Service{TemplateID: "primary", Target: "127.0.0.1:8811", Name: fmt.Sprintf("Line %04d", i)}
		}
		body, err := json.Marshal(map[string]any{"revision": job.Revision, "items": items, "operation": "add"})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		preview := batchCall[batchPreview](t, f.admin, "/preview", string(body))
		t.Logf("automatic services=%d preview=%v", count, time.Since(start))
		if len(preview.Items) != count {
			t.Fatal("missing items")
		}
		for i, r := range preview.Items {
			if r.Port != 20002+i || r.State != "queued" {
				t.Fatal(i, r)
			}
		}
	}
}
