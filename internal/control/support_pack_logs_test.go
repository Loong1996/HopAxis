package control

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSupportPanelLogsLifecycle(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.SupportFeature}}}
	_, e := s.exchange(peer, report)
	settlementCheck(t, e)
	guest := testConsole(t, s)
	guest.call(t, "POST /panel-logs", `{"action":"list"}`, 401)
	admin := guest.login(t)
	const secret = "test-token-secret-024"
	admin.call(t, "POST /health-probes?token="+secret, `{"unapproved":"`+secret+`"}`, 400, func(r *http.Request) { r.Header.Set("X-Session", secret) })
	admin.call(t, "POST /panel-logs", `{"action":"list","area":"audit"}`, 422)
	admin.call(t, "POST /panel-logs", `{"action":"clear","through":1}`, 422)
	raw, _ := admin.call(t, "POST /panel-logs", `{"action":"download","level":"warn","area":"monitor","status":400}`, 200)
	var v panelView
	settlementCheck(t, json.Unmarshal(raw, &v))
	if len(v.Rows) != 1 || v.Rows[0].Code != 400 || v.Rows[0].Level != "warn" || strings.Contains(string(raw), secret) || strings.Contains(string(raw), admin.cookie.Value) {
		t.Fatal("unsafe or incorrect result")
	}
	var batch supportView
	raw, _ = admin.call(t, "POST /support-packs", `{"action":"preview","nodes":["a"]}`, 200)
	settlementCheck(t, json.Unmarshal(raw, &batch))
	inventoryPost(t, admin, "/support-packs", supportCommand{Action: "collect", ID: batch.ID, Confirm: true}, 200)
	msg, e := s.exchange(peer, report)
	settlementCheck(t, e)
	if msg.Support == nil || msg.Support.ID != batch.ID {
		t.Fatal("receipt was not requested")
	}
	receipt := spec.SupportSnapshot(batch.ID)
	receipt.Events = []spec.SupportEvent{{Code: "apply", At: time.Now().Unix()}}
	report.Support = &receipt
	_, e = s.exchange(peer, report)
	settlementCheck(t, e)
	raw = inventoryPost(t, admin, "/support-packs", supportCommand{Action: "download", ID: batch.ID}, 200)
	var archived struct{ Zip []byte }
	settlementCheck(t, json.Unmarshal(raw, &archived))
	z, e := zip.NewReader(bytes.NewReader(archived.Zip), int64(len(archived.Zip)))
	settlementCheck(t, e)
	if len(z.File) != 2 {
		t.Fatal("missing receipt")
	}
	for _, file := range z.File {
		f, e := file.Open()
		settlementCheck(t, e)
		data, e := io.ReadAll(f)
		f.Close()
		settlementCheck(t, e)
		if file.Name == "controller.json" && (!bytes.Contains(data, []byte(`"panel"`)) || !bytes.Contains(data, []byte(`"monitor"`))) {
			t.Fatal("no structured logs")
		}
		for _, key := range []string{secret, batch.ID, admin.cookie.Value, "unapproved", "10.1.0.1"} {
			if bytes.Contains(data, []byte(key)) {
				t.Fatal("unsafe field in archive")
			}
		}
	}
	inventoryPost(t, admin, "/panel-logs", map[string]any{"action": "clear", "confirm": true, "through": v.Through}, 200)
	raw, _ = admin.call(t, "POST /panel-logs", `{"action":"list"}`, 200)
	var after panelView
	settlementCheck(t, json.Unmarshal(raw, &after))
	if len(after.Rows) == 0 {
		t.Fatal("new requests were removed")
	}
	for _, x := range after.Rows {
		if x.Seq <= v.Through {
			t.Fatal("clear failed")
		}
	}
	rows, _ := admin.call(t, "GET /audit", "", 200)
	for _, event := range []string{"panel_logs_clear", "panel_logs_export", "support_collect", "login"} {
		if !bytes.Contains(rows, []byte(event)) {
			t.Fatal("missing audit", event)
		}
	}
}
func TestPanelJournalBound(t *testing.T) {
	var j panelJournal
	for range 3000 {
		j.record("config", 500, time.Second)
	}
	v := j.read(panelFilter{Level: "error"}, 3000)
	if n := len(v.Rows); n != len(j.records) || v.Rows[0].Seq <= v.Rows[n-1].Seq {
		t.Fatal("ring did not rotate")
	}
}
