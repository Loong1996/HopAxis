package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// RestorePrimary is invoked offline under the empty destination's directory
// lock. The encrypted file's digest and controller pin must be supplied out of
// band. This operation never starts a server or changes a running primary.
func RestorePrimary(ctx context.Context, from, dir, pass, digest, pin, cert, key string) (int64, error) {
	fi, err := os.Lstat(from)
	if err != nil || !fi.Mode().IsRegular() || !databaseSHA.MatchString(digest) || !databaseSHA.MatchString(pin) || len(pass) < 16 || len(pass) > 1024 {
		return 0, errors.New("请检查主库快照文件、口令、可信摘要与原控制器指纹")
	}
	f, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sum, err := archiveChecksum(f)
	if err != nil || sum != digest {
		return 0, errors.New("主库加密快照摘要不符")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	raw, err := decryptExternal(f, pass)
	if err != nil {
		return 0, errors.New("主库快照口令错误或文件损坏")
	}
	dec := json.NewDecoder(raw)
	dec.DisallowUnknownFields()
	var info externalIdentity
	if err = dec.Decode(&info); err != nil || info.Revision < 0 || info.Fingerprint != pin {
		return 0, errors.New("原控制器指纹或主库快照版本不符")
	}
	if info.CustomTLS || cert != "" || key != "" {
		if err = VerifyHandoffTLS(pin, cert, key); err != nil {
			return 0, err
		}
	}
	err = persist.RecoverPrimary(ctx, dir, primarySchema(), io.MultiReader(dec.Buffered(), raw), func(db persist.DB) error {
		c, e := externalCredentials(db)
		if e != nil {
			return e
		}
		pair, e := c.Server.TLS()
		if e != nil || !info.CustomTLS && identity.Fingerprint(pair.Leaf) != pin {
			return errors.New("快照内部身份与可信指纹不一致")
		}
		cur, e := current(db)
		if e != nil || cur.Revision != info.Revision {
			return errors.New("恢复后主库目录版本不一致")
		}
		state, e := active(db)
		if e != nil || state.Job.ID != "" {
			return errors.New("快照作业状态异常")
		}
		if _, e = readAdminFactor(db); e != nil {
			return e
		}
		if _, e = loadSite(db); e != nil {
			return e
		}
		return new(appRegistry).load(db)
	})
	if err != nil {
		return 0, err
	}
	return info.Revision, nil
}
