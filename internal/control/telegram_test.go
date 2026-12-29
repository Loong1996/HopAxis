package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const testTelegramSecret = "test_private_webhook_key_32_bytes_test"
const testTelegramPath = "POST /telegram/webhook"

func telegramSetup(t *testing.T, s *Server) webClient {
	t.Helper()
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte(testTelegramSecret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", file)
	t.Setenv("HOPAXIS_TELEGRAM_ADMIN_ID", "5000000001")
	return testConsole(t, s)
}
func telegramAuthorize(r *http.Request) { r.Header.Set(telegramHeader, testTelegramSecret) }
func telegramFixture(id int, cmd string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":101,"date":%d,"from":{"id":5000000001,"is_bot":false,"first_name":"private-name"},"chat":{"id":5000000001,"type":"private","username":"secret-user"},"text":%q,"entities":[{"type":"bot_command","offset":0,"length":%d}]}}`, id, time.Now().Unix(), cmd, len(cmd))
}
func TestTelegramCommandHook(t *testing.T) {
	s, _ := fixture(t)
	t.Setenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE", "")
	t.Setenv("HOPAXIS_TELEGRAM_ADMIN_ID", "")
	request := telegramFixture(1, "/status")
	testConsole(t, s).call(t, testTelegramPath, request, 404, telegramAuthorize)
	api := telegramSetup(t, s)
	api.call(t, testTelegramPath, request, 403)
	api.call(t, testTelegramPath, request, 403, func(r *http.Request) { r.Header.Add(telegramHeader, "wrong") })
	api.call(t, testTelegramPath, request, 403, telegramAuthorize, func(r *http.Request) { r.Header.Add(telegramHeader, testTelegramSecret) })
	api.call(t, testTelegramPath, request, 403, telegramAuthorize, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.invalid") })
	api.call(t, testTelegramPath, request, 415, telegramAuthorize, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	api.call(t, testTelegramPath+"?token=no", request, 403, telegramAuthorize)
	peer := join(t, s, "a")
	u := spec.Usage{Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", ServiceID: "private-svc", ListenerID: "private-listener", Role: "entry", RX: 2048, TX: 1024, Incomplete: true}
	if _, err := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Error: "private-error"}, Batch: &spec.Batch{ID: "test-telegram-traffic", Usage: []spec.Usage{u}}}); err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, boardStateKey, boardMonitor{At: time.Now().UTC(), Open: map[string]string{"offline/ix": "private alert", "probe/10.1.0.1": "private address"}}); err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		id        int
		cmd, part string
	}{{3, "/status", "在线 1 个"}, {1, "/traffic", "2.00 KiB"}, {2, "/alerts", "尚有 2 条告警"}} {
		b, _ := api.call(t, testTelegramPath, telegramFixture(sample.id, sample.cmd), 200, telegramAuthorize)
		var reply struct {
			Method    string
			Chat      int64 `json:"chat_id"`
			Protected bool  `json:"protect_content"`
			Text      string
		}
		if err := json.Unmarshal(b, &reply); err != nil || reply.Method != "sendMessage" || !reply.Protected || reply.Chat != 5000000001 || !strings.Contains(reply.Text, sample.part) {
			t.Fatalf("invalid response %q %v", b, err)
		}
		for _, secret := range []string{testTelegramSecret, "private", "10.1.0.", "secret-user", s.Fingerprint(), "testing-credential-2026"} {
			if strings.Contains(string(b), secret) {
				t.Fatal("private material in reply")
			}
		}
		if sample.id == 1 && !strings.Contains(reply.Text, "缺失") {
			t.Fatal("missing data quality flag")
		}
	}
	// A fresh handler must preserve receipts even for a different command.
	other := testConsole(t, s)
	other.call(t, testTelegramPath, telegramFixture(2, "/status"), 204, telegramAuthorize)
	for i := 4; i <= 6; i++ {
		other.call(t, testTelegramPath, telegramFixture(i, "/alerts"), 200, telegramAuthorize)
	}
	other.call(t, testTelegramPath, telegramFixture(7, "/traffic"), 204, telegramAuthorize)
	cur, e := current(s.db)
	if e != nil || cur.Revision != 1 || len(cur.Catalog.Services) != 0 {
		t.Fatal("control state changed")
	}
}

