package driver

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

type kernelEntry struct {
	ID      string `json:"id"`
	Digest  string `json:"digest"`
	Version string `json:"version"`
}

type kernelIndex struct {
	Last     string                 `json:"last"`
	Current  map[string]kernelEntry `json:"current"`
	Previous map[string]kernelEntry `json:"previous"`
}

const kernelIndexName = "active.json"

var kernelObject = regexp.MustCompile(`^[a-zA-Z0-9]{20,64}$`)
var errKernelStore = errors.New("内核数据目录或安装记录异常，已保留原文件")

func loadKernelIndex(dir string) (kernelIndex, error) {
	var idx kernelIndex
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return idx, nil
	}
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return idx, errKernelStore
	}
	path := filepath.Join(dir, kernelIndexName)
	info, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return idx, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 || info.Mode().Perm()&0077 != 0 {
		return idx, errKernelStore
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &idx) != nil || !kernelObject.MatchString(idx.Last) {
		return idx, errKernelStore
	}
	seen := map[string]bool{}
	for _, set := range []map[string]kernelEntry{idx.Current, idx.Previous} {
		for name, obj := range set {
			digest, err := hex.DecodeString(obj.Digest)
			if KernelVersion(name) == "" || !kernelObject.MatchString(obj.ID) || seen[obj.ID] ||
				err != nil || len(digest) != 32 || !kernelVersionPattern.MatchString(obj.Version) {
				return idx, errKernelStore
			}
			seen[obj.ID] = true
		}
	}
	return idx, nil
}

func persistKernelIndex(root *os.Root, idx kernelIndex) error {
	raw, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	name := ".next-" + rand.Text()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := root.Rename(name, kernelIndexName); err != nil {
		return err
	}
	if dir, err := root.Open("."); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
