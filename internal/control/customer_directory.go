package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type directoryCustomer struct {
	ID         string `json:"id"`
	Email      string `json:"email"`
	Enabled    bool   `json:"enabled"`
	Cents      int64  `json:"cents"`
	Created    int64  `json:"created"`
	Name       string `json:"name"`
	Note       string `json:"note"`
	BalanceSeq int64  `json:"balance_seq"`
	Subscribed bool   `json:"subscribed,omitempty"`
}
type customerPage struct {
	Items   []directoryCustomer `json:"items"`
	Total   int                 `json:"total"`
	Enabled int                 `json:"enabled"`
	Apps    map[string]bool     `json:"apps,omitempty"`
}

func customerByID(db persist.DB, id string) (directoryCustomer, error) {
	var a directoryCustomer
	err := db.QueryRow("SELECT id,email,enabled,cents,created FROM commerce_accounts WHERE id=?", id).Scan(&a.ID, &a.Email, &a.Enabled, &a.Cents, &a.Created)
	if errors.Is(err, sql.ErrNoRows) {
		err = problem(404, "客户不存在")
	}
	return a, err
}

const directoryQuery = `SELECT a.id,a.email,a.enabled,a.cents,a.created,p.v,COUNT(*) OVER (),SUM(a.enabled) OVER (),
 (SELECT COALESCE(MAX(seq),0) FROM commerce_ledger WHERE account=a.id),
 EXISTS(SELECT 1 FROM commerce_subscriptions WHERE account=a.id AND expires>?)
 FROM commerce_accounts a LEFT JOIN kv p ON p.k='customer/profile/' || a.id
 WHERE (?=0 OR a.enabled=1) AND (?=0 OR a.cents>0)
 AND (?='' OR LOWER(a.id) LIKE ? ESCAPE '!' OR LOWER(a.email) LIKE ? ESCAPE '!'
 OR LOWER(json_extract(CAST(p.v AS TEXT),'$.name')) LIKE ? ESCAPE '!'
 OR LOWER(json_extract(CAST(p.v AS TEXT),'$.note')) LIKE ? ESCAPE '!')
 ORDER BY a.rowid DESC LIMIT ? OFFSET ?`

// Use a single read snapshot for both totals and results. Search strings stay
// out of URLs and are literal even when an email contains SQL wildcards.
func (s *Server) customerDirectory(r *http.Request) (any, error) {
	var in struct {
		Query string   `json:"query"`
		Page  int      `json:"page"`
		Size  int      `json:"size"`
		Scope string   `json:"scope"`
		IDs   []string `json:"ids"`
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 16<<10)
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Query = strings.ToLower(strings.TrimSpace(in.Query))
	if in.Size == 0 {
		in.Size = 25
	}
	if in.Size < 1 || in.Size > 100 || in.Page < 0 || in.Page > 1_000_000 || !profileText(in.Query, 254) || len(in.IDs) > 128 || (in.Scope != "" && in.Scope != "enabled" && in.Scope != "funded") {
		return nil, problem(422, "请核对查询范围、每页数量和页码")
	}
	out := customerPage{Items: []directoryCustomer{}}
	if in.IDs != nil {
		if in.Query != "" || in.Page != 0 {
			return nil, problem(422, "指定 ID 时请勿同时搜索或翻页")
		}
		seen := map[string]bool{}
		err := s.db.Update(func(tx *sql.Tx) error {
			for _, id := range in.IDs {
				if !commerceKey.MatchString(id) || seen[id] {
					return problem(422, "客户 ID 无效或重复")
				}
				seen[id] = true
				a, e := customerByID(tx, id)
				if e != nil {
					return e
				}
				if in.Scope != "" && !a.Enabled || in.Scope == "funded" && a.Cents <= 0 {
					continue
				}
				var p customerProfile
				if e = tgLoad(tx, customerProfileKey+id, &p); e != nil {
					return e
				}
				a.Name = p.Name
				a.Note = p.Note
				out.Items = append(out.Items, a)
				if a.Enabled {
					out.Enabled++
				}
			}
			out.Total = len(out.Items)
			return nil
		})
		return out, err
	}
	pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(in.Query) + "%"
	enabled, funded := 0, 0
	if in.Scope != "" {
		enabled = 1
	}
	if in.Scope == "funded" {
		funded = 1
	}
	out.Apps = s.portalApps()
	rows, err := s.db.Query(directoryQuery, time.Now().Unix(), enabled, funded, in.Query, pattern, pattern, pattern, pattern, in.Size, in.Page*in.Size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a directoryCustomer
		var raw []byte
		if e := rows.Scan(&a.ID, &a.Email, &a.Enabled, &a.Cents, &a.Created, &raw, &out.Total, &out.Enabled, &a.BalanceSeq, &a.Subscribed); e != nil {
			return nil, e
		}
		if raw != nil {
			var p customerProfile
			if e := json.Unmarshal(raw, &p); e != nil {
				return nil, e
			}
			a.Name = p.Name
			a.Note = p.Note
		}
		out.Items = append(out.Items, a)
	}
	return out, rows.Err()
}
