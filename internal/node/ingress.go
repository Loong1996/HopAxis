package node

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const ingressOwnersKey = "ingress.owned/v1"

type ingressActivation struct {
	id        string
	policy    spec.IngressPolicy
	owner     ingress.Handle
	refreshed time.Time
}
type ingressResult struct {
	current *ingressActivation
	receipt spec.IngressReceipt
}
type ingressRuntime struct {
	remote     *networkClient
	available  []string
	ports      map[string]bool
	current    *ingressActivation
	receipt    spec.IngressReceipt
	installing *spec.IngressPolicy
	done       chan ingressResult
	cancel     context.CancelFunc
}

// Interrupted replacements can leave two independent names. Their kernel
// leases expire even if neither the controller nor the process survives.
func reclaimIngress(db persist.DB) error {
	var handles []ingress.Handle
	if e := persist.Load(db, ingressOwnersKey, &handles); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	}
	if len(handles) == 0 {
		return nil
	}
	if len(handles) > 2 {
		return errors.New("异常入站清理记录")
	}
	ctx, stop := context.WithTimeout(context.Background(), 12*time.Second)
	defer stop()
	for _, handle := range handles {
		if e := handle.Close(ctx); e != nil {
			return e
		}
	}
	return persist.Save(db, ingressOwnersKey, []ingress.Handle{})
}
func (n *Node) initIngress() {
	if e := reclaimIngress(n.db); e != nil {
		log.Print("入站插件上次清理未完成，已停用，等待内核租约超时并请管理员检查")
		return
	}
	if !nodegrant.Enabled(nodegrant.Ingress) {
		return
	}
	ports, e := localIngressScope()
	if e != nil {
		log.Print("入站插件已停用，核对 HOPAXIS_INGRESS_PORTS")
		return
	}
	n.ingress.ports = ports
	n.ingress.available = ingress.Available()
}
func (n *Node) configureHostIngress() {
	x := &n.ingress
	if n.network == nil || x.current != nil || x.done != nil || !nodegrant.Enabled(nodegrant.Ingress) {
		return
	}
	scope, e := localIngressScope()
	if e != nil {
		return
	}
	x.ports = scope
	x.remote = n.network
	n.network.mu.Lock()
	x.available = slices.Clone(n.network.info.Ingress)
	n.network.mu.Unlock()
}

func (n *Node) ingressReport(r *spec.Report) {
	x := &n.ingress
	if len(x.available) == 0 || len(r.Status.Drivers) > spec.MaxNodeCapabilities-4 {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.IngressFeature, spec.IngressManaged)
	for _, backend := range x.available {
		if backend == "nft" {
			r.Status.Drivers = append(r.Status.Drivers, spec.IngressNFT)
		}
		if backend == "iptables" {
			r.Status.Drivers = append(r.Status.Drivers, spec.IngressIPTables)
		}
	}
	if n.negotiated(spec.IngressFeature) && x.receipt.ID != "" {
		report := x.receipt
		r.Ingress = &report
	}
}
func (n *Node) protectedManagementPorts() map[int]bool {
	protected := map[int]bool{}
	protect := func(address string) {
		if u, e := url.Parse(address); e == nil && u.Host != "" {
			address = u.Host
		}
		if _, port, e := net.SplitHostPort(address); e == nil {
			if n, e := strconv.Atoi(port); e == nil {
				protected[n] = true
			}
		}
	}
	protect(n.o.Controller)
	protect(n.proxy)
	protect(n.managementSecureAddress())
	protect(n.managementOrigin())
	if port := n.managementRelay.tcpPort; port != 0 {
		protected[int(port)] = true
	}
	protect(n.managementRelay.client.Direct)
	for _, v := range n.managementRelay.client.Paths {
		protect(v.Endpoint)
	}
	for _, v := range n.managementRelay.routes {
		protect(v.Listen)
		protect(v.Endpoint)
		protect(v.SSHAddress)
	}
	return protected
}

