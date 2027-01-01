package control

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const queuePath = "/portal/selfservice/tasks"
const customerDirectory = "/portal/selfservice/directory"

type queueReply struct {
	Task   string
	Ticket string
	Rows   []selfBatchResult
	Head   selfTaskHead
	Tasks  []selfTaskHead
}

func queuePost(t *testing.T, c webClient, path string, in any) queueReply {
	t.Helper()
	var out queueReply
	settlementCheck(t, json.Unmarshal(inventoryPost(t, c, path, in, 200), &out))
	return out
}

func TestSelfQueueIsolationAndRetry(t *testing.T) {
	f := selfBatchSite(t)
	g := testCustomerGrant()
	g.Random = true
	for _, id := range []string{f.user, f.sponsor} {
		cur, err := current(f.db)
		settlementCheck(t, err)
		rec, err := selfLoad(f.db, id)
		settlementCheck(t, err)
		inventoryPost(t, f.admin, "/selfservice", selfCommand{Account: id, Action: "grant", Revision: cur.Revision, Version: rec.Version, Grant: &g}, 200)
	}
	enqueue := func(id string, c webClient, ports string) queueReply {
		t.Helper()
		cur, err := current(f.db)
		settlementCheck(t, err)
		rec, err := selfLoad(f.db, id)
		settlementCheck(t, err)
		batch := &selfBatch{Version: 1, Background: true, Ports: ports}
		for i := range strings.Split(ports, ",") {
			batch.Rows = append(batch.Rows, selfBatchItem(t, 1+i, map[string]any{"action": "create", "template": selfHandle(id, "t", "tpl"), "name": "客户规则", "source": "manual", "destination_mode": "custom", "target_host": "45.244.171.3", "target_port": 443}))
		}
		cmd := selfCommand{Account: id, Action: "batch", Version: rec.Version, Revision: cur.Revision, Key: identity.Random(), Preview: true, Batch: batch}
		p := queuePost(t, c, "/portal/selfservice", cmd)
		if len(batch.Rows) > 1 && (p.Rows[0].Port == 21000 || p.Rows[1].Port != 21000 || p.Rows[2].State != "failed") {
			t.Fatal(p)
		}
		cmd.Preview = false
		batch.Ticket = p.Ticket
		out := queuePost(t, c, "/portal/selfservice", cmd)
		if out.Task == "" || out.Task != queuePost(t, c, "/portal/selfservice", cmd).Task {
			t.Fatal("replay")
		}
		return out
	}
	a := enqueue(f.user, f.alice, "*,21000,21000")
	b := enqueue(f.sponsor, f.bob, "21002")
	inventoryPost(t, f.bob, queuePath, map[string]any{"account": f.sponsor, "id": a.Task, "action": "read"}, 404)
	inventoryPost(t, f.bob, queuePath, map[string]any{"account": f.user, "id": a.Task, "action": "cancel"}, 401)
	op := func(action string, lines ...int) map[string]any {
		return map[string]any{"account": f.user, "id": a.Task, "action": action, "lines": lines}
	}
	if guardBatchRollback(f.db) == nil || pre24Rollback(f.db) == nil {
		t.Fatal("downgrade allowed while queue active")
	}
	before := queuePost(t, f.alice, queuePath, op("read"))
	if before.Head.Pending != 2 || before.Head.Failed != 1 {
		t.Fatal(before)
	}
	after := queuePost(t, f.alice, queuePath, op("cancel", 1))
	if after.Rows[0].State != "cancelled" || after.Head.Pending != 1 {
		t.Fatal(after)
	}
	for range 5 {
		settlementCheck(t, f.selfQueueStep())
		productAck(t, f)

	}
	after = queuePost(t, f.alice, queuePath, op("read"))
	if after.Head.Pending != 0 || after.Rows[1].State != "succeeded" {
		t.Fatal(after)
	}
	other := queuePost(t, f.bob, queuePath, map[string]any{"account": f.sponsor, "id": b.Task, "action": "read"})
	if other.Head.Pending != 0 || other.Rows[0].State != "succeeded" {
		t.Fatal(other)
	}
	inventoryPost(t, f.alice, queuePath, op("retry", 2), 409)
	var retry selfBatch
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, queuePath, op("retry", 3), 200), &retry))
	if len(retry.Rows) != 1 || retry.Rows[0].Line != 3 || !strings.Contains(string(retry.Rows[0].Rule), "21000") {
		t.Fatal(retry)
	}
	raw := inventoryPost(t, f.alice, customerDirectory, batchDirectoryQuery{Account: f.user, Action: "page", Kind: "self", Size: 1}, 200)
	if strings.Contains(string(raw), other.Rows[0].ID) || !strings.Contains(string(raw), after.Rows[1].ID) || strings.Contains(string(raw), "\"tpl\"") {
		t.Fatal(string(raw))
	}
	// Personal tasks do not wait for or mutate deployment jobs.
	cmd := selfCommandAt(t, f, "batch")
	cmd.Batch = &selfBatch{Version: 1, Background: true, Rows: []selfBatchRow{selfBatchItem(t, 1, map[string]any{"action": "star", "id": after.Rows[1].ID})}}
	cmd.Preview = true
	cmd.Batch.Ticket = queuePost(t, f.alice, "/portal/selfservice", cmd).Ticket
	cmd.Preview = false
	queuePost(t, f.alice, "/portal/selfservice", cmd)
	settlementCheck(t, f.selfQueueStep())
	raw = inventoryPost(t, f.alice, customerDirectory, batchDirectoryQuery{Account: f.user, Action: "page", State: "star"}, 200)
	if !strings.Contains(string(raw), "\"star\":true") {
		t.Fatal(string(raw))
	}
}
func TestBatchDirectoryScopeAndOrder(t *testing.T) {
	f := newMemberSite(t)
	type result struct {
		Rules []struct{ ID string }
		Total int
		Stamp string
	}
	page := func(q batchDirectoryQuery) result {
		q.Action = "page"
		var out result
		settlementCheck(t, json.Unmarshal(inventoryPost(t, f.admin, "/batch-directory", q, 200), &out))
		return out
	}
	q := batchDirectoryQuery{Kind: "ordinary", Page: 1, Size: 1}
	row := page(q)
	if row.Total != 2 || len(row.Rules) != 1 {
		t.Fatal(row)
	}
	q.Action = "move"
	q.Move = row.Rules[0].ID
	q.Stamp = row.Stamp
	q.Position = 1
	inventoryPost(t, f.admin, "/batch-directory", q, 200)
	inventoryPost(t, f.admin, "/batch-directory", q, 409)
	q.Page = 0
	if page(q).Rules[0].ID != q.Move {
		t.Fatal("order lost")
	}
	if page(batchDirectoryQuery{Kind: "ordinary", Entry: "a", Template: "primary", Query: "31415"}).Total != 1 {
		t.Fatal("wrong filter")
	}
}
func TestBatchTrialReceiptsAndConfirmation(t *testing.T) {
	f := newMemberSite(t)
	cur, e := current(f.s.db)
	settlementCheck(t, e)
	cur.Catalog.EntryGroups[0].Nodes = []string{"a", "ready"}
	cur.Catalog.Services = append(cur.Catalog.Services, spec.Service{ID: "extra", TemplateID: "primary", Port: 20002, Target: "127.0.0.1:31417"}, spec.Service{ID: "third", TemplateID: "primary", Port: 20005, Target: "127.0.0.1:31418"})
	j := submit(t, f.s, cur.Catalog, cur.Revision)
	tick := func(id string, x *spec.ProbeResult) *spec.ProbeCommand {
		a, e := read[spec.Assignment](f.s.db, "SELECT body FROM assignments WHERE id=?", id)
		settlementCheck(t, e)
		st := spec.NodeStatus{ID: id, Revision: a.Revision, Drivers: []string{"native"}, Resources: &spec.Resources{AppliedGeneration: a.Generation, SampledAt: time.Now()}}
		reply, e := f.s.exchange(f.peers[id], spec.Report{Status: st, Operation: a.Operation, Applied: a.Generation, Probe: x})
		settlementCheck(t, e)
		return reply.Probe
	}
	for _, id := range j.Nodes {
		tick(id, nil)
	}
	target, e := net.Listen("tcp", "127.0.0.1:0")
	settlementCheck(t, e)
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	preview := batchReview(t, f, "trial", fmt.Sprintf(`{"id":"svc","edit":{"template_id":"primary","target":%q,"port":20003}},{"id":"extra","edit":{"template_id":"primary","target":"127.0.0.1:31417","port":20004}},{"id":"third","edit":{"template_id":"primary","target":"127.0.0.1:31418","port":20006}}`, target.Addr().String()))
	b := batchConfirm(t, f, preview)
	next := func(code int) {
		f.admin.call(t, "POST /batch-tasks/"+b.ID+"/trial", fmt.Sprintf(`{"action":"next","service":"extra","version":%d}`, b.Version), code)
	}
	next(409)
	b = batchAdvance(t, f, b.ID)
	ack := func() {
		for range 4 {
			d, e := active(f.s.db)
			settlementCheck(t, e)
			if d.Job.ID == "" {
				break
			}
			tick(d.Job.Nodes[d.Job.Completed], nil)
		}
	}
	ack()
	b = batchAdvance(t, f, b.ID)
	// A successful deployment by itself is insufficient. A missing
	// generation blocks every later row until a new test is authorized.
	f.report(t, "a", false)
	b = batchAdvance(t, f, b.ID)
	if b.Trial.Phase != "blocked" || b.Items[1].State != "queued" {
		t.Fatal("accepted missing applied generation", b.Trial)
	}
	next(409)
	tick("a", nil)
	f.admin.call(t, "POST /batch-tasks/"+b.ID+"/trial", fmt.Sprintf(`{"action":"test","service":"svc","version":%d}`, b.Version), 200)
	b = batchAdvance(t, f, b.ID)
	if b.Trial.Phase != "checking" || len(b.Trial.Checks) != 2 || b.Items[1].State != "queued" {
		t.Fatalf("%+v %+v", b.Trial, b.Items)
	}
	next(409)
	for i := range 2 {
		c := b.Trial.Checks[i]
		if c.Probe == "" {
			t.Fatal("no test", c)
		}
		probe := tick(c.Entry, nil)
		if probe == nil || probe.Kind != "tcp" {
			t.Fatal("missing tcp check")
		}
		assignment, err := read[spec.Assignment](f.s.db, "SELECT body FROM assignments WHERE id=?", c.Entry)
		settlementCheck(t, err)
		if probe.Endpoint != target.Addr().String() {
			t.Fatal("unexpected target")
		}
		observe.Run(t.Context(), *probe, c.Entry, assignment.Listeners, func(x spec.ProbeResult) {
			if x.Status != "done" || x.Received != 3 {
				t.Fatal(x)
			}
			tick(c.Entry, &x)
		})
		b = batchAdvance(t, f, b.ID)
		if i == 0 {
			next(409)
			// Keep the real controller's shared ten-second test throttle intact.
			time.Sleep(10 * time.Second)
			b = batchAdvance(t, f, b.ID)
		}
	}
	if b.Trial.Phase != "confirm" || b.Items[1].State != "queued" {
		t.Fatal(b.Trial)
	}
	next(200)
	next(409)
	b = batchAdvance(t, f, b.ID)
	ack()
	b = batchAdvance(t, f, b.ID)
	if !b.Active || b.Trial.Phase != "confirm" || b.Items[2].State != "queued" {
		t.Fatal(b)
	}
	f.admin.call(t, "POST /batch-tasks/"+b.ID+"/trial", fmt.Sprintf(`{"action":"next","service":"third","version":%d}`, b.Version), 200)
	b = batchAdvance(t, f, b.ID)
	ack()
	b = batchAdvance(t, f, b.ID)
	if b.Active || b.Counts["succeeded"] != 3 {
		t.Fatal(b)
	}
}