func TestTelegramRefusesRelayedOrUntrustedInput(t *testing.T) {
	s, _ := fixture(t)
	api := telegramSetup(t, s)
	b := telegramFixture(12, "/status")
	denied := []string{
		strings.Replace(b, "private\"", "supergroup\"", 1),
		strings.Replace(b, `"is_bot":false`, `"is_bot":true`, 1),
		strings.Replace(b, `"from":{"id":5000000001`, `"from":{"id":8`, 1),
		strings.Replace(b, `"chat":{"id":5000000001`, `"chat":{"id":8`, 1),
		strings.Replace(b, `"message":`, `"edited_message":`, 1),
		strings.Replace(b, `"date":`, `"date":-`, 1),
		strings.Replace(b, `"message_id"`, `"forward_origin":{},"message_id"`, 1),
		strings.Replace(b, `"message_id"`, `"forward_date":123,"message_id"`, 1),
		strings.Replace(b, `"message_id"`, `"via_bot":{},"message_id"`, 1),
		strings.Replace(b, `"message_id"`, `"sender_chat":{},"message_id"`, 1),
		telegramFixture(0, "/traffic"), telegramFixture(12, "/traffic 127.0.0.1"), telegramFixture(12, "/status\n/alerts"),
		telegramFixture(12, "/status@somebot"), telegramFixture(12, "/restart"), b + " {}",
		strings.Replace(b, "private-name", strings.Repeat("y", 17000), 1),
	}
	for i, body := range denied {
		if i%8 == 0 {
			api = testConsole(t, s)
		}
		response, _ := api.call(t, testTelegramPath, body, 204, telegramAuthorize)
		if len(response) != 0 {
			t.Fatal("replied to untrusted input", i)
		}
	}
	var receipts []telegramReceipt
	if err := persist.Load(s.db, telegramCursorKey, &receipts); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("unauthorized state change", err)
	}
	for _, id := range []string{"-123", "0", "123,456", "abc", "5000000001 "} {
		t.Setenv("HOPAXIS_TELEGRAM_ADMIN_ID", id)
		testConsole(t, s).call(t, testTelegramPath, b, 404, telegramAuthorize)
	}
	t.Setenv("HOPAXIS_TELEGRAM_ADMIN_ID", "5000000001")
	for _, secret := range []string{"weak", strings.Repeat("a", 257), "1234:ABCbot12345678901234567890123456789"} {
		if err := os.WriteFile(os.Getenv("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE"), []byte(secret), 0600); err != nil {
			t.Fatal(err)
		}
		testConsole(t, s).call(t, testTelegramPath, b, 404, telegramAuthorize)
	}
}

func TestTelegramConcurrentDeduplicationAndExpiry(t *testing.T) {
	s, _ := fixture(t)
	now := time.Now().UTC()
	var won atomic.Uint64
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			ok, e := s.telegramClaim(t.Context(), 101, now)
			if e != nil {
				t.Error(e)
			}
			if ok {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatal("concurrent duplicate", won.Load())
	}
	for i := 1; i <= 6; i++ {
		ok, e := s.telegramClaim(t.Context(), int64(i), now)
		if e != nil || ok != (i < 6) {
			t.Fatal(i, ok, e)
		}
	}
	if ok, err := s.telegramClaim(t.Context(), 100, now.Add(61*time.Second)); err != nil || !ok {
		t.Fatal("rate window", err)
	}
	if ok, err := s.telegramClaim(t.Context(), 101, now.Add(61*time.Second)); err != nil || ok {
		t.Fatal("replay", err)
	}
	if ok, err := s.telegramClaim(t.Context(), 101, now.Add(8*24*time.Hour)); err != nil || !ok {
		t.Fatal("idle reset", err)
	}
	if text, e := s.telegramSummary(t.Context(), "/alerts"); e != nil || !strings.Contains(text, "暂无近期") {
		t.Fatal("old or missing alerts treated as healthy", text, e)
	}
	held, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if ok, e := s.telegramClaim(ctx, 9, now); ok || !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("admission timeout not honored", ok, e)
	}
	if _, e := s.telegramSummary(ctx, "/status"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("query timeout not honored", e)
	}
}