func (n *Node) ingressAuthorized(p spec.IngressPolicy, listeners []spec.Listener) error {
	if !slices.Contains(n.ingress.available, p.Backend) {
		return errors.New("本机入站后端未授权或不可用")
	}
	if e := ingress.Authorize(n.o.ID, listeners, p); e != nil {
		return e
	}
	protected := n.protectedManagementPorts()
	if scope := n.settings.Active.Ingress; len(scope) > 0 {
		ports, e := ingress.PortScope(strings.Join(scope, ","))
		if e != nil {
			return e
		}
		if e = ingress.WithinScope(ports, protected, p); e != nil {
			return e
		}
	}
	return withinIngress(n.ingress.ports, protected, p)
}
func (x *ingressRuntime) accept(result ingressResult) {
	x.cancel()
	x.done, x.cancel, x.installing = nil, nil, nil
	x.current = result.current
	x.receipt = result.receipt
}
func (x *ingressRuntime) reject(id string, e error) {
	x.receipt = spec.IngressReceipt{ID: id, Error: e.Error()}
	if x.current != nil {
		x.receipt.Active = x.current.id
	}
}
func (n *Node) stopIngress() error {
	x := &n.ingress
	if x.done != nil {
		x.cancel()
		x.accept(<-x.done)
	}
	if x.current == nil && len(x.available) == 0 {
		return nil
	}
	if x.remote != nil && x.current != nil {
		if _, e := x.remote.call(context.Background(), networkRequest{Operation: "release"}); e != nil {
			return e
		}
	} else if e := reclaimIngress(n.db); e != nil {
		return e
	}
	x.current = nil
	x.receipt = spec.IngressReceipt{}
	return nil
}
func (n *Node) guardIngress(listeners []spec.Listener) error {
	x := &n.ingress
	if x.current != nil && n.ingressAuthorized(x.current.policy, listeners) != nil || x.installing != nil && n.ingressAuthorized(*x.installing, listeners) != nil {
		if n.stopIngress() != nil {
			return errors.New("请先确认旧入站规则已清理")
		}
	}
	return nil
}
func (n *Node) expireIngress(now time.Time) {
	x := &n.ingress
	if x.current != nil && x.done == nil && now.Sub(x.current.refreshed) >= ingress.Lease {
		n.beginIngress(spec.IngressCommand{ID: x.current.id})
	}
}
func (n *Node) ingressReply(reply spec.Reply) {
	x := &n.ingress
	if len(x.available) == 0 {
		return
	}
	if !n.negotiated(spec.IngressFeature) {
		if x.current != nil || x.done != nil {
			_ = n.stopIngress()
		}
		return
	}
	cmd := reply.Ingress
	if cmd == nil {
		if x.done == nil && x.current == nil {
			x.receipt = spec.IngressReceipt{}
		}
		return
	}
	if len(cmd.ID) < 8 || len(cmd.ID) > 96 {
		return
	}
	if x.done != nil {
		// A newer explicit withdrawal preempts an installation in progress.
		if cmd.Policy == nil && !cmd.Lease && x.installing != nil {
			x.cancel()
			x.accept(<-x.done)
		} else {
			return
		}
	}
	if cmd.Lease {
		if cmd.Policy != nil || x.current == nil || x.current.id != cmd.ID {
			return
		}
		if e := n.ingressAuthorized(x.current.policy, n.applied.Listeners); e != nil {
			_ = n.stopIngress()
			x.reject(cmd.ID, e)
			return
		}
		x.receipt = spec.IngressReceipt{ID: cmd.ID, Active: cmd.ID}
		if time.Since(x.current.refreshed) < ingress.Renew {
			return
		}
	} else if cmd.Policy != nil {
		if cmd.ID == x.receipt.ID || x.current != nil && x.current.id == cmd.ID {
			return
		}
		if e := n.ingressAuthorized(*cmd.Policy, n.applied.Listeners); e != nil {
			x.reject(cmd.ID, e)
			n.communication.quick = true
			return
		}
	}
	n.beginIngress(*cmd, reply.IngressHost)
}

func (n *Node) beginIngress(command spec.IngressCommand, grant ...*spec.HostPermit) {
	x := &n.ingress
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	done := make(chan ingressResult, 1)
	x.done, x.cancel, x.installing = done, cancel, command.Policy
	previous, db, remote := x.current, n.db, x.remote
	go func() {
		var after *ingressActivation
		var e error
		if remote != nil {
			op := networkRequest{Operation: "ingress", Ingress: &command}
			if len(grant) > 0 {
				op.Permit = grant[0]
			} else if command.Policy == nil && !command.Lease {
				op = networkRequest{Operation: "release"}
			}
			var result networkResult
			result, e = remote.call(ctx, op)
			if result.Active != "" {
				if result.Active == command.ID && command.Policy != nil {
					after = &ingressActivation{id: command.ID, policy: *command.Policy, refreshed: time.Now()}
				} else if previous != nil && previous.id == result.Active {
					current := *previous
					after = &current
					if e == nil && command.Lease {
						after.refreshed = time.Now()
					}
				}
			}
		} else {
			after, e = runIngress(ctx, db, previous, command)
		}
		receipt := spec.IngressReceipt{ID: command.ID}
		if after != nil {
			receipt.Active = after.id
		}
		if e != nil {
			receipt.Error = e.Error()
		}
		done <- ingressResult{after, receipt}
	}()
}

func runIngress(ctx context.Context, db persist.DB, old *ingressActivation, command spec.IngressCommand) (*ingressActivation, error) {
	start := time.Now()
	if command.Lease && old != nil {
		if old.owner.Renew(ctx) != nil {
			_ = reclaimIngress(db)
			return nil, errors.New("入站租约更新失败，已停止续期")
		}
		active := *old
		active.refreshed = start
		return &active, nil
	}
	if command.Policy == nil {
		if reclaimIngress(db) != nil {
			return nil, errors.New("入站清理未完成，等待内核租约超时")
		}
		return nil, nil
	}
	p := *command.Policy
	index, e := geodata.Ingress()
	if e != nil {
		return old, errors.New("本机入站地址库不可用，请核对摘要和文件")
	}
	sets, e := ingress.Networks(index, p)
	if e != nil {
		return old, e
	}
	next, e := ingress.NewHandle(p)
	if e != nil {
		return old, e
	}
	var records []ingress.Handle
	if old != nil {
		records = append(records, old.owner)
	}
	if e = persist.Save(db, ingressOwnersKey, append(records, next)); e != nil {
		return old, errors.New("入站归属记录写入失败")
	}
	if e = next.Install(ctx, p, sets); e != nil {
		cleanup, stop := context.WithTimeout(context.Background(), 12*time.Second)
		defer stop()
		if next.Close(cleanup) != nil {
			_ = reclaimIngress(db)
			return nil, errors.New("入站同步中断，已停止续期，等待内核释放")
		}
		_ = persist.Save(db, ingressOwnersKey, records)
		return old, e
	}
	if old != nil && old.owner.Close(ctx) != nil || ctx.Err() != nil || persist.Save(db, ingressOwnersKey, []ingress.Handle{next}) != nil {
		_ = reclaimIngress(db)
		return nil, errors.New("旧规则回收或持久化失败，已停止续期")
	}
	return &ingressActivation{id: command.ID, policy: p, owner: next, refreshed: start}, nil
}