func TestBatchDirectoryBrowser(t *testing.T) {
	runSelfBrowser(t, selfBrowserStart+`
    page.goto(origin+'/admin#selfservice',wait_until='networkidle')
    loc('[data-do=self-admin-edit]').click()
    loc('#sheet [name=limit]').fill('3')
    loc('[name=first]').fill('20001')
    loc('[name=last]').fill('20003')
    for key,label in [('templates','入口'),('destinations','落地')]:
        loc('#sheet [name='+key+']').check()
        loc('#sheet [name='+key+'0]').fill(label)
    submit()
    expect(loc('#self-admin')).to_contain_text('已授权')
    page.goto(origin+'/portal',wait_until='networkidle')
    loc('[data-do=tab][data-id=selfservice]').click()
    for n in [1,2]:
        loc('[data-do=self-create]').click()
        loc('#sheet [name=name]').fill('我的规则'+str(n))
        loc('#sheet [name=port]').fill(str(20000+n))
        submit()
        expect(loc('[data-self-tick]')).to_have_count(n, timeout=9500)
        expect(loc('[data-do=self-create]')).to_be_visible(timeout=9500)
    loc('.self-rule [draggable]').first.click()
    loc('#sheet [name=position]').fill('2')
    submit()
    expect(loc('.self-rule').first).to_contain_text('我的规则2')
    loc('[data-do=self-select-all]').click()
    loc('[data-do=self-bulk]').click()
    loc('#sheet [name=bulk_action]').select_option('stop')
    loc('#sheet [name=background]').check()
    loc('#sheet [type=submit]').click()
    expect(loc('.self-results')).to_contain_text('2 / 2')
    loc('#sheet [type=submit]').click()
    expect(loc('#self-queue')).to_be_visible()
    page.reload(wait_until='networkidle')
    loc('[data-do=tab][data-id=selfservice]').click()
    loc('[data-do=self-tasks]').click()
    expect(loc('#self-queue')).to_contain_text('已处理 2 / 2 · 失败 0',timeout=14000)
    page.goto(origin+'/admin#routes',wait_until='networkidle')
    loc('[data-do=route-view][data-id=directory]').click()
    expect(loc('#server-directory tbody tr')).to_have_count(2)
    loc('#server-directory [name=kind]').select_option('self')
    expect(loc('#server-directory [data-choice]')).to_have_count(0)
    loc('[data-do=batch]').first.click()
    loc('[name=filterKind]').select_option('self')
    expect(loc('#batch-rows [data-item]')).to_have_count(2)
    expect(loc('#batch-rows [data-item]').first).to_be_disabled()
    expect(loc('#batch-protected')).to_contain_text('自助')
    browser.close()
`)
}

