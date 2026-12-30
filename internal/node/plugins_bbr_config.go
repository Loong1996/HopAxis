package node

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	bbrConfigDir  = "etc/sysctl.d"
	bbrConfigName = "99-hopaxis-bbr.conf"
)

// No directory, filename, sysctl key or raw file content is supplied by
// the controller. The same functions work on a private test root.
type bbrConfig struct {
	root   *os.Root
	locked bool
}

var errBBRConfig = errors.New("无法安全核验启动配置")

func bbrPersistAllowed() bool {
	return bbrEnabled("HOPAXIS_ALLOW_BBR") && bbrEnabled("HOPAXIS_ALLOW_BBR_PERSIST")
}

func (cfg bbrConfig) directory() (*os.Root, error) {
	if cfg.root == nil || cfg.locked || !bbrPersistAllowed() {
		return nil, errBBRConfig
	}
	parent, err := cfg.root.Lstat("etc")
	if err != nil || !parent.IsDir() || !trustedBBRPath(parent) {
		return nil, errBBRConfig
	}
	info, err := cfg.root.Lstat(bbrConfigDir)
	if err != nil || !info.IsDir() || !trustedBBRPath(info) {
		return nil, errBBRConfig
	}
	dir, err := cfg.root.OpenRoot(bbrConfigDir)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) || !trustedBBRPath(opened) {
		dir.Close()
		return nil, errBBRConfig
	}
	return dir, nil
}

func readBBRFile(root *os.Root, name string, info fs.FileInfo, limit int64) (string, error) {
	if !info.Mode().IsRegular() || info.Size() > limit {
		return "", errBBRConfig
	}
	f, err := root.OpenFile(name, bbrReadFlags, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || info.Mode() != actual.Mode() || !trustedBBRPath(actual) {
		return "", errBBRConfig
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit || int64(len(raw)) != info.Size() {
		return "", errBBRConfig
	}
	return string(raw), nil
}

// A matching header alone never proves ownership. The complete canonical
// bytes must match a local journal entry, including after a process crash.
func ownedBBRFile(dir *os.Root, candidates ...*spec.BBRParameters) (*spec.BBRParameters, error) {
	info, err := dir.Lstat(bbrConfigName)
	if errors.Is(err, fs.ErrNotExist) && slices.Contains(candidates, nil) {
		return nil, nil
	}
	if err != nil || info.Mode() != 0600 {
		return nil, errBBRConfig
	}
	data, err := readBBRFile(dir, bbrConfigName, info, 4096)
	if err != nil || data == "" {
		return nil, errBBRConfig
	}
	for _, candidate := range candidates {
		if candidate != nil && data == plugins.BBRFile(candidate) {
			return candidate, nil
		}
	}
	return nil, errBBRConfig
}

// Search all conventional sysctl sources conservatively, including masked
// definitions. Only conflicting allowlisted key names leave this process.
func (cfg bbrConfig) conflicts() ([]string, error) {
	fields := plugins.BBRFields(&spec.BBRParameters{})
	found := map[string]bool{}
	remaining := 4 << 20
	files := 0
	scan := func(name string) error {
		info, err := cfg.root.Lstat(name)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			dest, err := cfg.root.Readlink(name)
			if err != nil {
				return err
			}
			if dest == "/dev/null" || name != "etc/sysctl.conf" && (dest == "/etc/sysctl.conf" ||
				!path.IsAbs(dest) && path.Join(path.Dir(name), dest) == "etc/sysctl.conf") {
				// A common distro alias for the file checked separately.
				return nil
			}
			return errBBRConfig
		}
		files++
		if files > 256 {
			return errBBRConfig
		}
		raw, err := readBBRFile(cfg.root, name, info, int64(min(remaining, 256<<10)))
		if err != nil || strings.ContainsRune(raw, 0) {
			return errBBRConfig
		}
		remaining -= len(raw)
		for line := range strings.SplitSeq(raw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' || line[0] == ';' {
				continue
			}
			key, _, assigned := strings.Cut(line, "=")
			if !assigned {
				continue
			}
			key = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(key), "-"))
			pattern := strings.TrimPrefix(strings.ReplaceAll(key, ".", "/"), "/")
			for _, f := range fields {
				match, err := path.Match(pattern, bbrPath(f.Key))
				if err != nil {
					return errBBRConfig
				}
				if match {
					found[f.Key] = true
				}
			}
		}
		return nil
	}
	if err := scan("etc/sysctl.conf"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, dir := range []string{bbrConfigDir, "run/sysctl.d", "usr/local/lib/sysctl.d", "usr/lib/sysctl.d", "lib/sysctl.d"} {
		d, err := cfg.root.OpenFile(dir, bbrReadFlags, 0)
		if errors.Is(err, fs.ErrNotExist) && dir != bbrConfigDir {
			continue
		}
		if err != nil {
			return nil, errBBRConfig
		}
		info, statErr := d.Stat()
		entries, err := d.ReadDir(1025)
		d.Close()
		if statErr != nil || !info.IsDir() || !trustedBBRPath(info) ||
			(err != nil && !errors.Is(err, io.EOF)) || len(entries) > 1024 {
			return nil, errBBRConfig
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".conf") || dir == bbrConfigDir && e.Name() == bbrConfigName {
				continue
			}
			if e.Name() == bbrConfigName {
				// Never shadow a lower-priority file by the same name.
				return nil, errBBRConfig
			}
			if err := scan(path.Join(dir, e.Name())); err != nil {
				return nil, err
			}
		}
	}
	var conflicts []string
	for _, f := range fields {
		if found[f.Key] {
			conflicts = append(conflicts, f.Key)
		}
	}
	return conflicts, nil
}

