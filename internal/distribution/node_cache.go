package distribution

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	cacheMarker      = ".hopaxis-node-cache-v1"
	workRoot         = ".work"
	maxCacheVersions = 64
)

// Cache has no API for setting its directory. It can only be constructed
// during local configuration, on a dedicated, initially empty filesystem root.
type Cache struct {
	path string
}

func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a+"/", b+"/") || strings.HasPrefix(b+"/", a+"/")
}

// ControllerCache uses a single fixed subdirectory so a service with only
// its state directory writable can create a cache. The controller directory
// itself is never opened by the publisher. Custom roots still use NewCache
// with the entire controller state tree excluded.
func ControllerCache(data string, private ...string) (*Cache, error) {
	base, err := realPath(data)
	if err != nil {
		return nil, err
	}
	if data == "" || base == filepath.Dir(base) {
		return nil, errors.New("控制器需要独立的数据目录")
	}
	path := filepath.Join(base, ".node-packages")
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("自动缓存路径已被占用或权限过宽")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return NewCache(path, private...)
}

func NewCache(path string, private ...string) (*Cache, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) == "/" {
		return nil, errors.New("节点安装包缓存须使用独立绝对路径")
	}
	path = filepath.Clean(path)
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 {
		return nil, errors.New("节点安装包缓存须为普通目录，不能允许组或其他用户写入")
	}
	path, err = realPath(path)
	if err != nil {
		return nil, err
	}
	for _, other := range private {
		if other == "" {
			continue
		}
		resolved, err := realPath(other)
		if os.IsNotExist(err) {
			resolved, err = filepath.Abs(other)
		}
		if err != nil || overlaps(path, resolved) {
			return nil, errors.New("节点安装包缓存不得与数据目录、更新目录或只读分发目录重叠")
		}
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if _, err := dir.Lstat(cacheMarker); os.IsNotExist(err) {
		entries, err := listDir(dir, 1)
		if err != nil || len(entries) != 0 {
			return nil, errors.New("首次启用节点安装包缓存时须指定空目录")
		}
		if err := dir.WriteFile(cacheMarker, []byte(cacheMarker), 0600); err != nil {
			return nil, err
		}
	}
	if !validMarker(dir) {
		return nil, errors.New("节点安装包缓存标识无效")
	}
	return &Cache{path: path}, nil
}

func validMarker(root *os.Root) bool {
	marker, err := readSmall(root, cacheMarker, 64)
	return err == nil && string(marker) == cacheMarker
}

func (c *Cache) open() (*os.Root, error) {
	root, err := os.OpenRoot(c.path)
	if err != nil {
		return nil, err
	}
	if !validMarker(root) {
		root.Close()
		return nil, os.ErrPermission
	}
	return root, nil
}

func listDir(root *os.Root, limit int) ([]os.DirEntry, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	result, err := d.ReadDir(limit)
	if err == io.EOF {
		return result, nil
	}
	return result, err
}

// Every component is a locally fixed label, validated digest or version.
// Do not follow symlinks even if their destination is inside the cache.
func subdir(root *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
	}
	st, err := root.Lstat(name)
	if err != nil || !st.IsDir() {
		return nil, os.ErrNotExist
	}
	return root.OpenRoot(name)
}

func validKey(version, digest string) bool {
	return ValidVersion(version) && ValidDigest(digest) && digest == strings.ToLower(digest)
}

func (c *Cache) OpenFile(version, digest, name string) (*os.File, error) {
	if !validKey(version, digest) || NodeLimit(name) == 0 {
		return nil, os.ErrNotExist
	}
	d, err := c.openDigest(digest)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return OpenNodeFile(d, version, digest, name)
}

func (c *Cache) openDigest(digest string) (*os.Root, error) {
	if !ValidDigest(digest) || digest != strings.ToLower(digest) {
		return nil, os.ErrInvalid
	}
	root, err := c.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return subdir(root, digest, false)
}

type CacheItem struct {
	Version string `json:"version"`
	Digest  string `json:"digest"`
	Bytes   int64  `json:"bytes"`
	Partial int64  `json:"partial"`
}

