package evidence

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func serveTestArchive(t *testing.T, dir string) (string, func()) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	check(t, e)
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, dir) }()
	wait := func() {
		stop()
		select {
		case e := <-done:
			check(t, e)
		case <-time.After(8 * time.Second):
			t.Fatal("archive daemon did not drain")
		}
	}
	return "https://" + l.Addr().String(), wait
}

func TestArchiveDaemon(t *testing.T) {
	dir := t.TempDir()
	server, client := filepath.Join(dir, "archive"), filepath.Join(dir, "controller")
	check(t, InitializeServer(server, client, "127.0.0.1"))
	if e := InitializeServer(server, client, "127.0.0.1"); e == nil {
		t.Fatal("overwrote initialized credentials")
	}
	if _, e := os.Stat(filepath.Join(client, "archive.key")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("archive key shipped to controller")
	}
	endpoint, stop := serveTestArchive(t, server)
	a, e := OpenRemote(endpoint, client)
	check(t, e)
	at := time.Now().UnixMilli()
	q := Filter{From: at - 1000, Until: at + 10000, Service: "bench-service-0001", Account: "customer"}
	var cursor int64
	if e = a.LoadCursor("events/snapshot", &cursor); !errors.Is(e, sql.ErrNoRows) {
		t.Fatalf("unexpected missing cursor response: %v", e)
	}
	if e = a.LoadCursor("key-id", &cursor); e == nil {
		t.Fatal("remote key read accepted")
	}
	check(t, a.Bindings("scope", 5, at, []Path{{Entry: "entry", Account: "user", Target: "192.0.2.9:2091"}}))
	check(t, a.LoadCursor("revision/scope", &cursor))
	if cursor != 5 {
		t.Fatal(cursor)
	}
	check(t, a.Cursor("events/snapshot", 23, []Row{{Kind: "change", At: at, Actor: "admin"}}))
	check(t, a.LoadCursor("events/snapshot", &cursor))
	if cursor != 23 {
		t.Fatal(cursor)
	}
	events := observations(256, at)
	for range 2 {
		check(t, a.Append("node/id", []byte("original"), events))
	}
	if !errors.Is(a.Append("node/id", []byte("wrong"), events), errConflict) {
		t.Fatal("conflicting remote receipt")
	}
	records, e := a.Search(q, 5001)
	check(t, e)
	if len(records) != 256 || *records[250].Event != *events[5].Event {
		t.Fatal("remote query mismatch")
	}
	ids := []int64{records[0].Seq, records[1].Seq}
	check(t, a.Hold(ids, "investigation", false))
	if e = a.Purge(); !errors.Is(e, errHeld) {
		t.Fatal("remote held rows not protected", e)
	}
	s, e := a.Summary()
	check(t, e)
	if s.Total != 258 || s.Held != 2 || s.FileBytes == 0 || s.Bytes == 0 {
		t.Fatal(s)
	}
	check(t, a.Close())
	stop()

	// A restart preserves all records and their protection.
	endpoint, stop = serveTestArchive(t, server)
	defer stop()
	a, e = OpenRemote(endpoint, client)
	check(t, e)
	defer a.Close()
	_, e = a.Prune(at + 500)
	check(t, e)
	records, e = a.Search(q, 10)
	check(t, e)
	if len(records) != 2 || records[0].Held != "investigation" {
		t.Fatal("protected remote records not preserved")
	}
	check(t, a.Hold(ids, "investigation", true))
	check(t, a.Purge())
	check(t, a.LoadCursor("events/snapshot", &cursor))
	if cursor != 23 {
		t.Fatal("purge rewound projection cursor")
	}
	s, e = a.Summary()
	check(t, e)
	if s.Total != 0 || s.Held != 0 {
		t.Fatal("reset failed", s)
	}
}

func TestArchiveDaemonTrustBoundary(t *testing.T) {
	dir := t.TempDir()
	server, client, untrusted := filepath.Join(dir, "archive"), filepath.Join(dir, "controller"), filepath.Join(dir, "untrusted")
	check(t, InitializeServer(server, client, "127.0.0.1"))
	check(t, InitializeServer(filepath.Join(dir, "neighbor"), untrusted, "127.0.0.1"))
	endpoint, stop := serveTestArchive(t, server)
	defer stop()
	for _, addr := range []string{endpoint + "/", endpoint + "?id=1", "http://127.0.0.1:1234", "https://admin:pw@localhost"} {
		if _, e := OpenRemote(addr, client); e == nil {
			t.Fatal("unexpected endpoint accepted")
		}
	}
	if _, e := OpenRemote(endpoint, untrusted); e == nil {
		t.Fatal("mismatched trust root")
	}
	otherCert, _, e := credentials(untrusted, "client")
	check(t, e)
	_, roots, e := credentials(client, "client")
	check(t, e)
	for _, certs := range [][]tls.Certificate{nil, {otherCert}} {
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: certs, MinVersion: tls.VersionTLS13}}
		cl := http.Client{Transport: tr, Timeout: 3 * time.Second}
		res, e := cl.Get(endpoint + servicePath + "summary")
		if e == nil {
			res.Body.Close()
			t.Fatal("remote endpoint accepted an unauthenticated TLS handshake")
		}
		tr.CloseIdleConnections()
	}
	check(t, os.Chmod(filepath.Join(client, "client.key"), 0644))
	if _, e := OpenRemote(endpoint, client); e == nil {
		t.Fatal("readable client secret accepted")
	}
}