func (cfg bbrConfig) inspect(j bbrJournal) *spec.BBRStatus {
	if cfg.locked || !bbrPersistAllowed() {
		return &spec.BBRStatus{State: "locked"}
	}
	dir, err := cfg.directory()
	if err != nil {
		return &spec.BBRStatus{State: "unavailable"}
	}
	defer dir.Close()
	candidates := []*spec.BBRParameters{j.Config}
	if j.Pending != "" {
		candidates = append(candidates, j.NextConfig)
	}
	stored, err := ownedBBRFile(dir, candidates...)
	if err != nil {
		return &spec.BBRStatus{State: "changed"}
	}
	conflicts, err := cfg.conflicts()
	if err != nil {
		return &spec.BBRStatus{State: "unavailable"}
	}
	s := &spec.BBRStatus{State: "ready", Stored: stored, ConfigHash: plugins.BBRConfigHash(stored), Conflicts: conflicts}
	if stored != nil {
		s.State = "managed"
	}
	return s
}

// Replace only an observed owned file. The temporary file is never a
// *.conf. First creation uses a no-clobber link. Sync before publishing
// and sync the directory before reporting success.
func (cfg bbrConfig) replace(before, next *spec.BBRParameters) (bool, error) {
	dir, err := cfg.directory()
	if err != nil {
		return false, err
	}
	defer dir.Close()
	if _, err = ownedBBRFile(dir, before); err != nil {
		return false, err
	}
	if plugins.BBRConfigHash(before) == plugins.BBRConfigHash(next) {
		return false, nil
	}
	if next == nil {
		if err = dir.Remove(bbrConfigName); err != nil {
			return false, err
		}
	} else {
		content := plugins.BBRFile(next)
		if content == "" {
			return false, errBBRConfig
		}
		tmp := ".hopaxis-bbr-" + rand.Text()
		f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return false, err
		}
		defer dir.Remove(tmp)
		_, err = f.WriteString(content)
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return false, err
		}
		if _, err = ownedBBRFile(dir, before); err != nil || !bbrPersistAllowed() {
			return false, errBBRConfig
		}
		if before == nil {
			if err = dir.Link(tmp, bbrConfigName); err == nil {
				if err = dir.Remove(tmp); err != nil {
					return true, err
				}
			}
		} else {
			err = dir.Rename(tmp, bbrConfigName)
		}
		if err != nil {
			return false, err
		}
	}
	d, err := dir.Open(".")
	if err != nil {
		return true, err
	}
	if err = errors.Join(d.Sync(), d.Close()); err != nil {
		return true, err
	}
	_, err = ownedBBRFile(dir, next)
	return true, err
}
