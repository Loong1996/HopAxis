package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPowerWarningDeliveryBound(t *testing.T) {
	s, _ := fixture(t)
	s.stop()
	s.workers.Wait()
	cfg := noticeSettings{Enabled: true, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook", Secret: "https://not-sent.example.test/"}}}}
	if !hasPowerChannel(cfg) || hasPowerChannel(noticeSettings{Enabled: true}) {
		t.Fatal("missing channel check")
	}
	now := time.Now().UTC().Truncate(time.Second)
	critical := map[string]*powerPolicy{}
	next := map[string]string{}
	for i := range 61 {
		id := fmt.Sprintf("test-%03d", i)
		p := &powerPolicy{powerRule: powerRule{Since: now.Unix() - 1, Delay: 120}}
		critical[id] = p
		next["power/"+id] = powerWarningMessage(id, p)
		next["test/"+id] = "ordinary alert " + strings.Repeat("x", 45)
	}
	fail := true
	var sent []string
	send := func(_ context.Context, _ notify.Target, msg string) error {
		if fail {
			return errors.New("local rejection")
		}
		if utf8.RuneCountInString(msg) > 1900 {
			t.Error("warning exceeded transport limit")
		}
		sent = append(sent, msg)
		return nil
	}
	tick := func(start time.Time) error {
		return s.deliverNotices(t.Context(), cfg, spec.State{}, start, next, send)
	}
	if err := tick(now); err != nil {
		t.Fatal(err)
	}
	cursor, err := loadNoticeLedger(s.db, cfg)
	if err != nil || cursor["webhook"].Pending == nil || cursor["webhook"].Error != "local rejection" {
		t.Fatal("expected a recorded delivery failure", err)
	}
	if at, err := powerWarnedAt(s.db, cfg, "test-000", critical["test-000"]); err != nil || at != 0 {
		t.Fatal("counted rejected message", at, err)
	}
	// One operation is canceled during backoff. The retry must reflect that.
	delete(next, "power/test-000")
	fail = false
	for i := range 7 {
		if err := tick(now.Add(time.Duration(300+i*30) * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	delivered := strings.Join(sent, "\n")
	for id, p := range critical {
		at, err := powerWarnedAt(s.db, cfg, id, p)
		if err != nil {
			t.Fatal(err)
		}
		n := strings.Count(delivered, powerWarningMessage(id, p))
		if id == "test-000" {
			if at != 0 || n != 0 {
				t.Fatal("canceled warning was retried")
			}
		} else if at <= p.Since || n != 1 {
			t.Fatalf("%s gateway timestamp %d, delivered %d", id, at, n)
		}
	}
	t.Logf("61 simultaneous warnings, 1 rejected batch, 1 cancellation, 60 distinct acknowledgements in %d local messages including other alerts", len(sent))
}
