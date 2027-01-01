package geodata

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"sync"
)

//go:embed detail.hx.gz
var packedDetail []byte

const detailDigest = "a4eaec980e12277af0df07c0bfb937b6f70224a00ee51977d3f9e03b76e6aa9a"

type detailIndex struct {
	Names  map[uint32]string
	Cities []string
	v4, v6 table
}

var details = sync.OnceValues(func() (*detailIndex, error) {
	invalid := errors.New("地址补充索引校验失败")
	if fmt.Sprintf("%x", sha256.Sum256(packedDetail)) != detailDigest {
		return nil, invalid
	}
	r, e := gzip.NewReader(bytes.NewReader(packedDetail))
	if e != nil {
		return nil, e
	}
	defer r.Close()
	data, e := io.ReadAll(io.LimitReader(r, maxExpanded+1))
	if e != nil || len(data) > maxExpanded || !bytes.HasPrefix(data, []byte("HXDETAIL1")) {
		return nil, invalid
	}
	data = data[len("HXDETAIL1"):]
	part := func() []byte {
		if len(data) < 4 {
			return nil
		}
		size := int(binary.BigEndian.Uint32(data[:4]))
		if size < 1 || size > len(data)-4 {
			return nil
		}
		p := data[4 : 4+size]
		data = data[4+size:]
		return p
	}
	d := &detailIndex{}
	if json.Unmarshal(part(), d) != nil || len(d.Cities) == 0 || d.Cities[0] != "" {
		return nil, invalid
	}
	d.v4 = table{4, 8, part()}
	d.v6 = table{16, 20, part()}
	for _, t := range []table{d.v4, d.v6} {
		if t.len() == 0 || len(t.data)%t.step != 0 || !t.valid() {
			return nil, invalid
		}
		for i := 0; i < t.len(); i++ {
			if t.value(i) >= uint32(len(d.Cities)) {
				return nil, invalid
			}
		}
	}
	if len(data) != 0 {
		return nil, invalid
	}
	return d, nil
})

type Detail struct {
	City   string `json:"city,omitempty"`
	ASN    uint32 `json:"asn,omitempty"`
	ASName string `json:"as_name,omitempty"`
}

// Details is for explicit, exact administrator lookups only. Keep the
// optional dataset off the forwarding and policy-matching paths. Never
// join a replacement observation database to a different snapshot.
func (d *Database) Details(addr netip.Addr) Detail {
	ip := addr.Unmap()
	r := d.Lookup(ip)
	out := Detail{ASN: r.ASN}
	if d.Metadata().Digest != BuiltinDigest || r.ASN == 0 && r.Country == "" {
		return out
	}
	index, err := details()
	if err != nil {
		return out
	}
	out.ASName = index.Names[r.ASN]
	t := index.v4
	if ip.Is6() {
		t = index.v6
	}
	out.City = index.Cities[t.lookup(ip)]
	return out
}
