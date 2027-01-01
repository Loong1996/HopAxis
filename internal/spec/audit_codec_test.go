package spec

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func auditFixture() AuditUpload {
	u := AuditUpload{Batch: rand.Text(), Stream: rand.Text(), First: 42, Causes: map[string]uint64{"clock": 1}, OldestMS: 1741000032000, Sent: 65, LocalBytes: 1024, LocalCount: 12, Lost: 1, Queued: 3, Mode: "tcp"}
	for i := 0; i < 128; i++ {
		start := int64(1741000032000 + i)
		e := ConnectionEvent{Session: rand.Text(), Phase: "open", Start: start, At: start, Listener: "forward-v2-default", Revision: 7, Protocol: "tcp", Peer: "192.0.2.1:" + strconv.Itoa(40000+i), Local: "198.51.100.2:20000", Outbound: "[2001:db8::1]:" + strconv.Itoa(44000+i), Remote: "[2001:db8::3]:32000", Branch: "线路甲"}
		u.Events = append(u.Events, e)
		e.Phase = "closed"
		e.Last = e.Start + 3
		e.At = e.Start + 4
		e.Up = 1024
		e.Down = 1024
		u.Events = append(u.Events, e)
	}
	return u
}

func TestAuditUploadBinary(t *testing.T) {
	for _, u := range []AuditUpload{
		{}, {Mode: "mtls", Local: true, Fault: true, First: math.MaxUint64, Queued: 12},
		{Events: []ConnectionEvent{{Up: math.MaxUint64, Down: math.MaxUint64, Declared: "[2001:db8::2]:82", Revision: math.MaxInt64, At: math.MaxInt64, Start: math.MaxInt64, Last: math.MaxInt64}}},
		auditFixture(),
	} {
		packet, e := EncodeAuditUpload(u)
		if e != nil {
			t.Fatal(e)
		}
		v, e := DecodeAuditUpload(packet)
		if e != nil || !reflect.DeepEqual(u, v) {
			t.Fatalf("bad round trip for %d events: %v", len(u.Events), e)
		}
		if len(v.Events) == 256 {
			raw, _ := json.Marshal(u)
			t.Logf("wire %d / json %d = %.2f%%", len(packet), len(raw), 100*float64(len(packet))/float64(len(raw)))
			if 10*len(packet) > 3*len(raw) {
				t.Fatal("redundant fields not compacted")
			}
		}
	}
}

func auditPacket(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("HAX2")
	w := zlib.NewWriter(&buf)
	_, e := w.Write(b)
	if e != nil {
		t.Fatal(e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func TestAuditUploadRejectMalformed(t *testing.T) {
	frame, e := EncodeAuditUpload(auditFixture())
	if e != nil {
		t.Fatal(e)
	}
	header := func(s string) []byte { return append(binary.AppendUvarint(nil, uint64(len(s))), s...) }
	blank := header("{}")
	bad := [][]byte{
		frame[:len(frame)-2], frame[1:], append(bytes.Clone(frame), 0),
		bytes.Repeat([]byte{'x'}, auditMaxWire+1),
		auditPacket(t, bytes.Repeat([]byte{'x'}, auditMaxWire+1)),
		auditPacket(t, []byte{0, 0}),
		auditPacket(t, []byte{255}),
		auditPacket(t, append(header("null"), 0)),
		auditPacket(t, append(header(`{"events":[{}]}`), 0)),
		auditPacket(t, binary.AppendUvarint(bytes.Clone(blank), 257)),
		auditPacket(t, append(bytes.Clone(blank), 1, 2)),      // invalid dictionary reference
		auditPacket(t, append(bytes.Clone(blank), 1, 5, 'a')), // truncated word
		auditPacket(t, append(bytes.Clone(blank), 0, 0)),
		auditPacket(t, append(bytes.Clone(blank), 1, 3, 255)),
	}
	for i := len(frame) - 4; i < len(frame); i++ {
		m := bytes.Clone(frame)
		m[i] ^= 1
		bad = append(bad, m)
	}
	for i, v := range bad {
		if _, e = DecodeAuditUpload(v); e == nil {
			t.Fatalf("invalid frame %d accepted", i)
		}
	}
	for _, v := range []AuditUpload{
		{Events: make([]ConnectionEvent, 257)},
		{Events: []ConnectionEvent{{Session: strings.Repeat("A", 1025)}}},
		{Events: []ConnectionEvent{{Peer: "\xff"}}},
		{Batch: strings.Repeat("B", auditMaxHeader+1)},
	} {
		if _, e = EncodeAuditUpload(v); e == nil {
			t.Fatal("oversized/invalid input accepted")
		}
	}
	// A valid small wire frame must not expand to millions of bytes via
	// dictionary references, independently of the zlib output bound.
	b := binary.AppendUvarint(bytes.Clone(blank), 256)
	b = binary.AppendUvarint(b, 2049)
	b = append(b, bytes.Repeat([]byte{'X'}, 1024)...)
	b = append(b, bytes.Repeat([]byte{2}, 256*16-1)...)
	if _, e = DecodeAuditUpload(auditPacket(t, b)); e == nil {
		t.Fatal("dictionary expansion limit bypassed")
	}
}

func BenchmarkAuditUploadEncode(b *testing.B) {
	u := auditFixture()
	b.ResetTimer()
	for range b.N {
		if _, e := EncodeAuditUpload(u); e != nil {
			b.Fatal(e)
		}
	}
}
