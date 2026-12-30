package control

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"filippo.io/age"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const maxMergeUpload int64 = 1 << 30
const maxMergeManifest int64 = 1 << 20

var mergeLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$`)
var mergeDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type MergeDecision struct {
	Key    string `json:"key"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Reason string `json:"reason,omitempty"`
}
type MergeRequest struct {
	Format      string          `json:"format"`
	Source      string          `json:"source,omitempty"`
	SHA256      string          `json:"sha256,omitempty"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	Passphrase  string          `json:"passphrase,omitempty"`
	Plain       bool            `json:"allow_plain,omitempty"`
	Decisions   []MergeDecision `json:"decisions,omitempty"`
	Preview     string          `json:"preview,omitempty"`
	Confirm     string          `json:"confirm,omitempty"`
	MappingPage int             `json:"mapping_page,omitempty"`
}
type MergeOrigin struct {
	Namespace   string `json:"namespace"`
	Label       string `json:"label,omitempty"`
	Format      string `json:"format"`
	Driver      string `json:"driver,omitempty"`
	Encrypted   bool   `json:"encrypted"`
	SHA256      string `json:"sha256"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
}
type mergeSource struct {
	origin MergeOrigin
	db     *sql.DB
	snap   snapshot
}

func (src *mergeSource) close() {
	if src != nil && src.db != nil {
		src.db.Close()
	}
}
func mergeSQLite(path string, readonly bool) (*sql.DB, error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return nil, e
	}
	u := url.URL{Scheme: "file", Path: abs}
	options := "?_pragma=trusted_schema(OFF)&_pragma=foreign_keys(ON)"
	if readonly {
		options += "&mode=ro&immutable=1&_pragma=query_only(1)"
	} else {
		options += "&mode=rw&_pragma=journal_mode(DELETE)"
	}
	db, e := sql.Open("sqlite", u.String()+options)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
func mergeArchiveStage(ctx context.Context, stage string, src io.Reader) (externalIdentity, string, error) {
	var meta externalIdentity
	dec := json.NewDecoder(src)
	dec.DisallowUnknownFields()
	if e := dec.Decode(&meta); e != nil || meta.Revision < 0 || !mergeDigest.MatchString(meta.Fingerprint) {
		return meta, "", problem(422, "无法核对归档控制器身份或版本")
	}
	db, e := mergeSQLite(stage, false)
	if e != nil {
		return meta, "", e
	}
	defer db.Close()
	if _, e = db.ExecContext(ctx, "CREATE TABLE kv(k TEXT PRIMARY KEY,v BLOB NOT NULL);"+schema+observeSchema+moduleSchema()); e != nil {
		return meta, "", e
	}
	driver, e := persist.ReadMergeArchive(ctx, db, io.MultiReader(dec.Buffered(), src))
	if e != nil {
		return meta, "", problem(422, "外部归档表、编号、摘要或结构校验失败")
	}
	return meta, driver, nil
}