func TestSelfQueueRestartAndRevocation(t *testing.T) {
	f := selfBatchSite(t)
	makeTask := func(port int) string {
		cmd := selfCommandAt(t, f, "batch")
		cmd.Batch = &selfBatch{Background: true, Version: 1, Rows: []selfBatchRow{selfBatchItem(t, 1, map[string]any{
			"action": "create", "source": "manual", "name": "测试", "template": selfHandle(f.user, "t", "tpl"), "destination_mode": "custom", "target_host": "45.244.171.3", "target_port": 443, "port": port,
		})}}
		cmd.Preview = true
		cmd.Batch.Ticket = queuePost(t, f.alice, "/portal/selfservice", cmd).Ticket
		cmd.Preview = false
		return queuePost(t, f.alice, "/portal/selfservice", cmd).Task
	}
	first := makeTask(21000)
	second := makeTask(21001)
	settlementCheck(t, f.selfQueueStep())
	d, e := active(f.db)
	settlementCheck(t, e)
	if d.Job.ID == "" {
		t.Fatal("no deployment")
	}
	inventoryPost(t, f.alice, queuePath, map[string]any{"account": f.user, "id": first, "action": "cancel"}, 409)
	options := f.options
	settlementCheck(t, f.Close())
	f.Server, e = Open(options)
	settlementCheck(t, e)
	t.Cleanup(func() { f.Close() })
	f.stop()
	f.workers.Wait()
	settlementCheck(t, f.selfQueueStep())
	resumed, e := active(f.db)
	settlementCheck(t, e)
	if resumed.Job.ID != d.Job.ID {
		t.Fatal("job was replayed")
	}
	productAck(t, f)
	settlementCheck(t, f.selfQueueStep())
	cur, rec := selfCurrent(t, f)
	if len(cur.Catalog.Services) != 1 {
		t.Fatal("missing service")
	}
	admin := testConsole(t, f.Server).login(t)
	inventoryPost(t, admin, "/selfservice", selfCommand{Action: "disable", Account: f.user, Revision: cur.Revision, Version: rec.Version}, 200)
	settlementCheck(t, f.selfQueueStep())
	var history []selfTaskHead
	settlementCheck(t, tgLoad(f.db, selfQueueKey(f.user), &history))
	if len(history) != 2 || history[0].ID != first || history[0].Pending != 0 || history[1].ID != second || history[1].Failed != 1 {
		t.Fatal(history)
	}
	cur, _ = selfCurrent(t, f)
	if len(cur.Catalog.Services) != 1 {
		t.Fatal("revoked task was applied")
	}
}

