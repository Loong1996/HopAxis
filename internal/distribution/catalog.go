package distribution

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const (
	ManifestName = "SHA256SUMS"
	MaxManifest  = 1 << 20
)

type Snapshot struct {
	MirrorScripts []string          `json:"mirror_scripts"`
	Version       string            `json:"version"`
	Digest        string            `json:"digest"`
	Files         map[string]string `json:"files"`
}

func ValidVersion(v string) bool {
	return len(v) <= 12 && versionName.MatchString(v)
}

func ValidDigest(v string) bool {
	if len(v) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// ParseManifest is shared by CLI publication, the read-only catalogue and
// verified node packages. A remote list always needs an independent digest.
func ParseManifest(version, pin string, raw []byte) (Snapshot, error) {
	if !ValidVersion(version) || len(raw) > MaxManifest || !ValidDigest(pin) || !strings.EqualFold(pin, hash(raw)) {
		return Snapshot{}, errors.New("发布版本无效、清单 SHA-256 不符或超过 1 MiB")
	}
	release := Snapshot{Version: version, Digest: strings.ToLower(pin), Files: map[string]string{}, MirrorScripts: []string{}}
	scan := bufio.NewScanner(bytes.NewReader(raw))
	seen := make(map[string]bool)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 || !ValidDigest(fields[0]) || len(seen) >= 512 {
			return Snapshot{}, errors.New("清单格式无效或超过 512 项")
		}
		name := strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./")
		if seen[name] || len(name) > 200 || !(assetName.MatchString(name) || name == "PREVIEW.html") {
			return Snapshot{}, errors.New("发布清单包含非法或重复的制品名")
		}
		seen[name] = true
		// Older development builds listed a local HTML preview. It is not
		// an installation asset and is never copied to, or served by, a mirror.
		if name != "PREVIEW.html" {
			release.Files[name] = strings.ToLower(fields[0])
		}
	}
	if scan.Err() != nil || len(release.Files) == 0 {
		return Snapshot{}, errors.New("清单为空或包含过长的记录")
	}
	return release, nil
}

func regularFile(root *os.Root, name string, limit int64) (*os.File, error) {
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > limit {
		return nil, os.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	got, err := f.Stat()
	if err != nil || !os.SameFile(got, st) {
		f.Close()
		return nil, os.ErrNotExist
	}
	return f, nil
}

func readSmall(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := regularFile(root, name, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, os.ErrInvalid
	}
	return b, nil
}

// The read-only --release-dir directory, populated by "mirror prepare", is
// itself a local trust root. Never use this shortcut for a remote manifest.
func localSnapshot(root *os.Root, version string) (Snapshot, error) {
	if !ValidVersion(version) {
		return Snapshot{}, os.ErrInvalid
	}
	dir, err := root.Lstat(version)
	if err != nil || !dir.IsDir() {
		return Snapshot{}, os.ErrNotExist
	}
	raw, err := readSmall(root, version+"/"+ManifestName, MaxManifest)
	if err != nil {
		return Snapshot{}, err
	}
	return ParseManifest(version, hash(raw), raw)
}

func mirrorScript(data []byte) bool {
	return bytes.Contains(data, []byte("HOPAXIS_MIRROR_ONLY")) && bytes.Contains(data, []byte("HOPAXIS_SUMS_SHA256"))
}

// ReadCatalog lists approved digest entries. The node package API additionally
// verifies the files, while existing callers retain the legacy manifest view.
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
		if !entry.IsDir() || !ValidVersion(entry.Name()) {
			continue
		}
		release, err := localSnapshot(root, entry.Name())
		if err != nil {
			continue
		}
		for _, name := range []string{"install.sh", "load-image.sh"} {
			if release.Files[name] == "" {
				continue
			}
			b, err := readSmall(root, release.Version+"/"+name, 256<<10)
			if err == nil && hash(b) == release.Files[name] && mirrorScript(b) {
				release.MirrorScripts = append(release.MirrorScripts, name)
			}
		}
		results = append(results, release)
		if len(results) >= 64 {
			break
		}
	}
	slices.SortFunc(results, func(a, b Snapshot) int { return strings.Compare(b.Version, a.Version) })
	return results, nil
}