func (c *Cache) List(inv *Inventory) ([]NodeRelease, []CacheItem, error) {
	all := []NodeRelease{}
	items := []CacheItem{}
	root, err := c.open()
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	dirs, err := listDir(root, maxCacheVersions+2)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range dirs {
		if !ValidDigest(entry.Name()) || !entry.IsDir() {
			continue
		}
		d, err := subdir(root, entry.Name(), false)
		if err != nil {
			continue
		}
		entries, err := listDir(d, maxCacheVersions+1)
		if err != nil {
			d.Close()
			return nil, nil, err
		}
		for _, e := range entries {
			if !e.IsDir() || !ValidVersion(e.Name()) {
				continue
			}
			item := CacheItem{Version: e.Name(), Digest: entry.Name()}
			v, err := subdir(d, e.Name(), false)
			if err != nil {
				continue
			}
			item.Bytes = packageBytes(v)
			if work, err := subdir(v, workRoot, false); err == nil {
				item.Partial = packageBytes(work)
				work.Close()
			}
			v.Close()
			items = append(items, item)
			meta, err := localSnapshot(d, e.Name())
			if err == nil && meta.Digest == entry.Name() {
				all = append(all, inv.Inspect(d, meta))
			}
		}
		d.Close()
	}
	slices.SortFunc(items, func(a, b CacheItem) int { return strings.Compare(b.Version+b.Digest, a.Version+a.Digest) })
	return all, items, nil
}

func packageBytes(root *os.Root) int64 {
	var bytes int64
	entries, _ := listDir(root, 128)
	for _, e := range entries {
		if NodeLimit(e.Name()) > 0 || e.Name() == uploadName {
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
				bytes += info.Size()
			}
		}
	}
	return bytes
}

// A stage holds private, untrusted bytes. Cached contents are only visible
// after they have been verified and atomically renamed outside .work.
type Stage struct {
	published *os.Root
	work      *os.Root
	version   string
	digest    string
}

func (c *Cache) Stage(version, digest string) (*Stage, error) {
	if !validKey(version, digest) {
		return nil, os.ErrInvalid
	}
	root, err := c.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err := root.Lstat(digest); os.IsNotExist(err) {
		entries, err := listDir(root, maxCacheVersions+1)
		if err != nil || len(entries) >= maxCacheVersions+1 {
			return nil, errors.New("缓存已存放 64 份发布清单，请先清理旧缓存")
		}
	}
	d, err := subdir(root, digest, true)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if _, err := d.Lstat(version); os.IsNotExist(err) {
		entries, err := listDir(d, 1)
		if err != nil || len(entries) != 0 {
			return nil, errors.New("该清单已绑定其他发布版本")
		}
	}
	v, err := subdir(d, version, true)
	if err != nil {
		return nil, err
	}
	work, err := subdir(v, workRoot, true)
	if err != nil {
		v.Close()
		return nil, err
	}
	return &Stage{published: v, work: work, version: version, digest: digest}, nil
}

func (s *Stage) Close() {
	s.work.Close()
	s.published.Close()
}

func (s *Stage) Manifest() (Snapshot, error) {
	for _, d := range []*os.Root{s.published, s.work} {
		raw, err := readSmall(d, ManifestName, MaxManifest)
		if err == nil {
			if meta, err := ParseManifest(s.version, s.digest, raw); err == nil {
				return meta, nil
			}
		}
	}
	return Snapshot{}, os.ErrNotExist
}

