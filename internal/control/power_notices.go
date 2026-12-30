package control

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Ordinary digests may abbreviate an alert storm. A power-off precondition
// instead requires a complete warning accepted by a currently enabled
// channel. Keep the existing ordinary and daily cursors for the next batch.
func powerNoticeBatch(next map[string]string, prev noticeState) *noticeBatch {
	var pending []string
	for key, text := range next {
		if strings.HasPrefix(key, "power/") && (prev.Open[key] != text || prev.PowerSent[key] == 0) {
			pending = append(pending, key)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	slices.Sort(pending)
	b := &noticeBatch{Day: prev.Day, Open: maps.Clone(prev.Open)}
	if b.Open == nil {
		b.Open = map[string]string{}
	}
	for _, key := range pending {
		line := "告警 · " + next[key]
		if len(b.PowerKeys) >= 18 || utf8.RuneCountInString(b.Message)+1+utf8.RuneCountInString(line) > 1800 {
			break
		}
		if b.Message != "" {
			b.Message += "\n"
		}
		b.Message += line
		b.PowerKeys = append(b.PowerKeys, key)
		b.Open[key] = next[key]
	}
	if len(b.PowerKeys) == 0 {
		return nil
	}
	return b
}

func (s *noticeState) acceptPower(batch *noticeBatch, at time.Time) {
	for k := range s.PowerSent {
		if batch.Open[k] == "" || batch.Open[k] != s.Open[k] {
			delete(s.PowerSent, k)
		}
	}
	for _, key := range batch.PowerKeys {
		if batch.Open[key] == "" || !strings.HasPrefix(key, "power/") {
			continue
		}
		if s.PowerSent == nil {
			s.PowerSent = map[string]int64{}
		}
		// Round up a sub-second gateway acknowledgement. The advertised
		// warning period must never be shortened by timestamp truncation.
		s.PowerSent[key] = at.Add(time.Second - time.Nanosecond).Unix()
	}
}

func hasPowerChannel(c noticeSettings) bool {
	return c.Enabled && slices.ContainsFunc(c.Channels, func(ch noticeChannel) bool {
		return ch.Enabled && ch.Destination.Validate() == nil
	})
}

func powerWarnedAt(db persist.DB, c noticeSettings, node string, p *powerPolicy) (int64, error) {
	cursor, err := loadNoticeLedger(db, c)
	if err != nil {
		return 0, err
	}
	key := "power/" + node
	text := powerWarningMessage(node, p)
	var earliest int64
	for _, ch := range c.Channels {
		rec := cursor[ch.Destination.Kind]
		when := rec.PowerSent[key]
		if ch.Enabled && ch.Destination.Validate() == nil && rec.Open[key] == text && when >= p.Since && when > 0 && (earliest == 0 || when < earliest) {
			earliest = when
		}
	}
	return earliest, nil
}
