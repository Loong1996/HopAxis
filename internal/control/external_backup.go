package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() { externalSnapshot = (*Server).externalUpdateBackup }

var externalBackupID = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,80}$`)

// Store a random key separately from the ciphertext directory. Operators
// can provision this file ahead of time and must escrow it independently.
func updateBackupKey(dir string) (string, error) {
	path := filepath.Join(dir, "update-backup.key")
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return "", e
		}
		_, e = f.WriteString(rand.Text() + rand.Text() + "\n")
		if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
			return "", e
		}
		if e = syncDirectory(dir); e != nil {
			return "", e
		}
		fi, err = os.Lstat(path)
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 1026 {
		return "", errors.New("更新备份口令文件须为私有普通文件 update-backup.key")
	}
	b, err := os.ReadFile(path)
	pass := strings.TrimRight(string(b), "\r\n")
	if err != nil || len(pass) < 16 || len(pass) > 1024 {
		return "", errors.New("更新备份口令无效，请检查 update-backup.key")
	}
	return pass, nil
}

// prepareRestart holds handoff.gate and has already drained all workers.
func (s *Server) externalUpdateBackup(ctx context.Context, id string) (string, error) {
	if !s.db.External() || !externalBackupID.MatchString(id) {
		return "", errors.New("外部主库或更新任务编号无效")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir := s.options.DataDir
	base := filepath.Join(dir, "update-backups")
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(base); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("更新备份目录须为 0700 私有目录")
	}
	key, err := updateBackupKey(dir)
	if err != nil {
		return "", err
	}
	if err = syncDirectory(dir); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(base, ".external-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = s.writeExternalBackup(ctx, f, key); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	name := "controller-" + id + ".age"
	if err = os.Link(f.Name(), filepath.Join(base, name)); err != nil {
		return "", err
	}
	if err = syncDirectory(base); err != nil {
		return "", err
	}
	return name, nil
}

type externalIdentity struct {
	Revision    int64
	Fingerprint string
	CustomTLS   bool
}

func externalCredentials(db persist.DB) (credentials, error) {
	var c credentials
	if err := persist.Load(db, "auth", &c); err != nil || len(c.PasswordHash) == 0 {
		return c, errors.New("外部主库缺少控制器身份")
	}
	if _, err := c.Root.TLS(); err != nil {
		return c, err
	}
	if _, err := c.Server.TLS(); err != nil {
		return c, err
	}
	return c, nil
}

// All output, including metadata, is encrypted. Read back and authenticate
// the file before the update is acknowledged or the source can be retired.
func (s *Server) writeExternalBackup(ctx context.Context, f *os.File, pass string) error {
	return s.writeArchive(ctx, f, pass, databaseTicket{})
}
func (s *Server) writeArchive(ctx context.Context, f *os.File, pass string, tk databaseTicket) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c, err := externalCredentials(s.db)
	if err != nil {
		return err
	}
	if c.Root != s.auth.Root || c.Server != s.auth.Server {
		return errors.New("外部主库控制器身份已变化")
	}
	cur, err := current(s.db)
	if err != nil {
		return err
	}
	d, err := active(s.db)
	if err != nil {
		return err
	}
	if d.Job.ID != "" {
		return errors.New("作业未结束，暂不能生成外部主库快照")
	}
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		return err
	}
	encrypted, err := age.Encrypt(f, recipient)
	if err != nil {
		return err
	}
	sum := sha256.New()
	w := io.MultiWriter(encrypted, sum)
	id := externalIdentity{cur.Revision, s.fingerprint, s.options.CertFile != ""}
	if tk.action == "package" {
		err = s.writeSitePrefix(ctx, w, id, tk, filepath.Dir(f.Name()))
	} else {
		err = json.NewEncoder(w).Encode(id)
	}
	if err != nil {
		return err
	}
	if err = s.db.ArchivePrimary(ctx, w); err != nil {
		return err
	}
	if err = encrypted.Close(); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	debug.FreeOSMemory()
	src, err := decryptExternal(f, pass)
	if err != nil {
		return err
	}
	actual := sha256.New()
	if _, err = io.Copy(actual, src); err != nil || !bytes.Equal(actual.Sum(nil), sum.Sum(nil)) {
		return errors.New("外部主库加密备份回读校验失败")
	}
	return ctx.Err()
}

func decryptExternal(f *os.File, pass string) (io.Reader, error) {
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, err
	}
	id.SetMaxWorkFactor(20)
	src, err := age.Decrypt(f, id)
	if err != nil {
		return nil, errors.New("外部主库备份口令错误或文件损坏")
	}
	return src, nil
}

// PrepareExternalTarget is called before the source is asked to stop.
func PrepareExternalTarget(ctx context.Context) (*persist.ExternalTarget, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return persist.OpenExternalTarget(ctx, schema+observeSchema+moduleSchema())
}

func VerifyHandoffTLS(pin, cert, key string) error {
	pair, err := identity.LoadTLS(cert, key)
	if err != nil || identity.Fingerprint(pair.Leaf) != pin {
		return errors.New("请通过 --tls-cert 和 --tls-key 提供与源控制器公钥指纹相同的自有证书和私钥")
	}
	return nil
}

// RestoreExternalBackup is used both after a pinned handoff and by the
// offline recovery command. The caller locks a fresh destination directory.
func RestoreExternalBackup(ctx context.Context, target *persist.ExternalTarget, f *os.File, pass, dir, pin, cert, key string, rev int64) (HandoffRecord, error) {
	var rec HandoffRecord
	src, err := decryptExternal(f, pass)
	if err != nil {
		return rec, err
	}
	dec := json.NewDecoder(src)
	var info externalIdentity
	if err = dec.Decode(&info); err != nil || info.Revision < 0 || len(info.Fingerprint) != 64 || (rev >= 0 && info.Revision != rev) || (pin != "" && info.Fingerprint != pin) {
		return rec, errors.New("主库快照身份或版本不匹配")
	}
	if info.CustomTLS || cert != "" || key != "" {
		if err = VerifyHandoffTLS(info.Fingerprint, cert, key); err != nil {
			return rec, err
		}
	}
	err = target.Restore(ctx, io.MultiReader(dec.Buffered(), src), func(db persist.DB) error {
		c, err := externalCredentials(db)
		if err != nil {
			return err
		}
		pair, err := c.Server.TLS()
		if err != nil || !info.CustomTLS && identity.Fingerprint(pair.Leaf) != info.Fingerprint {
			return errors.New("恢复后的控制器公钥指纹不符")
		}
		cur, err := current(db)
		if err != nil || cur.Revision != info.Revision {
			return fmt.Errorf("恢复后无法核对目录版本 %d", info.Revision)
		}
		d, err := active(db)
		if err != nil || d.Job.ID != "" {
			return errors.New("恢复后的作业状态异常")
		}
		return nil
	})
	if err != nil {
		return rec, err
	}
	if err = target.Publish(ctx, dir); err != nil {
		return rec, err
	}
	rec.Revision, rec.Fingerprint = info.Revision, info.Fingerprint
	return rec, nil
}
