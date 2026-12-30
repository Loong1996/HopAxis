package control

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"image"
	_ "image/jpeg"
	"image/png"
	"math/big"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const (
	customerProfileKey = "customer/profile/"
	customerAvatarKey  = "customer/avatar/"
	maxAvatarBytes     = 128 << 10
	maxAvatarPixels    = 256
	avatarPresets      = 8
)

// Keep the image out of directory queries. A preset replaces the old image
// without resetting today's upload count. Only the administrator sets limits.
type customerProfile struct {
	Version int64  `json:"version"`
	Name    string `json:"name"`
	Note    string `json:"note"`
	Preset  int    `json:"preset"`
	Limit   int    `json:"limit"`
	Day     string `json:"day"`
	Used    int    `json:"used"`
}

type profileView struct {
	customerProfile
	Account string `json:"account"`
	Image   []byte `json:"image,omitempty"`
}

type profileEdit struct {
	Account string `json:"account"`
	Version *int64 `json:"version"`
	Name    string `json:"name"`
	Note    string `json:"note"`
	Avatar  string `json:"avatar"`
	Preset  int    `json:"preset"`
	Image   []byte `json:"image"`
	Limit   *int   `json:"limit"`
}

func profileText(value string, limit int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

func customerAvatar(b []byte) ([]byte, error) {
	invalid := problem(422, "请上传 128 KiB 内、宽高不超过 256 像素的 PNG 或 JPEG")
	if len(b) == 0 || len(b) > maxAvatarBytes {
		return nil, invalid
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || (kind != "png" && kind != "jpeg") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxAvatarPixels || cfg.Height > maxAvatarPixels {
		return nil, invalid
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, invalid
	}
	// Persist only decoded pixels, with no EXIF, embedded links or trailing data.
	var out bytes.Buffer
	if png.Encode(&out, src) != nil || out.Len() > maxAvatarBytes {
		return nil, problem(422, "头像转为 PNG 后超过 128 KiB，请缩小图片")
	}
	return out.Bytes(), nil
}

func readCustomerProfile(db persist.DB, id string) (profileView, error) {
	v := profileView{Account: id, customerProfile: customerProfile{Preset: 1, Limit: 3}}
	if err := tgLoad(db, customerProfileKey+id, &v.customerProfile); err != nil {
		return v, err
	}
	day := time.Now().UTC().Format(time.DateOnly)
	if v.Day != day {
		v.Day = day
		v.Used = 0
	}
	if v.Preset == 0 {
		if err := persist.Load(db, customerAvatarKey+id, &v.Image); err != nil {
			return v, err
		}
	}
	return v, nil
}

func (s *Server) customerProfileHTTP(r *http.Request, admin bool) (any, error) {
	var in profileEdit
	update := r.Method == http.MethodPost
	id := r.URL.Query().Get("account")
	if supportMode(r) != nil || r.Header.Get(supportHeader) != "" || r.Header.Get("Authorization") != "" {
		return nil, problem(403, "不允许代办账户资料")
	}
	if !admin {
		user, err := commercePrincipal(s.db, r)
		if err != nil {
			return nil, err
		}
		if update && !s.portalAuth.allow("customer/profile/"+user, 20, time.Minute) {
			return nil, problem(429, "资料修改过于频繁")
		}
	}
	if update {
		if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
			return nil, problem(415, "需发送 application/json")
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 192<<10)
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		id = in.Account
		if in.Limit != nil && (!admin || *in.Limit < 0 || *in.Limit > 20) {
			return nil, problem(403, "仅管理员可设置每日上传上限 0–20 次")
		}
		in.Name = strings.TrimSpace(in.Name)
		in.Note = strings.TrimSpace(in.Note)
		if in.Version == nil || !profileText(in.Name, 40) || !profileText(in.Note, 160) {
			return nil, problem(422, "请核对资料版本、显示名（40 字内）和展示备注（160 字内）")
		}
		if in.Avatar != "upload" && len(in.Image) > 0 {
			return nil, problem(422, "请选择上传头像")
		}
		if in.Avatar == "upload" {
			image, err := customerAvatar(in.Image)
			if err != nil {
				return nil, err
			}
			in.Image = image
		}
	}
	if !commerceKey.MatchString(id) {
		return nil, problem(400, "请指定客户 ID")
	}
	var view profileView
	err := s.db.Update(func(tx *sql.Tx) error {
		actor := "admin"
		if !admin {
			user, e := commercePrincipal(tx, r)
			if e != nil {
				return e
			}
			if id != user {
				return problem(409, "账户已切换，请刷新")
			}
			actor = "portal:" + id
		} else {
			if _, e := customerByID(tx, id); e != nil {
				return e
			}
		}
		var err error
		view, err = readCustomerProfile(tx, id)
		if err != nil || !update {
			return err
		}
		if view.Version != *in.Version {
			return problem(409, "资料已变更，请刷新")
		}
		if in.Limit != nil {
			view.Limit = *in.Limit
		}
		view.Version++
		view.Name = in.Name
		view.Note = in.Note
		switch in.Avatar {
		case "keep":
		case "preset", "random":
			if in.Avatar == "random" {
				choices := int64(avatarPresets)
				if view.Preset > 0 {
					choices--
				}
				n, e := rand.Int(rand.Reader, big.NewInt(choices))
				if e != nil {
					return e
				}
				in.Preset = 1 + int(n.Int64())
				if in.Preset >= view.Preset && view.Preset > 0 {
					in.Preset++
				}
			}
			if in.Preset < 1 || in.Preset > avatarPresets {
				return problem(422, "请选择预设头像")
			}
			if view.Preset == 0 {
				if _, err = tx.Exec("DELETE FROM kv WHERE k=?", customerAvatarKey+id); err != nil {
					return err
				}
			}
			view.Preset = in.Preset
			view.Image = nil
		case "upload":
			if view.Limit == 0 || view.Used >= view.Limit {
				return problem(429, "头像上传已关闭或今日额度已用完")
			}
			view.Preset = 0
			view.Used++
			view.Image = in.Image
			if err = persist.Save(tx, customerAvatarKey+id, in.Image); err != nil {
				return err
			}
		default:
			return problem(422, "头像操作无效")
		}
		if err = persist.Save(tx, customerProfileKey+id, view.customerProfile); err != nil {
			return err
		}
		return audit(tx, actor, "customer_profile_"+in.Avatar, id)
	})
	return view, err
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, mux *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			mux.HandleFunc(method+" /api/v2/portal/profile", func(w http.ResponseWriter, r *http.Request) {
				out, err := s.customerProfileHTTP(r, false)
				write(w, out, err)
			})
			s.adminRoute(mux, method+" /commerce/profile", func(r *http.Request) (any, error) { return s.customerProfileHTTP(r, true) })
		}
		s.adminRoute(mux, "POST /commerce/directory", s.customerDirectory)
		s.adminRoute(mux, "GET /commerce/customer", s.customerDetails)
		s.adminRoute(mux, "POST /commerce/customer", s.customerOperation)
		s.adminRoute(mux, "POST /commerce/customer/mail", s.customerMail)
	}})
}
