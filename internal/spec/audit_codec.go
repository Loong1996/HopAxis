package spec

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"unicode/utf8"
)

// HAX2 | one zlib stream (including its integrity trailer). The management
// channel authenticates the frame. The uncompressed stream consists of a
// length-prefixed JSON status header followed by an event count and binary
// events. A dictionary is scoped to this batch, never shared across nodes.
const (
	auditMagic     = "HAX2"
	auditMaxWire   = 512 << 10
	auditMaxHeader = 64 << 10
	auditMaxField  = 1024
	auditMaxEvents = 256
)

var (
	errBadAuditFrame   = errors.New("审计上传数据无效或不完整")
	errLargeAuditFrame = errors.New("审计上传数据过大")
	auditCompressors   = sync.Pool{New: func() any {
		w, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
		return w
	}}
)

// Maintain one field order for both directions of v2. An added event field
// must be explicitly versioned. Header-only statistics require no codec edit.
func auditFields(v *ConnectionEvent) [10]*string {
	return [10]*string{&v.Session, &v.Phase, &v.Listener, &v.Protocol, &v.Peer, &v.Declared, &v.Local, &v.Outbound, &v.Remote, &v.Branch}
}

func EncodeAuditUpload(u AuditUpload) ([]byte, error) {
	events := u.Events
	if len(events) > auditMaxEvents {
		return nil, errLargeAuditFrame
	}
	u.Events = nil
	head, e := json.Marshal(u)
	if e != nil {
		return nil, e
	}
	if len(head) > auditMaxHeader {
		return nil, errLargeAuditFrame
	}
	buf := make([]byte, 0, len(head)+64*len(events)+4)
	buf = binary.AppendUvarint(buf, uint64(len(head)))
	buf = append(buf, head...)
	buf = binary.AppendUvarint(buf, uint64(len(events)))
	words := make(map[string]uint64, len(events)*2)
	remaining := auditMaxWire - len(head)
	var prev int64
	for i := range events {
		v := &events[i]
		for _, field := range auditFields(v) {
			s := *field
			if len(s) > auditMaxField || len(s) > remaining {
				return nil, errLargeAuditFrame
			}
			remaining -= len(s)
			if s == "" {
				buf = append(buf, 0)
				continue
			}
			// Even tags are back-references. Odd tags introduce new UTF-8.
			if tag, ok := words[s]; ok {
				buf = binary.AppendUvarint(buf, tag)
				continue
			}
			if !utf8.ValidString(s) {
				return nil, errBadAuditFrame
			}
			words[s] = uint64(len(words)+1) << 1
			buf = binary.AppendUvarint(buf, uint64(len(s))<<1|1)
			buf = append(buf, s...)
		}
		buf = binary.AppendVarint(buf, v.Start-prev)
		buf = binary.AppendVarint(buf, v.At-v.Start)
		buf = binary.AppendVarint(buf, v.Last)
		buf = binary.AppendVarint(buf, v.Revision)
		buf = binary.AppendUvarint(buf, v.Up)
		buf = binary.AppendUvarint(buf, v.Down)
		prev = v.Start
	}
	if len(buf) > auditMaxWire {
		return nil, errLargeAuditFrame
	}
	var out bytes.Buffer
	out.WriteString(auditMagic)
	w := auditCompressors.Get().(*zlib.Writer)
	w.Reset(&out)
	if _, e = w.Write(buf); e == nil {
		e = w.Close()
	}
	w.Reset(io.Discard)
	auditCompressors.Put(w)
	if e != nil {
		return nil, e
	}
	if out.Len() > auditMaxWire {
		return nil, errLargeAuditFrame
	}
	return out.Bytes(), nil
}

func DecodeAuditUpload(raw []byte) (AuditUpload, error) {
	var zero AuditUpload
	if len(raw) > auditMaxWire {
		return zero, errLargeAuditFrame
	}
	b, ok := bytes.CutPrefix(raw, []byte(auditMagic))
	if !ok {
		return zero, errBadAuditFrame
	}
	src := bytes.NewReader(b)
	r, e := zlib.NewReader(src)
	if e != nil {
		return zero, errBadAuditFrame
	}
	plain, e := io.ReadAll(io.LimitReader(r, auditMaxWire+1))
	if r.Close() != nil || e != nil || src.Len() != 0 {
		return zero, errBadAuditFrame
	}
	if len(plain) > auditMaxWire {
		return zero, errLargeAuditFrame
	}
	return decodeAuditPayload(plain)
}

func decodeAuditPayload(b []byte) (AuditUpload, error) {
	var u, zero AuditUpload
	n, k := binary.Uvarint(b)
	if k <= 0 || n > auditMaxHeader || n > uint64(len(b)-k) {
		return zero, errBadAuditFrame
	}
	header := b[k : k+int(n)]
	if len(header) == 0 || header[0] != '{' || !utf8.Valid(header) || json.Unmarshal(header, &u) != nil || u.Events != nil {
		return zero, errBadAuditFrame
	}
	b = b[k+int(n):]
	count, k := binary.Uvarint(b)
	if k <= 0 || count > auditMaxEvents {
		return zero, errBadAuditFrame
	}
	b = b[k:]
	words := []string{""}
	remaining := auditMaxWire - len(header)
	var prev int64
	if count != 0 {
		u.Events = make([]ConnectionEvent, int(count))
	}
	for i := range u.Events {
		v := &u.Events[i]
		for _, field := range auditFields(v) {
			tag, k := binary.Uvarint(b)
			if k <= 0 {
				return zero, errBadAuditFrame
			}
			b = b[k:]
			x := tag >> 1
			if tag&1 == 0 {
				if x >= uint64(len(words)) {
					return zero, errBadAuditFrame
				}
				*field = words[x]
			} else {
				if x == 0 || x > auditMaxField || x > uint64(len(b)) || !utf8.Valid(b[:x]) {
					return zero, errBadAuditFrame
				}
				*field = string(b[:x])
				words = append(words, *field)
				b = b[x:]
			}
			remaining -= len(*field)
			if remaining < 0 {
				return zero, errLargeAuditFrame
			}
		}
		for _, p := range []*int64{&v.Start, &v.At, &v.Last, &v.Revision} {
			x, n := binary.Varint(b)
			if n <= 0 {
				return zero, errBadAuditFrame
			}
			*p = x
			b = b[n:]
		}
		v.Start += prev
		v.At += v.Start
		prev = v.Start
		for _, p := range []*uint64{&v.Up, &v.Down} {
			x, n := binary.Uvarint(b)
			if n <= 0 {
				return zero, errBadAuditFrame
			}
			*p = x
			b = b[n:]
		}
	}
	if len(b) != 0 {
		return zero, errBadAuditFrame
	}
	return u, nil
}
