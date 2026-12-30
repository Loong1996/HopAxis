//go:build linux || darwin

package openwrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const synthetic = "ExampleSyntheticOnlyABC234"

func fixture(t *testing.T) device {
	t.Helper()
	d := device{base: t.TempDir(), admin: os.Geteuid(), uid: os.Geteuid(), gid: os.Getegid()}
	must(t, os.Chmod(d.base, 0750))
	for _, n := range []string{"node", "events"} {
		must(t, os.Mkdir(filepath.Join(d.base, n), 0700))
	}
	return d
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (d device) call(t *testing.T, ok bool, input string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	err := d.execute(context.Background(), args, strings.NewReader(input), &out)
	if (err == nil) != ok || strings.Contains(fmt.Sprint(err)+out.String(), synthetic) || !ok && out.Len() > 0 {
		t.Fatalf("unexpected result for %s, success=%t, output=%d", args[0], err == nil, out.Len())
	}
	return out.String()
}

func TestRegistrationOnlyOnce(t *testing.T) {
	d := fixture(t)
	if !d.empty() || d.ready() {
		t.Fatal("initial state")
	}
	for _, in := range []string{"", "short", synthetic + " ", synthetic + "\n\n", synthetic + "\x00", synthetic + "\r\n" + synthetic, strings.Repeat("a", 129), "join_" + synthetic} {
		d.call(t, false, in, "enroll")
	}
	d.call(t, false, "", "enroll", synthetic)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			var out bytes.Buffer
			err := d.execute(t.Context(), []string{"enroll"}, strings.NewReader(fmt.Sprint(synthetic, i, "\r\n")), &out)
			if out.Len() != 0 {
				t.Error("secret write returned output")
			}
			if err == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	path := filepath.Join(d.base, tokenName)
	if wins.Load() != 1 || !d.ready() || d.empty() || !safe(path, 0640, d.admin, d.gid) {
		t.Fatal("registration race")
	}
	before, err := os.ReadFile(path)
	must(t, err)
	d.call(t, false, synthetic, "enroll")
	after, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(before, after) || !bytes.HasPrefix(after, []byte(synthetic)) {
		t.Fatal("overwrote first registration")
	}
	must(t, os.Chmod(path, 0644))
	d.call(t, false, "", "check")
	must(t, os.Remove(path))
	for _, file := range []string{"node.db", "node.db-wal", ".identity"} {
		path := filepath.Join(d.data(), file)
		must(t, os.WriteFile(path, nil, 0600))
		d.call(t, false, synthetic, "enroll")
		must(t, os.Remove(path))
	}
	must(t, os.Symlink("missing", path))
	d.call(t, false, synthetic, "enroll")
	d.call(t, false, "", "check")
	must(t, os.Remove(path))
	must(t, os.Remove(d.data()))
	must(t, os.Symlink(t.TempDir(), d.data()))
	d.call(t, false, synthetic, "enroll")
	must(t, os.Chmod(d.base, 0770))
	d.call(t, false, "", "status", "false", "false", "", "")
}

func TestNoUntrustedOutput(t *testing.T) {
	d := fixture(t)
	d.node.Heartbeat = func(string, string, string) string { return synthetic }
	if !strings.Contains(d.call(t, true, "", "status", "true", "false", "a", strings.Repeat("a", 64)), "unknown") {
		t.Fatal("unexpected phase")
	}
	d.node.Start = func(_ context.Context, flags []string) error {
		if strings.Contains(strings.Join(flags, " "), synthetic) {
			t.Error("credential in flags")
		}
		log.Println(synthetic)
		log.Println("管理连接异常", synthetic, "https://redact.invalid:1234")
		log.Println("管理连接异常", synthetic)
		return errors.New(synthetic)
	}
	d.call(t, true, synthetic, "enroll")
	d.call(t, false, "", "run", "https://control.invalid:1234", "a", strings.Repeat("b", 64))
	data, err := os.ReadFile(filepath.Join(d.base, "events", time.Now().UTC().Format(time.DateOnly)+".log"))
	must(t, err)
	s := string(data)
	if strings.Contains(s, synthetic) || strings.Contains(s, "redact.invalid") || strings.Count(s, "connection") != 1 || !strings.Contains(s, "failed") {
		t.Fatal("redaction or throttling")
	}
}

func TestArchiveCalendarAndConfirmation(t *testing.T) {
	d := fixture(t)
	now := time.Date(2026, 1, 1, 0, 1, 2, 0, time.FixedZone("+08", 28800))
	must(t, d.appendEvent(now, "online"))
	if !strings.Contains(d.call(t, true, "", "days"), "2025-12-31") {
		t.Fatal("UTC boundary")
	}
	for i := 1; i <= 9; i++ {
		must(t, d.appendEvent(now.AddDate(0, 0, i), "offline"))
	}
	var list struct{ Days []string }
	must(t, json.Unmarshal([]byte(d.call(t, true, "", "days")), &list))
	if len(list.Days) != 7 || list.Days[0] != "2026-01-09" || list.Days[6] != "2026-01-03" {
		t.Fatal(list.Days)
	}
	if d.appendEvent(now, "online") == nil || d.appendEvent(time.Unix(0, 0), "online") == nil || d.appendEvent(now.AddDate(0, 0, 10), synthetic) == nil {
		t.Fatal("bad clock or event")
	}
	for _, bad := range []string{"../node/node.db", "2026-02-30", "2026-01-03.log", "2026-1-3", "2026-01-03/..", "", "2026-01-02"} {
		d.call(t, false, fmt.Sprintf("{\"day\":%q}", bad), "read")
	}
	day := list.Days[0]
	read := func() string {
		result := d.call(t, true, fmt.Sprintf("{\"day\":%q}", day), "read")
		var response struct{ Revision string }
		must(t, json.Unmarshal([]byte(result), &response))
		if len(response.Revision) != 64 {
			t.Fatal("missing revision")
		}
		return response.Revision
	}
	request := func(confirm, revision string) string {
		raw, err := json.Marshal(map[string]string{"day": day, "revision": revision, "confirm": confirm})
		must(t, err)
		return string(raw)
	}
	revision := read()
	for _, bad := range []string{"", "确认", "清除 2026-01-04", day} {
		d.call(t, false, request(bad, revision), "clear")
	}
	must(t, d.appendEvent(now.AddDate(0, 0, 9), "online"))
	d.call(t, false, request("清除 "+day, revision), "clear")
	d.call(t, true, request("清除 "+day, read()), "clear")
	if days := d.call(t, true, "", "days"); strings.Contains(days, day) || !strings.Contains(days, list.Days[1]) {
		t.Fatal("wrong day removed")
	}
}

func TestArchiveLimitsAndFiles(t *testing.T) {
	d := fixture(t)
	now := time.Date(2026, 5, 12, 4, 5, 6, 0, time.UTC)
	dir := filepath.Join(d.base, "events")
	path := filepath.Join(dir, "2026-05-12.log")
	req := "{\"day\":\"2026-05-12\"}"
	other := filepath.Join(d.base, "outside")
	must(t, os.WriteFile(other, []byte(synthetic), 0600))
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		must(t, link(other, path))
		d.call(t, false, req, "read")
		d.call(t, false, req, "clear")
		if d.appendEvent(now.AddDate(0, 1, 0), "online") == nil {
			t.Fatal("followed link")
		}
		must(t, os.Remove(path))
	}
	b, err := os.ReadFile(other)
	must(t, err)
	if string(b) != synthetic {
		t.Fatal("external file modified")
	}
	must(t, os.WriteFile(path, []byte("01:02:03 "+synthetic+"\n25:00:01 online\n02:03:04 pending\n"), 0600))
	r := d.call(t, true, req, "read")
	if !strings.Contains(r, "pending") || !strings.Contains(r, "\"omitted\":true") || strings.Contains(r, "25:00") {
		t.Fatal("read filter")
	}
	must(t, os.Truncate(path, maxBytes-lineBudget))
	for range 3 {
		must(t, d.appendEvent(now, "online"))
	}
	if !strings.Contains(d.call(t, true, req, "read"), "\"full\":true") {
		t.Fatal("limit missing")
	}
	st, err := os.Stat(path)
	must(t, err)
	if st.Size() > maxBytes {
		t.Fatal("day overflow")
	}
	must(t, os.Truncate(path, maxBytes+1))
	d.call(t, false, req, "read")
	must(t, os.Chmod(path, 0644))
	d.call(t, false, "", "days")
	must(t, os.Rename(dir, dir+".saved"))
	must(t, os.Symlink(dir+".saved", dir))
	d.call(t, false, "", "days")
}
