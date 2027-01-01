package control

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const developerKey = "bulletins/developer/v1"
const developerLimit = 48 << 10

type developerEnvelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}
type developerMessage struct {
	Schema   string `json:"schema"`
	Revision int64  `json:"revision"`
	bulletinText
}
type developerStore struct {
	Envelope developerEnvelope
	Revision int64
	Read     int64
}

func developerParse(raw []byte, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return len(raw) <= developerLimit && dec.Decode(dst) == nil && dec.Decode(&struct{}{}) == io.EOF
}
func verifyDeveloper(env developerEnvelope, key ed25519.PublicKey) (developerMessage, error) {
	var d developerMessage
	if len(key) != ed25519.PublicKeySize || bytes.Equal(key, make([]byte, 32)) || !ed25519.Verify(key, env.Payload, env.Signature) || !developerParse(env.Payload, &d) ||
		d.Schema != "hopaxis-developer/v1" || d.Revision <= 0 || d.Revision > 9007199254740991 || d.PublishAt <= 0 || d.ExpiresAt <= d.PublishAt || d.ExpiresAt > 253402300799 ||
		!bulletinPlain(d.Title, 100, false) || !bulletinPlain(d.Body, 4000, true) || d.Release != "" && !spec.ValidVersion(d.Release) {
		return developerMessage{}, problem(422, "开发者公告签名或内容无效，请核对预置公钥、格式和有效期")
	}
	return d, nil
}
func readDeveloperFile(path string) ([]byte, error) {
	invalid := problem(422, "离线源不可读，请核对本机公告文件及大小")
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > developerLimit {
		return nil, invalid
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, invalid
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, developerLimit+1))
	if e != nil || len(data) > developerLimit {
		return nil, invalid
	}
	return data, nil
}
func init() {
	register(module{App: "bulletins", Routes: func(s *Server, m *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			s.adminRoute(m, method+" /bulletins/developer", s.developerBulletin)
		}
	}})
}
func (s *Server) developerBulletin(r *http.Request) (any, error) {
	var in struct {
		Action   string `json:"action"`
		Revision int64  `json:"revision"`
		Source   string `json:"source"`
	}
	if e := bulletinRequest(r, &in, 64<<10); e != nil {
		return nil, e
	}
	key, keyErr := hex.DecodeString(os.Getenv("HOPAXIS_DEVELOPER_PUBLIC_KEY"))
	if keyErr != nil || bytes.Equal(key, make([]byte, 32)) {
		key = nil
	}
	path := os.Getenv("HOPAXIS_DEVELOPER_FEED_FILE")
	web := s.setting("developer")
	payload := ""
	if k, ok := web.parsed.([]byte); ok {
		key = k
		path = ""
		payload = web.Rows[0]["file"]
	}
	out := map[string]any{"configured": len(key) == 32, "linked": path != "" || payload != "", "current": s.options.Version}
	if len(key) != 32 {
		if r.Method == "POST" {
			return nil, problem(403, "请先在功能开关设置开发者公告来源")
		}
		return out, nil
	}
	out["fingerprint"] = identity.Hash(string(key))[:16]
	var incoming developerEnvelope
	var issue error
	switch {
	case r.Method == "GET" && payload != "":
		if !developerParse([]byte(payload), &incoming) {
			issue = problem(422, "公告文件格式错误")
		}
	case r.Method == "GET" && path != "":
		var raw []byte
		raw, issue = readDeveloperFile(path)
		if issue == nil && !developerParse(raw, &incoming) {
			issue = problem(422, "公告文件格式错误")
		}
	case r.Method == "POST" && in.Action == "import":
		if !developerParse([]byte(in.Source), &incoming) {
			return nil, problem(422, "请导入签名公告 JSON 文件")
		}
	case r.Method == "POST" && in.Action != "read":
		return nil, problem(400, "不支持此操作")
	}
	var next developerMessage
	if issue == nil && (r.Method == "GET" && (path != "" || payload != "") || in.Action == "import") {
		next, issue = verifyDeveloper(incoming, key)
	}
	if issue != nil && r.Method == "POST" {
		return nil, issue
	}
	e := s.db.Update(func(tx *sql.Tx) error {
		var b developerStore
		if e := tgLoad(tx, developerKey, &b); e != nil {
			return e
		}
		if next.Revision > 0 {
			if next.Revision < b.Revision || next.Revision == b.Revision && !bytes.Equal(incoming.Signature, b.Envelope.Signature) {
				issue = problem(409, "公告修订号须严格递增")
				if r.Method == "POST" {
					return issue
				}
			} else if next.Revision > b.Revision {
				b.Revision = next.Revision
				b.Envelope = incoming
				if e := persist.Save(tx, developerKey, b); e != nil {
					return e
				}
				actor := "system"
				if r.Method == "POST" {
					actor = "admin"
				}
				if e := audit(tx, actor, "developer_import", memberHash(next)); e != nil {
					return e
				}
			}
		}
		out["source_error"] = issue != nil
		out["revision"] = b.Revision
		if b.Revision == 0 && r.Method == "GET" {
			return nil
		}
		// Reverify on every read, including after an offline key change or restore.
		d, e := verifyDeveloper(b.Envelope, key)
		if e != nil || d.Revision != b.Revision {
			if r.Method == "GET" {
				out["source_error"] = true
				return nil
			}
			return problem(409, "已保存公告无法验签")
		}
		now := time.Now().Unix()
		active := d.PublishAt <= now && now < d.ExpiresAt && (d.Release == "" || d.Release == s.options.Version)
		if in.Action == "read" {
			if !active || in.Revision != d.Revision {
				return problem(409, "公告版本或有效期已变化")
			}
			b.Read = d.Revision
			if e = persist.Save(tx, developerKey, b); e != nil {
				return e
			}
			return audit(tx, "admin", "developer_read", memberHash(d))
		}
		out["active"] = active
		out["read"] = b.Read == d.Revision
		out["item"] = d
		return nil
	})
	return out, e
}
