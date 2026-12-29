package market

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"strings"
)

const MaxBundleSize = 128 << 10

// The signed manifest and its SHA-256 cover the entire encoded archive.
// Bound both sizes without extracting files. The theme installer performs
// the format-specific validation before saving any content.
func validateBundle(encoded string) error {
	invalid := errors.New("主题压缩包无效或超过大小限制")
	if len(encoded) > base64.StdEncoding.EncodedLen(MaxBundleSize) || strings.ContainsAny(encoded, "\r\n") {
		return invalid
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) > MaxBundleSize {
		return invalid
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) == 0 || len(reader.File) > 32 {
		return invalid
	}
	seen := map[string]bool{}
	remaining := int64(512 << 10)
	for _, file := range reader.File {
		name := file.Name
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || !file.Mode().IsRegular() || seen[name] || file.UncompressedSize64 > uint64(remaining) {
			return invalid
		}
		seen[name] = true
		r, err := file.Open()
		if err != nil {
			return invalid
		}
		n, err := io.Copy(io.Discard, io.LimitReader(r, remaining+1))
		r.Close()
		if err != nil || n > remaining || uint64(n) != file.UncompressedSize64 {
			return invalid
		}
		remaining -= n
	}
	return nil
}
