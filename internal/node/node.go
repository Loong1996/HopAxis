// Package node runs a local forwarding executor. Its last accepted assignment
// and durable statistics queue do not depend on availability of the controller.
package node

import (
	"bytes"
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

type Options struct {
	NoConnectionAudit                               bool
	ManagementAddress                               string
	ManagementMode, ManagementCA                    string
	AllowManagementRelays                           bool
	AllowKernels                                    bool
	KernelActions, KernelManifest                   string
	LocalStatus                                     bool
	UpdateBridge                                    string
	Announce, DisplayName                           string
	Updates, UpdateAllowed                          bool
	ProxyFile, PackageDir                           string
	ID, Controller, Fingerprint, TokenFile, Version string
	Driver                                          driver.Options
}
type enrollment struct {
	ID, Pin string
	Pair    identity.Pair
}
type Node struct {
	recovery         recoveryState
	secureLink       spec.SecureSelection
	secureLocked     bool
	secureTried      int64
	secureFailure    string
	secureAfter      time.Time
	recorder         *auditQueue // central upload queue, also drains after a mode change
	localRecorder    *auditQueue
	auditPending     bool
	settings         nodeSettingsState
	ixPorts          map[string]ixPortLease
	download         nodeDownload
	channel          channelSettings
	viaWSS           atomic.Bool
	continuity       continuity
	network          *networkClient
	networkChecked   time.Time
	bbrBridge        bbrConnection
	access           entryAccess
	carrier          nodeCarrier
	ix               ixProbe
	power            nodePower
	ingress          ingressRuntime
	support          supportRuntime
	health           nodeHealth
	managedWG        wgRuntime
	entryDigest      string
	communication    communication
	kernels          kernelRuntime
	managementRelay  managementRelayState
	dockerWait       dockerHostWait
	local            *localStatus
	externalServices externalServiceReporter
	accountLimits    []spec.AccountLimit
	blockedRelays    []string
	proxy            string
	features         []string
	observer         observation
	o                Options
	db               *persist.Store
	driver           *driver.Manager
	auth             enrollment
	client           *http.Client
	interfaces       []string
	meter            meter
	applied          spec.Assignment
	rejected         int64
	lastError        string
	renewAfter       time.Time
	diverged         bool
	backlog          bool
	batchError       string
}

func Run(ctx context.Context, o Options) error {
	u, e := url.Parse(o.Controller)
	if e != nil || u.Scheme != "https" && !spec.ValidManagementTCP(o.Controller) || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || o.ID == "" {
		return errors.New("请设置 --controller https://主机:端口 或获准的 tcp:// 中继地址和 --id 节点标识")
	}
	if u.Scheme == "tcp" && (o.ManagementAddress != "" || o.Announce != "") {
		return errors.New("TCP 中继登记请使用单节点令牌，不可同时指定独立地址或批量发现")
	}
	db, e := persist.Open(o.Driver.DataDir, "node", nodeSchema)
	if e != nil {
		return e
	}
	defer db.Close()
	o.Driver.LimitDB = db.DB
	configureNICLimits(&o.Driver)
	if address, err := url.Parse(o.Controller); err == nil {
		o.Driver.ManagementHost = strings.ToLower(strings.TrimSuffix(address.Hostname(), "."))
	}
	m, e := driver.New(o.Driver)
	if e != nil {
		return e
	}
	n := Node{db: db, driver: m, o: o}
	if _, e := os.Stat(filepath.Join(o.Driver.DataDir, "audit-outbox.db")); e == nil {
		n.auditPending = true
	}
	defer n.closeAuditRecorders()
	defer m.Close()
	n.initManagedWG()
	defer func() { n.network.close() }()
	n.initIngress()
	defer n.stopIngress()
	n.support.init()
	if err := n.loadPower(); err != nil {
		return err
	}
	if err := persist.Load(db, communicationMeterKey, &n.communication.counter.sample); err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Print("管理通信统计读取失败，已重新开始观测")
	}
	defer n.communication.counter.save(db, true)
	defer n.observer.close()
	defer n.health.close()
	defer n.carrier.close()
	defer n.ix.close()
	defer n.download.close()
	if err := n.restoreContinuity(); err != nil {
		return err
	}
	if err := n.start(); err != nil {
		return err
	}
	defer n.stopKernels()
	defer n.closeManagementRelay()
	if o.LocalStatus {
		if local, err := listenLocal(n.o, n.auth.Pair.Cert != ""); err != nil {
			log.Print("本机状态接口暂不可用，请检查数据目录的路径长度与权限")
		} else {
			n.local = local
			defer local.close()
		}
	}
	defer func() {
		n.client.CloseIdleConnections()
		if e := n.sample(); e != nil {
			log.Printf("最后一次采样失败 %v", e)
		}
	}()
	log.Printf("Node %s 已启动，可用驱动 %s", o.ID, strings.Join(m.Capabilities(), ", "))
	return n.loop(ctx)
}
func (n *Node) start() error {
	err := persist.Load(n.db, "identity", &n.auth)
	if errors.Is(err, sql.ErrNoRows) {
		if n.o.TokenFile == "" {
			return errors.New("首次登记需要 --token-file")
		}
		_, priv, e := identity.CSR(n.o.ID, "")
		if e != nil {
			return e
		}
		n.auth = enrollment{n.o.ID, n.o.Fingerprint, identity.Pair{Key: priv}}
		if _, e = identity.Pin(n.auth.Pin); e != nil {
			return e
		}
		err = persist.Save(n.db, "identity", n.auth)
	}
	if err != nil {
		return err
	}
	if err = n.loadRecovery(); err != nil {
		return err
	}
	if n.auth.ID != n.o.ID || n.auth.Pin != n.o.Fingerprint {
		return errors.New("数据目录绑定的节点 ID 或控制器指纹不符，请检查配置")
	}
	if e := n.loadProxy(); e != nil {
		return e
	}
	n.loadManagementRelay()
	if e := n.loadSecure(); e != nil {
		return e
	}
	if n.o.ManagementAddress != "" {
		u, e := nodechannel.Endpoint(n.o.ManagementAddress)
		if e != nil {
			return e
		}
		n.driver.RememberManagementPeer(u.Hostname())
	}
	if e := n.loadChannel(); e != nil {
		return e
	}
	if e := n.transport(); e != nil {
		return e
	}
	n.discoverNetwork(true)
	if err = persist.Load(n.db, "assignment", &n.applied); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if n.applied, err = streamAssignment(n.applied, n.auth.Pair.Key, false); err != nil {
		return err
	}
	if err = persist.Load(n.db, "interfaces", &n.interfaces); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = persist.Load(n.db, "baselines", &n.meter.previous); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = persist.Load(n.db, "blocked-relays", &n.blockedRelays); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	n.driver.SetBlockedRelays(n.blockedRelays)
	if err := n.loadNodeSettings(); err != nil {
		return err
	}
	if err := n.restoreManagedWG(); err != nil {
		return err
	}
	if err := n.restoreEntryGate(); err != nil {
		return err
	}
	if err := n.loadAccountLimits(); err != nil {
		return err
	}
	if n.applied.Generation > 0 {
		if n.auth.Pair.Cert == "" {
			return errors.New("本机身份丢失，无法启动转发")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := n.awaitFirewall(ctx, n.applied); err != nil {
			return err
		}
		if err := n.restoreAccess(); err != nil {
			return fmt.Errorf("恢复入口访问策略失败: %w", err)
		}
		if e := n.driver.ApplyAccess(driver.AuditRevision(n.firewallContext(ctx, n.applied), n.applied.Revision), n.applied.Listeners, n.access.runtime); e != nil {
			return fmt.Errorf("恢复已确认配置失败: %w", e)
		}
		n.network.finish(n.applied.Host)
	}
	return nil
}
func (n *Node) transport() error {
	client, e := n.managementClient(n.auth.Pair, n.channel)
	if e != nil {
		return e
	}
	if n.auth.Pair.Cert != "" {
		n.renewAfter = client.Transport.(*http.Transport).TLSClientConfig.Certificates[0].Leaf.NotAfter.AddDate(0, -2, 0)
	}
	if n.client != nil {
		n.client.CloseIdleConnections()
	}
	n.client = client
	return nil
}
func (n *Node) post(ctx context.Context, path string, body, dst any) error {
	return n.postVia(ctx, n.client, path, body, dst)
}
func (n *Node) postVia(ctx context.Context, client *http.Client, path string, body, dst any) error {
	b, e := json.Marshal(body)
	if e != nil {
		return e
	}
	n.communication.countPost(b, body)
	var compressed bool
	if pulse, ok := body.(spec.Pulse); ok {
		b, compressed = compressPulse(b, pulse)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, n.managementOrigin()+"/api/v2/node/"+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if n.managementRelay.latency > 0 {
		req.Header.Set("X-HopAxis-Rtt", fmt.Sprint(n.managementRelay.latency))
	}
	if n.secureLink.Version > 0 {
		req.Header.Set("X-HopAxis-Link", fmt.Sprint(n.secureLink.Version))
	}
	if path == "pulse" || path == "exchange" {
		if n.secureFailure != "" {
			req.Header.Set("X-HopAxis-Link-Failure", fmt.Sprint(n.secureTried, "/", n.secureFailure))
		}
	}
	if path == "exchange" {
		if reason := n.channelRestriction(); reason != "" {
			req.Header.Set("X-HopAxis-Link-Restriction", reason)
		}
		req.Header.Set(spec.HoldHeader, "1")
	}
	stopSampling := n.sampleDuringRequest()
	defer stopSampling()
	n.managementRelay.request = time.Now()
	var managementLink atomic.Pointer[httptrace.GotConnInfo]
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		managementLink.Store(&info)
	}}))
	resp, e := client.Do(req)
	link := managementLink.Load()
	if e != nil {
		if path == "exchange" {
			n.local.diagnose(0, nodechannel.Diagnostic(e))
		}
		n.retireTimedOutLink(ctx, link, e)
		n.managementResult(e)
		return e
	}
	defer resp.Body.Close()
	if link != nil && (path == "pulse" || path == "exchange") && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent) {
		n.viaWSS.Store(nodechannel.Carried(link.Conn))
	}
	if (resp.TLS != nil || link != nil && nodechannel.Secure(link.Conn)) && n.driver != nil {
		n.driver.RememberManagementPeer(req.URL.Hostname())
		if link != nil && link.Conn != nil && link.Conn.RemoteAddr() != nil {
			n.driver.RememberManagementPeer(link.Conn.RemoteAddr().String())
		}
	}
	n.communication.protocol = resp.Proto
	if path == "pulse" {
		if resp.StatusCode == http.StatusNoContent {
			n.managementResult(nil)
			return nil
		}
		if pulseReset(resp.StatusCode) {
			return errSnapshotRequired
		}
	}
	if resp.StatusCode != http.StatusOK {
		// A controller may have rolled back in place. Its strict decoder can
		// reject fields it negotiated before restarting. Re-negotiate on the
		// next scheduled heartbeat without discarding identities, receipts,
		// applied policy, usage or the existing reconnect backoff.
		if path == "exchange" && resp.StatusCode == http.StatusBadRequest {
			n.features = nil
		}
		if path == "exchange" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			n.local.diagnose(0, "node-cert")
		}
		if path == "activate" && (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusGone) {
			return fmt.Errorf("接入续办被拒绝 HTTP %d: %w", resp.StatusCode, errRejected)
		}
		if path == "enroll" && resp.StatusCode == http.StatusForbidden {
			return errRejected
		}
		return fmt.Errorf("%s 返回 HTTP %d", path, resp.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 64<<20+1))
	n.communication.counter.add(func(v *spec.ManagementBytes) { v.App.In += uint64(len(data)) })
	if e == nil {
		if len(data) > 64<<20 {
			e = errors.New("管理响应过大")
		} else {
			e = json.Unmarshal(data, dst)
		}
	}
	n.retireTimedOutLink(ctx, link, e)
	n.managementResult(e)
	return e
}
func (n *Node) register(ctx context.Context) error {
	csr, _, err := identity.CSR(n.o.ID, n.auth.Pair.Key)
	if err != nil {
		return err
	}
	req := spec.Enrollment{ID: n.o.ID, CSR: csr}
	path := "renew"
	token, attempt := n.local.credential()
	req.Token = token
	if n.auth.Pair.Cert == "" {
		path = "enroll"
		req.Address, req.Name = n.o.Announce, n.o.DisplayName
		if req.Token == "" {
			b, e := os.ReadFile(n.o.TokenFile)
			if e != nil {
				return fmt.Errorf("无法读取一次性登记文件: %w", e)
			}
			req.Token = strings.TrimSpace(string(b))
			clear(b)
			if req.Token == "" {
				return errWaitingToken
			}
		}
	}
	var result struct{ Cert string }
	policy := n.channel
	var body any = req
	client := n.client
	if n.managementSecureAddress() != "" && path == "enroll" {
		policy.Token = req.Token
		client, err = n.managementClient(n.auth.Pair, policy)
		policy.Token = ""
		if err != nil {
			return err
		}
		defer client.CloseIdleConnections()
	}
	if attempt != 0 && strings.HasPrefix(req.Token, nodechannel.LeasePrefix) {
		lease, e := nodechannel.DecodeLease(req.Token)
		if e != nil || lease.ID != n.o.ID || lease.Controller != n.o.Controller || lease.Controller != n.managementOrigin() || lease.Fingerprint != n.auth.Pin || lease.Version != n.o.Version ||
			(n.o.ManagementMode != "" && n.o.ManagementMode != lease.Mode) {
			n.local.reject(attempt)
			return errors.New("接入续办资料不匹配或已到期")
		}
		if lease.ExpectedKey != "" || n.auth.Pair.Cert != "" {
			signed, err := x509.ParseCertificateRequest(csr)
			if err != nil || !lease.Recovery || !identity.Matches(lease.ExpectedKey, identity.Hash(string(signed.RawSubjectPublicKeyInfo))) {
				n.local.reject(attempt)
				return errors.New("续办身份与原机公钥不符，保留原证书")
			}
		}
		policy = channelSettings{Mode: lease.Mode, CA: lease.CA}
		if n.o.ManagementCA != "" {
			policy.CA = n.channel.CA
		}
		client, e = n.managementClient(lease.Pair, policy)
		if e != nil {
			n.local.reject(attempt)
			return e
		}
		defer client.CloseIdleConnections()
		path = "activate"
		body = nodechannel.Activation{ID: n.o.ID, Controller: n.o.Controller, Version: n.o.Version, Mode: policy.Mode, Scope: lease.Scope, CSR: csr}
	}
	if e := n.postVia(ctx, client, path, body, &result); e != nil {
		if path == "activate" {
			n.local.diagnose(attempt, nodechannel.Diagnostic(e))
		}
		if errors.Is(e, errRejected) {
			n.local.reject(attempt)
		}
		return e
	}
	if path == "activate" && n.auth.Pair.Cert != "" && !identity.Matches(result.Cert, n.auth.Pair.Cert) {
		n.local.reject(attempt)
		return errors.New("续办不允许更换原机证书")
	}
	auth := n.auth
	auth.Pair.Cert = result.Cert
	cert, e := auth.Pair.TLS()
	if e != nil {
		return e
	}
	if cert.Leaf.Subject.CommonName != n.o.ID {
		return errors.New("节点证书名称不匹配")
	}
	if path == "activate" {
		e = n.db.Update(func(tx *sql.Tx) error {
			if err := persist.Save(tx, channelKey, policy); err != nil {
				return err
			}
			return persist.Save(tx, "identity", auth)
		})
	} else {
		e = persist.Save(n.db, "identity", auth)
	}
	if e != nil {
		return e
	}
	n.channel = policy
	n.auth = auth
	if n.network != nil {
		if err := n.network.setIdentity(n.auth.Pair); err != nil {
			return err
		}
	}
	n.local.registered()
	return n.transport()
}