func (s *Stage) WriteManifest(raw []byte) (Snapshot, error) {
	meta, err := ParseManifest(s.version, s.digest, raw)
	if err != nil {
		return Snapshot{}, err
	}
	f, err := s.Part(ManifestName, true)
	if err != nil {
		return Snapshot{}, err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return meta, err
}

func checkedFile(dir *os.Root, name, expected string) error {
	f, err := regularFile(dir, name, NodeLimit(name))
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = verifyNodeFile(f, name, expected)
	return err
}

func (s *Stage) Has(name, expected string) bool {
	if NodeLimit(name) == 0 {
		return false
	}
	return checkedFile(s.published, name, expected) == nil || checkedFile(s.work, name, expected) == nil
}

func (s *Stage) Part(name string, reset bool) (*os.File, error) {
	if NodeLimit(name) == 0 && name != uploadName {
		return nil, os.ErrInvalid
	}
	if info, err := s.work.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	flags := os.O_CREATE | os.O_RDWR
	if reset {
		flags |= os.O_TRUNC
	}
	return s.work.OpenFile(name, flags, 0600)
}

func (s *Stage) Discard(name string) {
	if NodeLimit(name) > 0 || name == uploadName {
		_ = s.work.Remove(name)
	}
}

func (s *Stage) Publish(sel Selection) error {
	meta, err := s.Manifest()
	if err != nil {
		return errors.New("受信清单缺失，请重新准备")
	}
	names, err := meta.Required(sel)
	if err != nil {
		return err
	}
	return s.publishFiles(meta, names)
}
func UpgradeFile(name string) bool {
	if name == ManifestName {
		return true
	}
	for _, arch := range architectures {
		if name == "hopaxis-linux-"+arch || name == "hopaxis-docker-linux-"+arch+".tar.gz" {
			return true
		}
	}
	return false
}
func (s *Stage) PublishUpgrade(name string) error {
	if !UpgradeFile(name) {
		return os.ErrInvalid
	}
	meta, err := s.Manifest()
	if err != nil {
		return err
	}
	if name == ManifestName {
		return s.publishFiles(meta, nil)
	}
	if !ValidDigest(meta.Files[name]) {
		return os.ErrNotExist
	}
	return s.publishFiles(meta, []string{name})
}
func (s *Stage) publishFiles(meta Snapshot, names []string) error {
	publish := []string{}
	for _, name := range names {
		if checkedFile(s.published, name, meta.Files[name]) == nil {
			s.Discard(name)
			continue
		}
		if err := checkedFile(s.work, name, meta.Files[name]); err != nil {
			s.Discard(name)
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("缺少 %s，请重新准备", name)
			}
			return err
		}
		publish = append(publish, name)
	}
	// Use the parent root so rename stays confined to this release. For a
	// first publication the manifest is the final visibility boundary.
	if checkedFile(s.published, ManifestName, s.digest) != nil {
		if err := checkedFile(s.work, ManifestName, s.digest); err != nil {
			return errors.New("清单在发布前发生变化")
		}
		publish = append(publish, ManifestName)
	}
	for _, name := range publish {
		if err := s.published.Rename(workRoot+"/"+name, name); err != nil {
			return err
		}
	}
	s.Discard(ManifestName)
	return nil
}

// Cleanup removes only known, regular cache files from one release. A bad
// directory layout must never become a recursive delete primitive.
func (c *Cache) Clean(version, digest string) error {
	if !validKey(version, digest) {
		return os.ErrInvalid
	}
	root, err := c.open()
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := subdir(root, digest, false)
	if err != nil {
		return err
	}
	defer d.Close()
	v, err := subdir(d, version, false)
	if err != nil {
		return err
	}
	defer v.Close()
	toRemove := []string{}
	for _, prefix := range []string{"", workRoot + "/"} {
		dir := v
		if prefix != "" {
			if _, err := v.Lstat(workRoot); os.IsNotExist(err) {
				continue
			}
			dir, err = subdir(v, workRoot, false)
			if err != nil {
				return err
			}
			defer dir.Close()
		}
		entries, err := listDir(dir, 128)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if prefix == "" && e.Name() == workRoot && e.IsDir() {
				continue
			}
			if !e.Type().IsRegular() || (NodeLimit(e.Name()) == 0 && !(prefix != "" && e.Name() == uploadName)) {
				return errors.New("发现未授权的缓存内容，请在控制器本机检查目录")
			}
			toRemove = append(toRemove, prefix+e.Name())
		}
	}
	for _, path := range toRemove {
		if err := v.Remove(path); err != nil {
			return err
		}
	}
	if err := v.Remove(workRoot); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := d.Remove(version); err != nil {
		return err
	}
	return root.Remove(digest)
}
