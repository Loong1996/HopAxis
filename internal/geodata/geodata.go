// Package geodata provides an offline coarse address index. Geographic and
// routing data have independent origins. No lookup leaves this process.
package geodata

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"sort"
	"sync"
	"time"
)

const (
	BuiltinDigest = "ce56b1e033cc0f1a291d4e8b5beea7c5fd894dfef716a725bd7531c63f5a57f4"
	MaxPacked     = 8 << 20
	maxExpanded   = 32 << 20
	province      = 1 << 15
)

//go:embed regions.hx.gz
var packed []byte

var Builtin = sync.OnceValues(func() (*Database, error) { return Load(packed, BuiltinDigest) })

type Metadata struct {
	Version string    `json:"version"`
	Digest  string    `json:"sha256"`
	Sources [3]string `json:"sources"`
	Rows    [4]int    `json:"rows"`
}
type Database struct {
	meta                   Metadata
	geo4, geo6, asn4, asn6 table
}

func (d *Database) Metadata() Metadata {
	if d == nil {
		return Metadata{}
	}
	return d.meta
}

func LoadFile(path, digest string) (*Database, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > MaxPacked {
		return nil, errors.New("地址库文件无效")
	}
	body, e := io.ReadAll(io.LimitReader(f, MaxPacked+1))
	if e != nil {
		return nil, e
	}
	return Load(body, digest)
}

func Load(body []byte, expected string) (*Database, error) {
	if len(body) == 0 || len(body) > MaxPacked || expected != fmt.Sprintf("%x", sha256.Sum256(body)) {
		return nil, errors.New("地址库大小或 SHA-256 不符")
	}
	stream := bytes.NewReader(body)
	r, e := gzip.NewReader(stream)
	if e != nil {
		return nil, errors.New("地址库压缩格式错误")
	}
	r.Multistream(false)
	data, e := io.ReadAll(io.LimitReader(r, maxExpanded+1))
	if closeErr := r.Close(); e != nil || closeErr != nil || len(data) > maxExpanded || stream.Len() != 0 || len(data) < 114 || string(data[:8]) != "HXGEO01\n" {
		return nil, errors.New("地址库格式、容量或校验无效")
	}
	d := &Database{}
	d.meta.Digest = expected
	d.meta.Version = string(data[8:18])
	if _, e = time.Parse(time.DateOnly, d.meta.Version); e != nil {
		return nil, errors.New("地址库版本日期无效")
	}
	data = data[18:]
	for i := range d.meta.Sources {
		if bytes.Equal(data[:32], make([]byte, 32)) {
			return nil, errors.New("缺少地址库来源摘要")
		}
		d.meta.Sources[i] = fmt.Sprintf("%x", data[:32])
		data = data[32:]
	}
	for i, t := range []*table{&d.geo4, &d.geo6, &d.asn4, &d.asn6} {
		if len(data) < 4 {
			return nil, errors.New("缺少地址分区")
		}
		n := int(binary.BigEndian.Uint32(data[:4]))
		data = data[4:]
		t.width = []int{4, 16, 4, 16}[i]
		t.step = t.width + []int{2, 2, 4, 4}[i]
		if n <= 0 || n > len(data) || n%t.step != 0 || n/t.step > 1<<20 {
			return nil, errors.New("地址分区长度无效")
		}
		t.data = data[:n:n]
		data = data[n:]
		d.meta.Rows[i] = t.len()
		if !t.valid() {
			return nil, errors.New("地址排序或区域标识无效")
		}
	}
	if len(data) != 0 {
		return nil, errors.New("地址库包含额外内容")
	}
	return d, nil
}

var provinces = []string{"BJ", "TJ", "HE", "SX", "NM", "LN", "JL", "HL", "SH", "JS", "ZJ", "AH", "FJ", "JX", "SD", "HA", "HB", "HN", "GD", "GX", "HI", "CQ", "SC", "GZ", "YN", "XZ", "SN", "GS", "QH", "NX", "XJ"}

func Provinces() []string            { return slices.Clone(provinces) }
func KnownProvince(code string) bool { return slices.Contains(provinces, code) }

type table struct {
	width, step int
	data        []byte
}

func (t table) len() int         { return len(t.data) / t.step }
func (t table) key(i int) []byte { return t.data[i*t.step : i*t.step+t.width] }
func (t table) value(i int) uint32 {
	p := t.data[i*t.step+t.width : (i+1)*t.step]
	if len(p) == 2 {
		return uint32(binary.BigEndian.Uint16(p))
	}
	return binary.BigEndian.Uint32(p)
}
func (t table) valid() bool {
	if !bytes.Equal(t.key(0), make([]byte, t.width)) {
		return false
	}
	for i := 0; i < t.len(); i++ {
		if i != 0 && bytes.Compare(t.key(i-1), t.key(i)) >= 0 {
			return false
		}
		if t.step-t.width == 2 {
			v := t.value(i)
			if v == 0 {
				continue
			}
			c := code(v)
			if c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' || v&province != 0 && !KnownProvince(c) {
				return false
			}
		}
	}
	return true
}
func (t table) lookup(addr netip.Addr) uint32 {
	key := addr.AsSlice()
	i := sort.Search(t.len(), func(i int) bool { return bytes.Compare(t.key(i), key) > 0 })
	if i == 0 {
		return 0
	}
	return t.value(i - 1)
}

// Reuse immutable two-letter labels on the forwarding path. No client
// addresses, lookup results or other per-source data are cached here.
var labels = func() [26][26]string {
	var out [26][26]string
	for i := range out {
		for j := range out[i] {
			out[i][j] = string([]byte{'A' + byte(i), 'A' + byte(j)})
		}
	}
	return out
}()

func code(v uint32) string {
	a, b := (byte(v>>8)&0x7f)-'A', byte(v)-'A'
	if a >= 26 || b >= 26 {
		return "\x00\x00"
	} // invalid, rejected by table.valid
	return labels[a][b]
}

type Result struct {
	Kind     string `json:"kind"`
	Country  string `json:"country,omitempty"`
	Province string `json:"province,omitempty"`
	ASN      uint32 `json:"asn,omitempty"`
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
}

func (d *Database) Lookup(addr netip.Addr) Result {
	a := addr.Unmap()
	if !a.IsValid() || a.Zone() != "" {
		return Result{Kind: "unknown"}
	}
	if a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return Result{Kind: "private"}
	}
	if !a.IsGlobalUnicast() || slices.ContainsFunc(reserved, func(p netip.Prefix) bool { return p.Contains(a) }) {
		return Result{Kind: "reserved"}
	}
	if d == nil {
		return Result{Kind: "unavailable"}
	}
	geo, asn := d.geo4, d.asn4
	if a.Is6() {
		geo, asn = d.geo6, d.asn6
	}
	result := Result{Kind: "unknown", ASN: asn.lookup(a)}
	if v := geo.lookup(a); v != 0 {
		result.Country = code(v)
		if v&province != 0 {
			result.Province, result.Country = result.Country, "CN"
		}
		result.Kind = "region"
	}
	return result
}

// Ingress is deliberately separate from the B09 observation index. A local
// pin is selected independently on each participating controller and node.
var Ingress = sync.OnceValues(func() (*Database, error) {
	path, digest := os.Getenv("HOPAXIS_INGRESS_DB"), os.Getenv("HOPAXIS_INGRESS_SHA256")
	if path == "" && digest == "" {
		return Builtin()
	}
	if path == "" || digest == "" {
		return nil, errors.New("入站离线更新需要同时配置路径和摘要")
	}
	return LoadFile(path, digest)
})
