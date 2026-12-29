package distribution

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

type Snapshot struct {
	MirrorScripts []string          `json:"mirror_scripts,omitempty"`
	Version       string            `json:"version"`
	Digest        string            `json:"digest"`
	Files         map[string]string `json:"files"`
}

// ReadCatalog lists only version directories and their published digest
// entries. Clients still check file bytes against the trusted digest.
func ReadCatalog(root *os.Root) ([]Snapshot, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.ReadDir(4096)
	if err != nil && err != io.EOF {
		return nil, err
	}
	results := []Snapshot{}
	for _, entry := range entries {
		if !entry.IsDir() || !versionName.MatchString(entry.Name()) {
			continue
		}
		version := entry.Name()
		info, e := root.Lstat(version + "/SHA256SUMS")
		if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			continue
		}
		raw, e := root.ReadFile(version + "/SHA256SUMS")
		if e != nil || len(raw) > 1<<20 {
			continue
		}
		release := Snapshot{Version: version, Digest: fmt.Sprintf("%x", sha256.Sum256(raw)), Files: map[string]string{}}
		scan := bufio.NewScanner(bytes.NewReader(raw))
		valid := true
		for scan.Scan() {
			fields := strings.Fields(scan.Text())
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 2 || len(fields[0]) != 64 {
				valid = false
				break
			}
			k := strings.TrimPrefix(fields[1], "*")
			if _, e := hex.DecodeString(fields[0]); e != nil || !assetName.MatchString(k) || release.Files[k] != "" {
				valid = false
				break
			}
			release.Files[k] = strings.ToLower(fields[0])
		}
		if valid && scan.Err() == nil && len(release.Files) > 0 {
			for _, name := range []string{"install.sh", "load-image.sh"} {
				path := version + "/" + name
				if release.Files[name] == "" {
					continue
				}
				st, err := root.Lstat(path)
				if err != nil || !st.Mode().IsRegular() || st.Size() > 256<<10 {
					continue
				}
				b, err := root.ReadFile(path)
				if err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == release.Files[name] && bytes.Contains(b, []byte("HOPAXIS_MIRROR_ONLY")) && bytes.Contains(b, []byte("HOPAXIS_SUMS_SHA256")) {
					release.MirrorScripts = append(release.MirrorScripts, name)
				}
			}
			results = append(results, release)
		}
		if len(results) >= 64 {
			break
		}
	}
	slices.SortFunc(results, func(a, b Snapshot) int { return strings.Compare(b.Version, a.Version) })
	return results, nil
}
