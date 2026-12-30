package control

import (
	"bufio"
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

func TestCommercePaymentBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_COMMERCE_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("HOPAXIS_TEST_COMMERCE_UI=webkit|chromium")
	}
	f := newDirectSite(t, true)
	f.offer(t, "active", 1)
	root, e := filepath.Abs("../../bin/next-release/commerce")
	settlementCheck(t, e)
	settlementCheck(t, os.MkdirAll(root, 0700))
	read, write, e := os.Pipe()
	settlementCheck(t, e)
	defer read.Close()
	defer write.Close()
	event, ack, e := os.Pipe()
	settlementCheck(t, e)
	defer event.Close()
	defer ack.Close()
	payload, _ := json.Marshal([]string{engine, strings.TrimSuffix(f.admin.base, "/api/v2"), f.admin.cookie.Value, f.alice.cookie.Value, f.plan, root})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "../commerce/testdata/payments.py")
	cmd.Stdin = bytes.NewReader(payload)
	cmd.ExtraFiles = []*os.File{write, event}
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	settlementCheck(t, cmd.Start())
	write.Close()
	event.Close()
	scanner := bufio.NewScanner(read)
	events := 0
	for scanner.Scan() {
		id := scanner.Text()
		if !strings.HasPrefix(id, "HA") || events != 0 {
			t.Fatal("unexpected payment signal")
		}
		price := f.metadata(t, id).Price
		if price.Total != 110 || price.Fee != 10 {
			t.Fatal("price not locked by admin settings")
		}
		for range 2 {
			f.approve(t, id, "browser-transaction", 110)
		}
		f.finish(t)
		if f.metadata(t, id).Delivery != "completed" {
			t.Fatal("not active")
		}
		if _, e = fmt.Fprintln(ack, "ack"); e != nil {
			t.Fatal(e)
		}
		events++
	}
	if e = cmd.Wait(); e != nil {
		t.Fatalf("%v\n%s", e, log.String())
	}
	if events != 1 {
		t.Fatal("missing browser checkout")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	t.Log(log.String())
}
