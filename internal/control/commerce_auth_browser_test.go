package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// http:// and third-party destinations are blocked by browser routing. The
// test inbox is a process pipe. It is not a controller endpoint or log file.
func TestCommerceAccessBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_COMMERCE_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("HOPAXIS_TEST_COMMERCE_UI=webkit|chromium")
	}
	h := accessFixture(t)
	root, e := filepath.Abs("../../bin/next-release/commerce")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	inbox, out, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer inbox.Close()
	defer out.Close()
	params, _ := json.Marshal([]string{engine, strings.TrimSuffix(h.guest.base, "/api/v2"), h.admin.cookie.Value, root})
	ctx, cancel := context.WithTimeout(t.Context(), 105*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "../commerce/testdata/access.py")
	cmd.Stdin = bytes.NewReader(params)
	cmd.ExtraFiles = []*os.File{inbox}
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case e := <-done:
			if e != nil {
				t.Fatalf("%v\n%s", e, log.String())
			}
			t.Log(log.String())
			return
		case msg := <-h.delivered:
			if msg.channel != "email" || msg.to != "alice@example.test" {
				t.Fatal("wrong test recipient")
			}
			if _, e = fmt.Fprintln(out, msg.code); e != nil {
				t.Fatal(e)
			}
		}
	}
}
