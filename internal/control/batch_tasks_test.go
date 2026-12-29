package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const batchPath = "/batch-tasks"

func batchCall[T any](t *testing.T, client webClient, path, payload string) T {
	t.Helper()
	method := "POST "
	if payload == "" {
		method = "GET "
	}
	raw, _ := client.call(t, method+batchPath+path, payload, 200)
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err, string(raw))
	}
	if strings.Contains(string(raw), "Binding") || strings.Contains(string(raw), "Digest") || strings.Contains(string(raw), "Session") {
		t.Fatal("private task state in response")
	}
	return out
}

func batchReview(t *testing.T, f *memberSite, operation, items string) batchPreview {
	t.Helper()
	cur, err := current(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"revision":%d,"operation":%q,"items":[%s]}`, cur.Revision, operation, items)
	return batchCall[batchPreview](t, f.admin, "/preview", body)
}

func batchConfirm(t *testing.T, f *memberSite, p batchPreview) batchDetail {
	t.Helper()
	return batchCall[batchDetail](t, f.admin, "/apply", `{"ticket":"`+p.Ticket+`"}`)
}

func batchAdvance(t *testing.T, f *memberSite, id string) batchDetail {
	t.Helper()
	if err := f.s.batchStep(); err != nil {
		t.Fatal(err)
	}
	return batchCall[batchDetail](t, f.admin, "/"+id, "")
}

func TestBatchTaskRecoveryRollbackAndRetry(t *testing.T) {
	f := newMemberSite(t)
	p := batchReview(t, f, "add", `{"add":{"name":"one","template_id":"primary","target":"one.example:80","port":20100}},
		{"add":{"name":"two","template_id":"primary","target":"two.example:80","port":20101}},
		{"add":{"name":"conflict","template_id":"primary","target":"three.example:80","port":20101}}`)
	if p.Ticket == "" || p.Items[0].State != "queued" || p.Items[1].State != "queued" || p.Items[2].State != "failed" || !strings.Contains(p.Items[2].Reason, "占用") {
		t.Fatalf("preview: %+v", p.Items)
	}
	testConsole(t, f.s).login(t).call(t, "POST /batch-tasks/apply", `{"ticket":"`+p.Ticket+`"}`, 409)
	b := batchConfirm(t, f, p)
	if replay := batchConfirm(t, f, p); replay.ID != b.ID || !replay.Active || replay.Counts["queued"] != 2 {
		t.Fatal(replay)
	}
	b = batchAdvance(t, f, b.ID)
	if b.Items[0].State != "applying" || b.Items[0].Job == "" {
		t.Fatal(b)
	}
	firstJob := b.Items[0].Job
	o := f.s.options
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.s, err = Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.s.Close() })
	f.s.stop()
	f.s.workers.Wait()
	f.admin = testConsole(t, f.s).login(t)
	if after := batchAdvance(t, f, b.ID); after.Items[0].Job != firstJob || after.Items[1].State != "queued" {
		t.Fatal("replayed assignment", after)
	}
	f.report(t, "a", true)
	if b = batchAdvance(t, f, b.ID); b.Items[0].State != "rolling_back" || b.Items[1].State != "queued" {
		t.Fatal(b)
	}
	f.admin.call(t, "POST /batch-tasks/"+b.ID+"/retry", `{"run":1,"items":["`+b.Items[0].Service.ID+`"]}`, 409)
	f.report(t, "a", false)
	if b = batchAdvance(t, f, b.ID); b.Items[0].State != "failed" || !strings.Contains(b.Items[0].Reason, "模拟端口") {
		t.Fatal(b)
	}
	if b = batchAdvance(t, f, b.ID); b.Items[1].State != "applying" {
		t.Fatal(b)
	}
	f.report(t, "a", false)
	b = batchAdvance(t, f, b.ID)
	if b.Active || b.Counts["failed"] != 2 || b.Counts["succeeded"] != 1 {
		t.Fatal(b)
	}
	for _, ids := range []string{fmt.Sprintf(`"%s"`, b.Items[1].Service.ID), fmt.Sprintf(`"%s","%s"`, b.Items[0].Service.ID, b.Items[0].Service.ID)} {
		f.admin.call(t, "POST /batch-tasks/"+b.ID+"/retry", `{"run":1,"items":[`+ids+`]}`, 409)
	}
	retry := batchCall[batchPreview](t, f.admin, "/"+b.ID+"/retry", `{"run":1,"items":["`+b.Items[0].Service.ID+`"]}`)
	if len(retry.Items) != 1 || retry.Items[0].State != "queued" {
		t.Fatal(retry)
	}
	if b = batchConfirm(t, f, retry); b.Run != 2 || b.Items[0].Attempts != 1 || b.Items[2].Attempts != 1 {
		t.Fatal(b)
	}
	f.admin.call(t, "POST /batch-tasks/"+b.ID+"/cancel", `{"run":1}`, 409)
	b = batchAdvance(t, f, b.ID)
	f.report(t, "a", false)
	b = batchAdvance(t, f, b.ID)
	if b.Active || b.Counts["succeeded"] != 2 || b.Items[0].Job == firstJob || b.Items[0].Attempts != 2 || b.Items[2].State != "failed" {
		t.Fatal(b)
	}
	cur, err := current(f.s.db)
	if err != nil || cur.Revision != 6 || len(cur.Catalog.Services) != 4 {
		t.Fatal(err, cur)
	}
	history := batchCall[[]batchSummary](t, f.admin, "", "")
	if len(history) != 1 || history[0].ID != b.ID || history[0].Run != 2 {
		t.Fatal(history)
	}
}

func TestBatchTaskOperationsAndCancel(t *testing.T) {
	f := newMemberSite(t)
	b := batchConfirm(t, f, batchReview(t, f, "pause", `{"id":"svc"},{"id":"hold"}`))
	b = batchAdvance(t, f, b.ID)
	if b.Items[0].State != "applying" {
		t.Fatal(b)
	}
	for range 2 {
		b = batchCall[batchDetail](t, f.admin, "/"+b.ID+"/cancel", `{"run":1}`)
		if b.Counts["cancelled"] != 1 || b.Items[1].Job != "" || b.Items[1].Attempts != 0 || b.Items[0].State != "applying" {
			t.Fatal(b)
		}
	}
	f.report(t, "a", false)
	if b = batchAdvance(t, f, b.ID); b.Active || b.Items[0].State != "succeeded" {
		t.Fatal(b)
	}
	p := batchReview(t, f, "restart", `{"id":"svc"},{"id":"hold"}`)
	if p.Items[0].State != "skipped" || p.Items[1].State != "failed" || !strings.Contains(p.Items[1].Reason, "升级") {
		t.Fatal(p.Items)
	}
	do := func(op, items string) batchDetail {
		t.Helper()
		b := batchConfirm(t, f, batchReview(t, f, op, items))
		for n := 0; b.Active && n < 6; n++ {
			b = batchAdvance(t, f, b.ID)
			d, err := active(f.s.db)
			if err != nil {
				t.Fatal(err)
			}
			if d.Job.ID != "" {
				f.report(t, d.Job.Nodes[d.Job.Completed], false)
			}
		}
		if b.Counts["succeeded"] != 1 {
			t.Fatal(op, b)
		}
		return b
	}
	do("group", `{"id":"svc","groups":["A","B"]}`)
	do("edit", `{"id":"svc","edit":{"template_id":"other","target":"changed.example:443"}}`)
	copy := do("copy", `{"id":"svc","edit":{"template_id":"primary","target":"copy.example:443","port":20222}}`).Items[0]
	if !copy.Service.Disabled || !slices.Equal(copy.Service.Groups, []string{"A", "B"}) || copy.Source != "svc" || copy.Service.ID == "svc" {
		t.Fatal(copy)
	}
	id := `{"id":"` + copy.Service.ID + `"}`
	do("enable", id)
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.RestartFeature}}}
	if _, err := f.s.exchange(f.peers["a"], r); err != nil {
		t.Fatal(err)
	}
	if result := do("restart", id); result.Items[0].Service.RestartToken == "" {
		t.Fatal(result)
	}
	do("delete", id)
	cur, err := current(f.s.db)
	if err != nil || len(cur.Catalog.Services) != 2 || cur.Catalog.Services[0].Target != "changed.example:443" || cur.Catalog.Services[1].Disabled {
		t.Fatal(err, cur)
	}
}

func TestBatchTaskGuardsAndStaleEdits(t *testing.T) {
	f := newMemberSite(t)
	guest := testConsole(t, f.s)
	guest.call(t, "GET /batch-tasks", "", 401)
	raw, _ := f.admin.call(t, "POST /keys", `{"scope":"write","name":"test"}`, 200)
	var key struct{ Token string }
	if err := json.Unmarshal(raw, &key); err != nil || key.Token == "" {
		t.Fatal(err)
	}
	guest.token = key.Token
	guest.call(t, "GET /batch-tasks", "", 403)
	guest.call(t, "POST /batch-tasks/preview", "{}", 403)
	f.admin.call(t, "POST /batch-tasks/preview", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://outside.invalid") })
	f.admin.call(t, "POST /batch-tasks/preview", `{"revision":2,"operation":"delete","items":[{"id":"svc"}]}`, 409)
	f.admin.call(t, "POST /batch-tasks/preview", `{"revision":3,"operation":"delete","items":[{"id":"svc"},{"id":"svc"}]}`, 422)
	f.admin.call(t, "POST /batch-tasks/preview", `{"revision":3,"operation":"delete","items":[{"id":"svc","port":80}]}`, 400)
	f.admin.call(t, "POST /batch-tasks/preview", `{"revision":3,"operation":"add","items":[{"add":{"id":"svc"}}]}`, 422)
	for _, owner := range []string{"portal-1", "selfservice-2", "metered-3"} {
		f.admin.call(t, "POST /batch-tasks/preview", `{"revision":3,"operation":"add","items":[{"add":{"owner":"`+owner+`"}}]}`, 409)
	}
	stale := batchReview(t, f, "delete", `{"id":"svc"}`)
	cur, _ := current(f.s.db)
	cur.Catalog.Services[0].Name = "new"
	submit(t, f.s, cur.Catalog, cur.Revision)
	f.admin.call(t, "POST /batch-tasks/apply", `{"ticket":"`+stale.Ticket+`"}`, 409)
	b := batchConfirm(t, f, batchReview(t, f, "group", `{"id":"svc","groups":["A"]},{"id":"hold","groups":["B"]}`))
	cur, _ = current(f.s.db)
	cur.Catalog.Services[0].Name = "edited later"
	submit(t, f.s, cur.Catalog, cur.Revision)
	b = batchAdvance(t, f, b.ID)
	if b.Items[0].State != "skipped" || b.Items[0].Job != "" || !strings.Contains(b.Items[0].Reason, "已变更") {
		t.Fatal(b)
	}
	b = batchAdvance(t, f, b.ID)
	if b.Items[1].State != "succeeded" || b.Active {
		t.Fatal(b)
	}
	cur, _ = current(f.s.db)
	if cur.Catalog.Services[0].Name != "edited later" || len(cur.Catalog.Services[0].Groups) != 0 || !slices.Equal(cur.Catalog.Services[1].Groups, []string{"B"}) {
		t.Fatal(cur)
	}
	b = batchConfirm(t, f, batchReview(t, f, "pause", `{"id":"svc"}`))
	if _, err := f.s.db.Exec(`INSERT INTO commerce_accounts(id,email,password,enabled,invite,created)
		VALUES('buyer','buyer@local.test',X'01',0,'invite',1);
		INSERT INTO commerce_plans VALUES('plan',0,'{}');
		INSERT INTO commerce_subscriptions VALUES('buyer','plan','svc',1)`); err != nil {
		t.Fatal(err)
	}
	if b = batchAdvance(t, f, b.ID); b.Items[0].State != "skipped" || b.Items[0].Job != "" {
		t.Fatal(b)
	}
	f.admin.call(t, "POST /batch-tasks/preview", fmt.Sprintf(`{"revision":%d,"operation":"delete","items":[{"id":"svc"}]}`, cur.Revision), 409)
}

func TestBatchTaskSharedRelayAndAllocationOrder(t *testing.T) {
	f := newMemberSite(t)
	cur, err := current(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	cur.Catalog.Nodes[0].Pool = "20001-20100"
	cur.Catalog.Templates = append(cur.Catalog.Templates, spec.Template{
		ID: "shared", Driver: "gost", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}},
	})
	cur.Catalog.Services = append(cur.Catalog.Services,
		spec.Service{ID: "one", TemplateID: "shared", Port: 20011, Target: "one.example:443"},
		spec.Service{ID: "two", TemplateID: "shared", Port: 20012, Target: "two.example:443"})
	j := submit(t, f.s, cur.Catalog, cur.Revision)
	for _, id := range j.Nodes {
		f.report(t, id, false)
	}
	p := batchReview(t, f, "delete", `{"id":"one"},{"id":"two"}`)
	for _, r := range p.Items {
		if r.State != "skipped" || !strings.Contains(r.Reason, "共享中转") {
			t.Fatalf("unsafe shared relay: %+v", p)
		}
	}
	p = batchReview(t, f, "add", `{"add":{"template_id":"primary","target":"alpha.example:443"}},
		{"add":{"template_id":"primary","target":"beta.example:443","port":20002}},
		{"add":{"template_id":"primary","target":"gamma.example:443"}}`)
	if p.Items[0].Port != 20002 || p.Items[1].State != "failed" || p.Items[2].Port != 20003 {
		t.Fatal("unexpected allocation", p)
	}
	b := batchConfirm(t, f, p)
	// A new ordinary commit can use a socket after preview. It must not
	// silently move either of the approved automatic ports.
	cur, _ = current(f.s.db)
	cur.Catalog.Services = append(cur.Catalog.Services, spec.Service{ID: "interloper", TemplateID: "primary", Port: 20002, Target: "new.example:443"})
	j = submit(t, f.s, cur.Catalog, cur.Revision)
	b = batchAdvance(t, f, b.ID)
	if b.Items[0].State != "queued" {
		t.Fatal("pending job preempted", b)
	}
	for _, id := range j.Nodes {
		f.report(t, id, false)
	}
	b = batchAdvance(t, f, b.ID)
	if b.Items[0].State != "failed" || b.Items[0].Job != "" || !strings.Contains(b.Items[0].Reason, "与预览不一致") {
		t.Fatal("silent reassignment", b)
	}
	b = batchAdvance(t, f, b.ID)
	if b.Items[2].State != "applying" {
		t.Fatal(b)
	}
	f.report(t, "a", false)
	b = batchAdvance(t, f, b.ID)
	if b.Active || b.Items[2].State != "succeeded" {
		t.Fatal(b)
	}
}

func TestBatchTaskBlockReceiptsAndHistory(t *testing.T) {
	f := newMemberSite(t)
	items := make([]string, 2*batchBlock+1)
	for i := range items {
		items[i] = fmt.Sprintf(`{"add":{"disabled":true,"template_id":"primary","target":"example.test:%d"}}`, i+1)
	}
	b := batchConfirm(t, f, batchReview(t, f, "add", strings.Join(items, ",")))
	if b.Version != 1 {
		t.Fatal(b.batchSummary)
	}
	first := b.ID
	b = batchAdvance(t, f, b.ID)
	if b.Counts["succeeded"] != batchBlock || b.Version != 2 {
		t.Fatal(b.batchSummary)
	}
	delta := batchCall[batchDelta](t, f.admin, "/"+b.ID+"?since=1", "")
	if len(delta.Updates) != 1 || delta.Updates[0].Offset != 0 || len(delta.Updates[0].Items) != batchBlock {
		t.Fatal(delta.batchSummary)
	}
	if noChange := batchCall[batchDelta](t, f.admin, "/"+b.ID+"?since=2", ""); len(noChange.Updates) != 0 {
		t.Fatal(noChange.batchSummary)
	}
	second := batchReview(t, f, "group", `{"id":"svc","groups":["test"]}`)
	f.admin.call(t, "POST /batch-tasks/apply", `{"ticket":"`+second.Ticket+`"}`, 409)
	b = batchCall[batchDetail](t, f.admin, "/"+b.ID+"/cancel", `{"run":1}`)
	if b.Active || b.Counts["cancelled"] != batchBlock+1 || b.Counts["succeeded"] != batchBlock {
		t.Fatal(b.batchSummary)
	}
	for range batchHistory + 2 {
		b = batchConfirm(t, f, batchReview(t, f, "enable", `{"id":"svc"}`))
		if b.Active || b.Counts["skipped"] != 1 {
			t.Fatal(b.batchSummary)
		}
	}
	list := batchCall[[]batchSummary](t, f.admin, "", "")
	if len(list) != batchHistory || list[0].ID != b.ID {
		t.Fatal(list)
	}
	f.admin.call(t, "GET /batch-tasks/"+first, "", 404)
	for _, entry := range list {
		b = batchCall[batchDetail](t, f.admin, "/"+entry.ID, "")
		if b.Items[0].Service.ID != "svc" || b.Counts["skipped"] != 1 {
			t.Fatal("recycled slot aliases live tasks", b)
		}
	}
}

func TestBatchTaskRecheckFailedSourceAndTicket(t *testing.T) {
	f := newMemberSite(t)
	p := batchReview(t, f, "delete", `{"id":"svc"}`)
	var stale batchTicket
	if err := persist.Load(f.s.db, batchTicketKey, &stale); err != nil {
		t.Fatal(err)
	}
	stale.Expires = time.Now().Add(-time.Second)
	if err := persist.Save(f.s.db, batchTicketKey, stale); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, "POST /batch-tasks/apply", `{"ticket":"`+p.Ticket+`"}`, 409)

	p = batchReview(t, f, "copy", `{"id":"svc","edit":{"template_id":"primary","target":"example.test:80","port":20001}}`)
	b := batchConfirm(t, f, p)
	if b.Active || b.Items[0].State != "failed" {
		t.Fatal(b)
	}
	cur, err := current(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	cur.Catalog.Services[0].Name = "new source"
	submit(t, f.s, cur.Catalog, cur.Revision)
	retry := batchCall[batchPreview](t, f.admin, "/"+b.ID+"/retry", `{"run":1,"items":["`+b.Items[0].Service.ID+`"]}`)
	if retry.Items[0].State != "skipped" || !strings.Contains(retry.Items[0].Reason, "已变更") {
		t.Fatal(retry)
	}

	p = batchReview(t, f, "pause", `{"id":"svc"}`)
	// Reservation is independent of catalog revision. A caller must not
	// get a runnable task if billing acquired the line since preview.
	if err = persist.Save(f.s.db, meteredKey, []meteredGrant{{Service: "svc", State: "opening"}}); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, "POST /batch-tasks/apply", `{"ticket":"`+p.Ticket+`"}`, 409)
	if d, e := active(f.s.db); e != nil || d.Job.ID != "" {
		t.Fatal(e, d.Job)
	}
	if list, err := loadBatchIndex(f.s.db); err != nil || len(list) != 1 || list.active() {
		t.Fatal(list, err)
	}
}
