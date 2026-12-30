// Package archive transports inert JSON documents. Files are never extracted
// to disk. Trust always comes from the inner signature or the pinned hash.
package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"sort"
	"strings"
	"unicode/utf8"
)

var invalid = errors.New("归档须仅含一个指定名称的普通 JSON 文件，禁止目录、链接、重复项、额外数据或超限内容")

func Upload(raw, encoded, filename string, limit int) ([]byte, error) {
	if encoded == "" {
		return []byte(raw), nil
	}
	if raw != "" || len(encoded) > base64.StdEncoding.EncodedLen(limit+4096) || strings.ContainsAny(encoded, "\r\n") {
		return nil, invalid
	}
	b, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, invalid
	}
	return Open(b, filename, limit)
}

// Open accepts a single ZIP or USTAR/GNU tar.gz (no pax, sparse or long names).
// In addition to checking the stated lengths we bound the actual output and
// consume the entire gzip stream so a missing or invalid checksum fails closed.
func Open(b []byte, filename string, limit int) ([]byte, error) {
	if len(filename) > 100 || len(b) == 0 || len(b) > limit+4096 {
		return nil, invalid
	}
	var data []byte
	var err error
	if bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		if len(b) < 52+len(filename) || string(b[len(b)-22:len(b)-18]) != "PK\x05\x06" ||
			int(binary.LittleEndian.Uint16(b[26:])) != len(filename) || string(b[30:30+len(filename)]) != filename ||
			binary.LittleEndian.Uint16(b[len(b)-12:]) != 1 {
			return nil, invalid
		}
		zr, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if e != nil || len(zr.File) != 1 || zr.Comment != "" || !bytes.HasSuffix(b, []byte{0, 0}) {
			return nil, invalid
		}
		f := zr.File[0]
		if f.Name != filename || !f.Mode().IsRegular() || f.Flags&1 != 0 || f.UncompressedSize64 > uint64(limit) {
			return nil, invalid
		}
		r, e := f.Open()
		if e != nil {
			return nil, invalid
		}
		data, err = io.ReadAll(io.LimitReader(r, int64(limit+1)))
		r.Close()
		if len(data) != int(f.UncompressedSize64) {
			return nil, invalid
		}
	} else {
		buf := bytes.NewReader(b)
		gz, e := gzip.NewReader(buf)
		if e != nil {
			return nil, invalid
		}
		gz.Multistream(false)
		all, e := io.ReadAll(io.LimitReader(gz, int64(limit+16385)))
		gz.Close()
		if e != nil || buf.Len() != 0 || len(all) > limit+16384 || len(all) < 1536 || len(all)%512 != 0 || !bytes.Equal(all[:100], append([]byte(filename), make([]byte, 100-len(filename))...)) || all[156] != tar.TypeReg && all[156] != tar.TypeRegA {
			return nil, invalid
		}
		tr := tar.NewReader(bytes.NewReader(all))
		h, e := tr.Next()
		if e != nil || h.Name != filename || h.Typeflag != tar.TypeReg || h.Linkname != "" || h.Size > int64(limit) || h.Size <= 0 || len(h.PAXRecords) != 0 {
			return nil, invalid
		}
		end := 512 + int(h.Size)
		if len(all) < end+1024 || len(bytes.Trim(all[end:], "\x00")) != 0 {
			return nil, invalid
		}
		data, err = io.ReadAll(io.LimitReader(tr, int64(limit+1)))
		if _, e = tr.Next(); e != io.EOF {
			return nil, invalid
		}
	}
	if err != nil || len(data) == 0 || len(data) > limit || !utf8.Valid(data) {
		return nil, invalid
	}
	return data, nil
}

// Pack produces deterministic release archives and multi-source downloads.
func Pack(format string, files map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(files))
	for k := range files {
		if !fs.ValidPath(k) || strings.ContainsAny(k, "/:\\") || len(k) > 100 || k == "." {
			return nil, invalid
		}
		names = append(names, k)
	}
	sort.Strings(names)
	var b bytes.Buffer
	switch format {
	case "zip":
		z := zip.NewWriter(&b)
		for _, name := range names {
			f, e := z.Create(name)
			if e != nil {
				return nil, e
			}
			if _, e = f.Write(files[name]); e != nil {
				return nil, e
			}
		}
		if err := z.Close(); err != nil {
			return nil, err
		}
	case "tgz":
		gz := gzip.NewWriter(&b)
		t := tar.NewWriter(gz)
		for _, name := range names {
			if e := t.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(files[name])), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); e != nil {
				return nil, e
			}
			if _, e := t.Write(files[name]); e != nil {
				return nil, e
			}
		}
		if e := t.Close(); e != nil {
			return nil, e
		}
		if e := gz.Close(); e != nil {
			return nil, e
		}
	default:
		return nil, invalid
	}
	return b.Bytes(), nil
}