func (n *Node) update(ctx context.Context, a spec.Assignment, dns *spec.AccessDNS) error {
	if !n.recovery.binding.Held && a.Generation <= n.applied.Generation {
		return errors.New("拒绝旧版本")
	}
	if len(a.AccessGroups) > 0 && !n.negotiated(spec.AccessFeature) {
		return errors.New("控制器未协商入口访问控制")
	}
	if !n.compatibleAdmission(a.Listeners) {
		return errors.New("控制器不支持现有入口限制，请先升级控制器或按原策略停用线路")
	}
	for _, l := range a.Listeners {
		if l.NodeID != n.o.ID {
			return errors.New("收到属于其他节点的监听")
		}
	}
	if e := n.guardIngress(a.Listeners); e != nil {
		return e
	}
	nextAccess, err := prepareEntryAccess(a, dns)
	if err != nil {
		return err
	}
	disk, err := streamAssignment(a, n.auth.Pair.Key, true)
	if err != nil {
		return err
	}
	apply, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := n.driver.ApplyAccess(driver.AuditRevision(n.firewallContext(apply, a), a.Revision), a.Listeners, nextAccess.runtime); err != nil {
		return err
	}
	if e := n.saveWithAccess(disk, dns); e != nil {
		undo, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		return errors.Join(e, n.driver.ApplyAccess(driver.AuditRevision(n.firewallContext(undo, n.applied), n.applied.Revision), n.applied.Listeners, n.access.runtime))
	}
	n.network.finish(a.Host)
	n.access = nextAccess
	n.applied = a
	return nil
}
func (n *Node) exchange(ctx context.Context, send bool, metricError string) (bool, error) {
	if credential, _ := n.local.credential(); n.auth.Pair.Cert == "" || strings.HasPrefix(credential, nodechannel.LeasePrefix) {
		if e := n.register(ctx); e != nil {
			return false, e
		}
	} else if time.Now().After(n.renewAfter) {
		if e := n.register(ctx); e != nil {
			n.renewAfter = time.Now().Add(time.Hour)
			log.Printf("证书续期失败 %v", e)
		}
	}
	n.discoverNetwork(false)
	st := spec.NodeStatus{ID: n.o.ID, Version: n.o.Version, Revision: n.applied.Revision, Drivers: n.networkDrivers(append(n.driver.Capabilities(), spec.RestartFeature)), Error: n.lastError, Interfaces: n.meter.names, RXRate: n.meter.rx, TXRate: n.meter.tx}
	if n.remoteChannelAllowed() && len(st.Drivers) < spec.MaxNodeCapabilities {
		st.Drivers = append(st.Drivers, spec.SecureFeature)
	}
	if !n.o.NoConnectionAudit && len(st.Drivers) < spec.MaxNodeCapabilities {
		st.Drivers = append(st.Drivers, spec.AuditFeature)
		if len(st.Drivers) < spec.MaxNodeCapabilities {
			st.Drivers = append(st.Drivers, spec.AuditWireFeature)
		}
	}
	if slices.Contains(n.features, spec.GOSTWireGuardFeature) {
		st.GOSTWGGrants = n.driver.GOSTWGGrants()
	}
	if slices.Contains(n.features, "limits-v1") {
		st.Limits = n.compatibleLimits(n.driver.LimitReport())
		st.Exits = n.driver.ExitStatus()
	}
	if e := n.driver.Health(); e != nil {
		st.Error = e.Error()
	}
	n.network.finish(n.applied.Host)
	// Meter failures are diagnostic only. They must not reject a valid listener.
	st.MeterError = metricError
	report := spec.Report{Status: st, Operation: n.applied.Operation, Applied: n.applied.Generation, Rejected: n.rejected}
	if n.recovery.binding.Held {
		report.Applied = 0
		report.Operation = ""
		report.Status.Revision = 0
		send = false
	}
	if send {
		var e error
		report.Batch, e = n.batch()
		if e == nil && report.Batch == nil {
			n.backlog, n.meter.business = false, false
		}
		n.batchError = ""
		if e != nil {
			n.batchError = "统计批次读取失败，请检查本地存储"
			log.Printf("%s %v", n.batchError, e)
		}
	}
	if n.batchError != "" {
		report.Status.MeterError = n.batchError
	}
	if slices.Contains(n.features, "observe-v1") {
		n.observeReport(&report)
	}
	n.kernelReport(&report)
	n.maintenanceReport(&report)
	n.managementRelayReport(&report)
	report.Plugin = n.pluginReport(&report.Status)
	n.accountLimitReport(&report)
	n.admissionReport(&report)
	if n.negotiated(spec.AccessFeature) {
		report.AccessDigest = n.access.digest
	}
	n.managedWGReport(&report)
	n.sourceReport(&report)
	n.externalServiceReport(ctx, &report)
	if len(report.Status.Drivers) < spec.MaxNodeCapabilities {
		report.Status.Drivers = append(report.Status.Drivers, spec.CommunicationFeature)
	}
	n.healthReport(&report)
	n.carrierReport(&report)
	n.ixReport(&report)
	if len(report.Status.Drivers) < spec.MaxNodeCapabilities {
		report.Status.Drivers = append(report.Status.Drivers, spec.RouteHealthFeature)
		if n.negotiated(spec.RouteHealthFeature) && st.Error == "" {
			report.Flows = n.driver.FlowReport(n.applied, time.Now())
		}
	}
	n.supportReport(&report)
	n.powerReport(&report, time.Now().UTC())
	n.ingressReport(&report)
	n.queueReport(&report, time.Now())
	n.settingsReport(&report)
	if len(report.Status.Drivers) < spec.MaxNodeCapabilities {
		report.Status.Drivers = append(report.Status.Drivers, n.localPermissions())
	}
	n.communication.urgent = n.quotaUrgent(report.Status.Limits, time.Now())
	var reply spec.Reply
	if err := n.sendReport(ctx, report, &reply); err != nil {
		n.support.add("disconnect")
		n.support.online = false
		return false, err
	}
	if n.recovery.binding.Held && (reply.Target == nil || len(reply.Target.Listeners) == 0) {
		n.local.heartbeat(st.Drivers, true)
		if reply.Target != nil {
			n.rejected = reply.Target.Generation
			n.lastError = "已保护原转发配置，拒绝空配置"
		}
		return false, nil
	}
	n.local.heartbeat(st.Drivers, !reply.Diverged && st.Error == "")
	if reply.Flows != nil && !reply.Diverged && reply.Target == nil && reply.Flows.Generation == n.applied.Generation && slices.Contains(reply.Features, spec.RouteHealthFeature) {
		n.driver.FocusFlows(reply.Flows)
	} else {
		n.driver.FocusFlows(nil)
	}
	if reply.Diverged {
		n.download.close()
		if !n.diverged {
			n.support.add("diverged")
			log.Print("控制器版本与本机分歧，保留当前配置和待确认用量")
			n.observeReply(ctx, spec.Reply{})
			n.healthReply(ctx, spec.Reply{})
			n.carrierReply(ctx, spec.Reply{})
			n.ix.close()
		}
		n.diverged = true
		return false, nil
	}
	n.diverged = false
	if err := n.acceptContinuity(reply, report.Queue); err != nil {
		return false, err
	}
	if n.o.UpdateBridge != "" {
		n.dockerHealth(ctx, reply)
	}
	n.settingsReply(reply)
	n.sourceReply(reply)
	if n.o.Updates && st.Error == "" {
		if e := updater.ReadyWithSource(n.o.Driver.DataDir, n.o.Version, n.o.PackageDir); e != nil {
			return false, e
		}
	}
	n.features = reply.Features
	n.selectSecure(ctx, reply.Secure)
	n.ixReply(ctx, reply)
	n.carrierReply(ctx, reply)
	n.supportReply(reply)
	if err := n.powerReply(ctx, reply, time.Now().UTC()); err != nil {
		return false, err
	}
	n.managementRelayReply(ctx, reply)
	n.auditLink(reply.Audit)
	n.ingressReply(reply)
	if reply.Plugin != nil && reply.Plugin.Command != nil || reply.Maintenance != nil && reply.Maintenance.ID != "" && reply.Maintenance.ID != n.download.id && n.o.UpdateBridge == "" {
		n.communication.quick = true
	}
	if err := n.kernelReply(ctx, reply); err != nil {
		return false, err
	}
	if err := n.managedWGReply(reply); err != nil {
		return false, err
	}
	if err := n.admissionReply(reply); err != nil {
		return false, err
	}
	if err := n.accountLimitReply(reply); err != nil {
		return false, err
	}
	if slices.Contains(reply.Features, "dispatch-v1") && !slices.Equal(reply.BlockedRelays, n.blockedRelays) {
		if e := persist.Save(n.db, "blocked-relays", reply.BlockedRelays); e != nil {
			return false, e
		}
		n.driver.SetBlockedRelays(reply.BlockedRelays)
		n.blockedRelays = reply.BlockedRelays
	}
	if slices.Contains(reply.Features, "dispatch-v1") {
		n.driver.SetNativeTCPDown(reply.NativeTCPDown)
	}
	if slices.Contains(reply.Features, "dispatch-v1") && len(reply.StopNative) > 0 {
		n.driver.StopNativeExits(reply.StopNative)
	}
	n.observeReply(ctx, reply)
	n.healthReply(ctx, reply)
	if e := n.pluginReply(reply.Plugin); e != nil {
		log.Printf("插件任务处理失败 %v", e)
	}
	if reply.Ack != "" && report.Batch != nil && reply.Ack == report.Batch.ID {
		n.backlog = len(report.Batch.Usage) >= batchSize
		if err := n.confirmUsage(reply.Ack, time.Now()); err != nil {
			return false, err
		}
		var pending int
		if n.db.QueryRow("SELECT EXISTS(SELECT 1 FROM pending)").Scan(&pending) == nil {
			n.backlog = n.backlog || pending != 0
			n.meter.business = n.backlog
		}
	}
	if !slices.Equal(n.interfaces, reply.Interfaces) {
		if e := persist.Save(n.db, "interfaces", reply.Interfaces); e != nil {
			return false, e
		}
		n.interfaces = reply.Interfaces
	}
	if a := reply.Target; a != nil {
		if err := n.update(ctx, *a, reply.AccessDNS); err != nil {
			n.support.add("rejected")
			if n.rejected != a.Generation {
				n.communication.quick = true
			}
			n.rejected, n.lastError = a.Generation, err.Error()
			log.Printf("应用版本 %d 失败 %v", a.Revision, err)
			return false, nil
		}
		n.support.add("apply")
		n.rejected, n.lastError = 0, ""
		if receipt := n.communication.receipt; receipt != nil {
			receipt.Applied = time.Now().UnixMilli()
		}
		log.Printf("版本 %d 已生效，共 %d 个监听", a.Revision, len(a.Listeners))
		return true, nil
	}
	if err := n.accessReply(reply.AccessDNS); err != nil {
		return false, err
	}
	return false, n.maintain(ctx, reply)
}
func (n *Node) reportPeriod() time.Duration {
	if slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.Meter && l.Role == "entry" }) {
		return 10 * time.Second
	}
	return 30 * time.Second
}
