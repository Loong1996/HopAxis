package control

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Two real executors with independent journals, one temporary TLS control
// plane and no Internet dependencies. Never configure public exit sampling.
func TestAccountNodesLoopback(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	t.Setenv("HOPAXIS_WG_FILE", "")
	s, e := Open(Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Version: "dev"})
	settlementCheck(t, e)
	defer s.Close()
	server := httptest.NewUnstartedServer(s.Handler())
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	defer server.Close()
	defer s.CloseManagementEvents()
	listen := func() net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		settlementCheck(t, e)
		t.Cleanup(func() { l.Close() })
		return l
	}
	echo := listen()
	go func() {
		for {
			conn, e := echo.Accept()
			if e != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	c := spec.Catalog{Destinations: []spec.Destination{{ID: "dest", Name: "echo", Target: echo.Addr().String()}}}
	entries := []net.Listener{listen(), listen()}
	for i, id := range []string{"edge-a", "edge-b"} {
		c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: "127.0.0.1", Bind: "127.0.0.1", Pool: strconv.Itoa(entries[i].Addr().(*net.TCPAddr).Port)})
		c.Templates = append(c.Templates, spec.Template{ID: "tpl-" + id, Name: id, Driver: "native", Meter: true, Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: id}}})
	}
	submit(t, s, c, 0)
	for _, n := range c.Nodes {
		reg, e := s.registration(n.ID, false)
		settlementCheck(t, e)
		opt := node.Options{ID: n.ID, Controller: server.URL, Fingerprint: s.Fingerprint(), TokenFile: filepath.Join(t.TempDir(), "token"), Version: "dev", Driver: driver.Options{DataDir: t.TempDir()}}
		settlementCheck(t, os.WriteFile(opt.TokenFile, []byte(reg["token"].(string)), 0600))
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- node.Run(ctx, opt) }()
		defer func() {
			cancel()
			if e := <-done; e != nil {
				t.Error(e)
			}
		}()
	}
	accessAwait(t, "both policy capable nodes", func() bool {
		st, e := s.state("", true)
		return e == nil && len(st.Nodes) == 2 && !slices.ContainsFunc(st.Nodes, func(n spec.NodeStatus) bool {
			return !n.Online || !slices.Contains(n.Drivers, spec.AccountPolicyFeature)
		})
	})
	var uid string
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		var e error
		uid, e = commerceCreate(tx, "two@test.example", []byte("x"), "")
		return e
	}))
	r := policyRule(uid)
	r.MaxConnections = 1
	r.MaxIPs = 1
	r.ActiveBytes = 1024
	r.MaxRules = 2
	r.MaxPorts = 2
	r, e = s.updateAccountLimit(r)
	settlementCheck(t, e)
	streams := []net.Conn{}
	exchange := func(c net.Conn, payload []byte) bool {
		c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, e := c.Write(payload); e != nil {
			return false
		}
		got := make([]byte, len(payload))
		_, e := io.ReadFull(c, got)
		return e == nil && bytes.Equal(got, payload)
	}
	for i, tpl := range c.Templates {
		entries[i].Close()
		s.mu.Lock()
		e = s.db.Update(func(tx *sql.Tx) error {
			p := commercePlan{Name: tpl.Name, Template: tpl.ID, Destination: "dest", Days: 1, Public: true, Limits: spec.ServiceLimits{ProductRate: spec.ProductRate{RateMode: "entry", TriggerMbps: 2, LimitMbps: 1, TriggerSeconds: 1, ReleaseSeconds: 1, CooldownSeconds: 60}}}
			value, e := commerceOffer(tx, p)
			if e != nil {
				return e
			}
			_, e = commercePurchaseTx(tx, uid, commercePurchase{Plan: value.(commercePlan).ID, Key: identity.Random(), Version: "0"}, "purchase")
			return e
		})
		s.mu.Unlock()
		settlementCheck(t, e)
		accessAwait(t, "confirmed order "+tpl.Name, func() bool {
			d, e := active(s.db)
			return e == nil && d.Job.ID == "" && s.commerceReconcile() == nil
		})
		tcp, e := net.DialTimeout("tcp4", entries[i].Addr().String(), time.Second)
		settlementCheck(t, e)
		defer tcp.Close()
		streams = append(streams, tcp)
		if !exchange(tcp, bytes.Repeat([]byte{0x41}, 512<<10)) {
			t.Fatal("could not deliver product payload")
		}
		extra, e := net.DialTimeout("tcp4", entries[i].Addr().String(), time.Second)
		settlementCheck(t, e)
		if exchange(extra, []byte("over")) {
			t.Fatal("account connection cap ignored")
		}
		extra.Close()
	}
	accessAwait(t, "two active product caps", func() bool {
		st, e := s.state("", true)
		if e != nil {
			return false
		}
		for _, n := range st.Nodes {
			if n.Limits == nil || len(n.Limits.Entries) != 1 || n.Limits.Entries[0].ProductBPS != 125000 {
				return false
			}
		}
		return true
	})
	r.Expires = time.Now().Add(8 * time.Second).Unix()
	r, e = s.updateAccountLimit(r)
	settlementCheck(t, e)
	accessAwait(t, "two matching deadline receipts", func() bool {
		rows, e := s.accountLimitView(nil, true)
		if e != nil {
			return false
		}
		row := rows.([]accountLimitSummary)[0]
		return row.Confirmed == 2 && len(row.Sessions) == 2 && row.Sessions[0].IPs == 1 && row.Sessions[1].IPs == 1
	})
	if time.Now().Unix() >= r.Expires {
		t.Fatal("deadline already passed before disconnection")
	}
	s.CloseManagementEvents()
	server.Close()
	for _, tcp := range streams {
		if !exchange(tcp, []byte("before")) {
			t.Fatal("premature pause")
		}
	}
	time.Sleep(time.Until(time.Unix(r.Expires, 0).Add(1200 * time.Millisecond)))
	for _, tcp := range streams {
		if exchange(tcp, []byte("after")) {
			t.Fatal("deadline ignored while disconnected")
		}
	}
}