func mergeEncodedReader(r io.Reader, req MergeRequest) (io.Reader, bool, error) {
	b := bufio.NewReader(r)
	header, e := b.Peek(len("age-encryption.org/v1"))
	encrypted := e == nil && bytes.Equal(header, []byte("age-encryption.org/v1"))
	if encrypted {
		if len(req.Passphrase) < 16 || len(req.Passphrase) > 1024 {
			return nil, true, problem(422, "加密备份需要原独立备份口令")
		}
		id, e := age.NewScryptIdentity(req.Passphrase)
		if e != nil {
			return nil, true, problem(422, "备份口令格式无效")
		}
		id.SetMaxWorkFactor(20)
		source, e := age.Decrypt(b, id)
		if e != nil {
			return nil, true, problem(422, "备份口令不正确或数据已损坏")
		}
		return source, true, nil
	}
	if req.Passphrase != "" {
		return nil, false, problem(422, "此文件未使用支持的备份加密格式")
	}
	if req.Format == "backup" && (!req.Plain || req.SHA256 == "") {
		return nil, false, problem(422, "明文控制器备份必须明确确认并提供可信 SHA256")
	}
	return b, false, nil
}
func (s *Server) openMergeSource(ctx context.Context, r io.Reader, req MergeRequest) (*mergeSource, error) {
	if req.Format != "backup" && req.Format != "catalog" || req.Source != "" && !mergeLabel.MatchString(req.Source) || req.Format == "catalog" && (req.Source == "" || req.Fingerprint != "" || req.SHA256 == "") {
		return nil, problem(422, "请选择控制器备份，或为迁移目录提供稳定来源标识和独立摘要")
	}
	if req.SHA256 != "" && !mergeDigest.MatchString(req.SHA256) || req.Fingerprint != "" && !mergeDigest.MatchString(req.Fingerprint) || req.Fingerprint == "" && req.SHA256 == "" {
		return nil, problem(422, "请提供可信来源控制器指纹或文件 SHA256")
	}
	hash := sha256.New()
	input := &io.LimitedReader{R: r, N: maxMergeUpload + 1}
	src, encrypted, e := mergeEncodedReader(io.TeeReader(input, hash), req)
	if e != nil {
		return nil, e
	}
	out := &mergeSource{origin: MergeOrigin{Format: req.Format, Label: req.Source, Encrypted: encrypted}}
	if req.Format == "catalog" {
		limited := &io.LimitedReader{R: src, N: (32 << 20) + 1}
		dec := json.NewDecoder(limited)
		dec.DisallowUnknownFields()
		var catalog *spec.Catalog
		if e = dec.Decode(&catalog); e != nil || catalog == nil || dec.Decode(new(any)) != io.EOF || limited.N <= 0 || len(catalog.Nodes) == 0 {
			return nil, problem(422, "目录 JSON 无效、不含节点或超过 32 MiB")
		}
		out.snap.Catalog = *catalog
		out.origin.Namespace = identity.Hash("catalog/v1/" + req.Source)
	} else {
		temp, e := os.MkdirTemp(s.options.DataDir, ".merge-input-")
		if e != nil {
			return nil, e
		}
		defer os.RemoveAll(temp)
		stage := filepath.Join(temp, "source.db")
		f, e := os.OpenFile(stage, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		source := bufio.NewReader(src)
		start, e := source.Peek(16)
		if e != nil {
			return nil, problem(422, "备份过短或未经完整认证")
		}
		var meta externalIdentity
		if bytes.Equal(start, []byte("SQLite format 3\x00")) {
			n, e := io.Copy(f, source)
			if e != nil || n < 1024 || input.N <= 0 {
				return nil, problem(422, "备份读取或加密尾块认证失败")
			}
			if e = f.Close(); e != nil {
				return nil, e
			}
			out.origin.Driver = "sqlite"
		} else {
			if !encrypted {
				return nil, problem(422, "仅接受 SQLite 控制器快照或加密外部归档")
			}
			if e = f.Close(); e != nil {
				return nil, e
			}
			if meta, out.origin.Driver, e = mergeArchiveStage(ctx, stage, source); e != nil {
				return nil, e
			}
		}
		db, e := mergeSQLite(stage, true)
		if e != nil {
			return nil, e
		}
		success := false
		defer func() {
			if !success {
				db.Close()
			}
		}()
		if e = persist.CheckMergeDatabase(ctx, db); e != nil {
			return nil, problem(422, "备份结构、完整性或外键校验失败")
		}
		credentials, e := externalCredentials(db)
		if e != nil {
			return nil, problem(422, "备份控制器身份无效")
		}
		ca, e := credentials.Root.TLS()
		if e != nil {
			return nil, problem(422, "来源签发身份无效")
		}
		server, e := credentials.Server.TLS()
		if e != nil || !ca.Leaf.IsCA || server.Leaf.CheckSignatureFrom(ca.Leaf) != nil {
			return nil, problem(422, "来源证书不属于该控制器")
		}
		own, e := s.auth.Root.TLS()
		if e != nil {
			return nil, e
		}
		root := identity.Fingerprint(ca.Leaf)
		if root == identity.Fingerprint(own.Leaf) {
			return nil, problem(409, "来源和目标属于同一控制器身份，请使用普通恢复或受控交接")
		}
		out.origin.Namespace = identity.Hash("controller/v1/" + root)
		out.origin.Fingerprint = identity.Fingerprint(server.Leaf)
		if meta.CustomTLS {
			out.origin.Fingerprint = meta.Fingerprint
		}
		if req.Fingerprint != "" && req.Fingerprint != out.origin.Fingerprint && req.Fingerprint != root {
			return nil, problem(409, "来源控制器公钥指纹与独立核对值不同")
		}
		out.snap, e = current(db)
		if e != nil {
			return nil, problem(422, "无法验证来源资源目录或预占关系")
		}
		out.origin.Revision = out.snap.Revision
		if meta.Fingerprint != "" && (meta.Revision != out.snap.Revision || !meta.CustomTLS && meta.Fingerprint != out.origin.Fingerprint) {
			return nil, problem(422, "外部归档身份或版本不一致")
		}
		d, e := active(db)
		if e != nil || d.Job.ID != "" {
			return nil, problem(409, "来源快照仍有未确认下发或回退，请在来源结算完毕后重新备份")
		}
		// The sole immutable SQLite handle outlives the directory entry. A
		// failed or abandoned review never leaves reusable source credentials.
		if e = os.Remove(stage); e != nil {
			return nil, e
		}
		out.db = db
		success = true
	}
	out.origin.SHA256 = hex.EncodeToString(hash.Sum(nil))
	if input.N <= 0 || req.SHA256 != "" && !identity.Matches(req.SHA256, out.origin.SHA256) {
		out.close()
		return nil, problem(409, "文件超出限制或与给定来源摘要不同")
	}
	return out, nil
}
