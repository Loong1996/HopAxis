package control

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRConfirmation(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	s, _ := fixture(t)
	peer := join(t, s, "a")
	p := plugins.Builtin()
	if e := s.changePlugin(pluginChange{ID: "bbr", SHA256: p.SHA256, Operation: "install"}); e != nil {
		t.Fatal(e)
	}
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.PluginFeature}}}
	sync := func(r *spec.PluginReceipt) *spec.PluginReply {
		t.Helper()
		report.Plugin = r
		reply, e := s.exchange(peer, report)
		if e != nil {
			t.Fatal(e)
		}
		return reply.Plugin
	}
	sync(nil)
	h := s.Handler()
	for _, cookie := range []string{"one", "two"} {
		s.sessions[identity.Hash(cookie)] = time.Now().Add(time.Minute)
	}
	// In-memory HTTP requests only. No test server, network or actual node.
	post := func(cookie, path string, v any, want int, out any) {
		t.Helper()
		body, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest(http.MethodPost, "https://local.invalid/api/v2/plugins/"+path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s returned %d (want %d): %s", path, w.Code, want, w.Body.String())
		}
		if out != nil {
			if e = json.Unmarshal(w.Body.Bytes(), out); e != nil {
				t.Fatal(e)
			}
		}
	}
	req := bbrRequest{ID: "bbr", SHA256: p.SHA256, Node: "a", Action: spec.PluginApply}
	before := spec.BBRParameters{Algorithm: "cubic", Qdisc: "fq_codel"}
	target := spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq"}
	act := pluginAction{ID: "bbr", SHA256: p.SHA256, Node: "a", Action: spec.PluginPlan, Target: &target}
	var c spec.PluginCommand
	post("one", "actions", act, 200, &c)
	r := &spec.PluginReceipt{ID: c.ID, Current: &before, OS: "linux", Arch: "arm64", Available: []string{"cubic", "bbr"}}
	sync(r)
	post("none", "prepare", req, 401, nil)
	post("one", "prepare", req, 409, nil)
	report.Status.Drivers = append(report.Status.Drivers, spec.PluginBBRWrite)
	sync(nil)
	act.Action = spec.PluginApply
	post("one", "actions", act, 409, nil)
	var preview bbrPreview
	post("one", "prepare", req, 200, &preview)
	if preview.Current != before || preview.Target != target || preview.Confirmation == "" {
		t.Fatal(preview)
	}
	act.Confirmation = preview.Confirmation
	post("one", "actions", act, 409, nil)
	act.ConfirmNode = "a"
	post("two", "actions", act, 409, nil)
	bad := act
	bad.Target = &before
	post("one", "actions", bad, 409, nil)
	bad = act
	bad.Action = spec.PluginRestore
	post("one", "actions", bad, 409, nil)
	post("one", "actions", act, 200, &c)
	post("one", "actions", act, 409, nil)
	if e := s.changePlugin(pluginChange{ID: "bbr", Operation: "disable", SHA256: p.SHA256}); e == nil {
		t.Fatal("cancelled a write in flight")
	}
	live := sync(nil)
	if live == nil || live.Command == nil || !plugins.ValidApproval(*live.Command) || live.Command.Approval.Expected != before || *live.Command.Target != target {
		t.Fatal(live)
	}
	r.ID = c.ID
	r.Original = &before
	r.Current = &target
	sync(r)
	post("one", "actions", act, 409, nil)
	req.Action = spec.PluginRestore
	post("one", "prepare", req, 200, &preview)
	if preview.Target != before || preview.Current != target {
		t.Fatal(preview)
	}
	act.Action = spec.PluginRestore
	act.Confirmation = preview.Confirmation
	act.Target = &before
	post("one", "actions", act, 200, &c)
	r.ID = c.ID
	r.Original = nil
	r.Current = &before
	sync(r)
	post("one", "prepare", req, 409, nil)
	req.Action = spec.PluginApply
	post("one", "prepare", req, 200, &preview)
	if _, e := s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	peer = join(t, s, "a")
	sync(nil)
	act.Action = spec.PluginApply
	act.Confirmation = preview.Confirmation
	act.Target = &target
	post("one", "actions", act, 409, nil)
}
