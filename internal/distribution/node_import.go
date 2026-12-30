package distribution

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	uploadName       = ".upload.zip"
	MaxUpload  int64 = 4 << 30
	ChunkSize        = 2 << 20
)

type Upload struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
}

func (s *Stage) UploadChunk(name string, offset int64, data []byte, total int64) (int64, error) {
	limit := NodeLimit(name)
	if name == "bundle.zip" {
		name, limit = uploadName, MaxUpload
	}
	if limit <= 0 || total <= 0 || total > limit || len(data) > ChunkSize || len(data) == 0 || offset < 0 || offset > total-int64(len(data)) {
		return 0, errors.New("无效的文件大小或分片范围")
	}
	f, err := s.Part(name, offset == 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() != offset {
		return 0, errors.New("分片位置已变化，请刷新后继续上传")
	}
	if _, err = f.WriteAt(data, offset); err != nil {
		return 0, err
	}
	offset += int64(len(data))
	if offset == total {
		err = f.Sync()
	}
	return offset, err
}

// ImportZIP reads only flat, selected regular files. ZIP entry names are
// never used to construct paths; all output names come from Required.
func (s *Stage) ImportZIP(ctx context.Context, sel Selection, progress func(string, int64)) error {
	f, err := regularFile(s.work, uploadName, MaxUpload)
	if err != nil {
		return errors.New("未找到上传的 ZIP 离线包")
	}
	defer f.Close()
	defer s.Discard(uploadName)
	st, err := f.Stat()
	if err != nil {
		return err
	}
	z, err := zip.NewReader(f, st.Size())
	if err != nil || len(z.File) > 512 {
		return errors.New("请上传包含 SHA256SUMS 和同级安装文件的 ZIP 包，最多 512 项")
	}
	files := map[string]*zip.File{}
	for _, entry := range z.File {
		name := entry.Name
		if !entry.Mode().IsRegular() || strings.ContainsAny(name, "/\\") || files[name] != nil || len(name) > 200 || name == "." || name == ".." {
			return errors.New("离线包仅允许同级普通文件，不能含路径、链接或重复文件名")
		}
		files[name] = entry
	}
	open := func(name string) (io.ReadCloser, error) {
		entry := files[name]
		if entry == nil || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > uint64(NodeLimit(name)) {
			return nil, fmt.Errorf("离线包缺少 %s 或大小异常", name)
		}
		return entry.Open()
	}
	manifest, err := open(ManifestName)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(manifest, MaxManifest+1))
	manifest.Close()
	if err != nil {
		return errors.New("离线清单损坏")
	}
	meta, err := s.WriteManifest(raw)
	if err != nil {
		return err
	}
	names, err := meta.Required(sel)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.Has(name, meta.Files[name]) {
			continue
		}
		src, err := open(name)
		if err != nil {
			return err
		}
		dst, err := s.Part(name, true)
		if err != nil {
			src.Close()
			return err
		}
		n, err := io.Copy(dst, io.LimitReader(&contextReader{ctx, src}, NodeLimit(name)+1))
		src.Close()
		if err == nil {
			err = dst.Sync()
		}
		if closeErr := dst.Close(); err == nil {
			err = closeErr
		}
		if err != nil || uint64(n) != files[name].UncompressedSize64 {
			s.Discard(name)
			return fmt.Errorf("无法读取或写入离线包中的 %s", name)
		}
		if progress != nil {
			progress(name, n)
		}
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func (s *Stage) UploadOffset(name string) int64 {
	if name == "bundle.zip" {
		name = uploadName
	} else if NodeLimit(name) == 0 {
		return 0
	}
	st, err := s.work.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return 0
	}
	return st.Size()
}

func (s *Stage) RemoveZIP() { s.Discard(uploadName) }
