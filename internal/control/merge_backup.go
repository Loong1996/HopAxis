package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"filippo.io/age"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type MergeBackup struct {
	Name     string `json:"name"`
	SHA256   string `json:"sha256"`
	Driver   string `json:"driver"`
	Revision int64  `json:"revision"`
}

func checkRecoveryArchive(f *os.File, root string, want []byte) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	src, err := decryptExternal(f, root)
	if err != nil {
		return err
	}
	digest := sha256.New()
	if _, err = io.Copy(digest, src); err != nil || !bytes.Equal(digest.Sum(nil), want) {
		return errors.New("目标备份认证或摘要核对失败")
	}
	return nil
}
func protectedRecoveryDir(dir string) (string, error) {
	path := filepath.Join(dir, "merge-backups")
	if e := os.Mkdir(path, 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return "", e
	}
	fi, e := os.Lstat(path)
	if e != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return "", errors.New("目标合并备份目录必须为私有目录")
	}
	return path, nil
}

// The target credential never leaves the controller. Restore uses the same
// separate local backup key as update recovery. The preview and the commit
// each acquire their own exact snapshot. A verified identical one is reused.
func (s *Server) writeMergeBackup(ctx context.Context, lease persist.MergeArchive, info *MergeBackup) error {
	base, e := protectedRecoveryDir(s.options.DataDir)
	if e != nil {
		return e
	}
	key, e := updateBackupKey(s.options.DataDir)
	if e != nil {
		return e
	}
	tmp, e := os.MkdirTemp(base, ".stage-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	file, e := os.OpenFile(filepath.Join(tmp, "safe.age"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer file.Close()
	recipient, e := age.NewScryptRecipient(key)
	if e != nil {
		return e
	}
	ciphertext := sha256.New()
	enc, e := age.Encrypt(io.MultiWriter(file, ciphertext), recipient)
	if e != nil {
		return e
	}
	cleartext := sha256.New()
	dst := io.MultiWriter(cleartext, enc)
	if s.db.External() {
		info.Driver, e = s.db.ExternalDriver()
		if e != nil {
			return e
		}
		if e = json.NewEncoder(dst).Encode(externalIdentity{Revision: info.Revision, Fingerprint: s.fingerprint, CustomTLS: s.options.CertFile != ""}); e != nil {
			return e
		}
		if e = lease.External(ctx, dst); e != nil {
			return e
		}
	} else {
		info.Driver = "sqlite"
		path := filepath.Join(tmp, "snapshot.db")
		if e = lease.SQLite(ctx, path); e != nil {
			return e
		}
		src, e := os.Open(path)
		if e != nil {
			return e
		}
		defer src.Close()
		if e = os.Remove(path); e != nil {
			return e
		}
		if _, e = io.Copy(dst, src); e != nil {
			return e
		}
	}
	if e = enc.Close(); e != nil {
		return e
	}
	if e = file.Sync(); e != nil {
		return e
	}
	if e = checkRecoveryArchive(file, key, cleartext.Sum(nil)); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	info.Name = "target-" + info.Driver + "-" + hex.EncodeToString(cleartext.Sum(nil)) + ".age"
	info.SHA256 = hex.EncodeToString(ciphertext.Sum(nil))
	path := filepath.Join(base, info.Name)
	if e = os.Link(file.Name(), path); errors.Is(e, os.ErrExist) {
		existing, e := os.Lstat(path)
		if e != nil || !existing.Mode().IsRegular() || existing.Mode().Perm()&0077 != 0 {
			return errors.New("已存在的合并备份不安全")
		}
		previous, e := os.Open(path)
		if e != nil {
			return e
		}
		defer previous.Close()
		if e = checkRecoveryArchive(previous, key, cleartext.Sum(nil)); e != nil {
			return e
		}
		if _, e = previous.Seek(0, io.SeekStart); e != nil {
			return e
		}
		ciphertext.Reset()
		if _, e = io.Copy(ciphertext, previous); e != nil {
			return e
		}
		info.SHA256 = hex.EncodeToString(ciphertext.Sum(nil))
	} else if e != nil {
		return e
	}
	return syncDirectory(base)
}

func (s *Server) withMergeBackup(ctx context.Context, callback func(*sql.Tx, MergeBackup) error) error {
	var info MergeBackup
	err := s.db.MergeWindow(ctx, func(tx *sql.Tx) error {
		credentials, e := externalCredentials(tx)
		if e != nil || credentials.Root != s.auth.Root || credentials.Server != s.auth.Server {
			return problem(409, "目标控制器身份已变更")
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请先等待目标控制器的下发或回退完成")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		info.Revision = cur.Revision
		return nil
	}, func(lease persist.MergeArchive) error {
		if err := s.writeMergeBackup(ctx, lease, &info); err != nil {
			return problem(503, "未能完整备份并核对目标，未执行合并。请检查私有存储、空间和本机备份密钥")
		}
		return nil
	}, func(tx *sql.Tx) error { return callback(tx, info) })
	return err
}