func TestSelfQueueSubscriptionIsPersonalOnly(t *testing.T) {
	f := newInventorySite(t)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	var out struct {
		Rules []struct {
			ID             string
			Readonly, Star bool
		}
	}
	readPage := func() {
		raw := inventoryPost(t, f.alice, customerDirectory, batchDirectoryQuery{Account: f.user, Action: "page", Kind: "subscription"}, 200)
		settlementCheck(t, json.Unmarshal(raw, &out))
		if len(out.Rules) != 1 || !out.Rules[0].Readonly || strings.Contains(string(raw), "dest.test") || strings.Contains(string(raw), "cs-") {
			t.Fatal(string(raw))
		}
	}
	readPage()
	id := out.Rules[0].ID
	cur, rec := selfCurrent(t, f)
	cmd := selfCommand{Account: f.user, Action: "batch", Preview: true, Key: identity.Random(), Revision: cur.Revision, Version: rec.Version, Batch: &selfBatch{Background: true, Version: 1, Rows: []selfBatchRow{
		selfBatchItem(t, 1, map[string]any{"action": "star", "id": id}),
		selfBatchItem(t, 2, map[string]any{"action": "delete", "id": id}),
	}}}
	preview := queuePost(t, f.alice, "/portal/selfservice", cmd)
	if preview.Rows[0].State != "ready" || preview.Rows[1].State != "failed" {
		t.Fatal(preview)
	}
	cmd.Preview = false
	cmd.Batch.Ticket = preview.Ticket
	queuePost(t, f.alice, "/portal/selfservice", cmd)
	settlementCheck(t, f.selfQueueStep())
	readPage()
	after, _ := selfCurrent(t, f)
	if !out.Rules[0].Star || after.Revision != cur.Revision {
		t.Fatal(out)
	}
}
