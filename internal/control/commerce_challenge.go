package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

type portalChallenge struct {
	Challenge string `json:"challenge,omitempty"`
	Answer    string `json:"answer,omitempty"`
}
type capSite struct {
	webConfigured bool
	Endpoint      string `json:"endpoint"`
	Secret        string `json:"secret"`
}

var capLocation = regexp.MustCompile(`^https://[a-z0-9.-]+(:[0-9]{1,5})?/[A-Za-z0-9_-]{1,128}/$`)

func readCapSite() (capSite, error) {
	var cfg capSite
	failed := problem(503, "Cap 验证服务不可用，请联系管理员")
	path := os.Getenv("HOPAXIS_CAP_FILE")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 8192 {
		return cfg, failed
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &cfg) != nil || !capLocation.MatchString(cfg.Endpoint) || len(cfg.Secret) < 16 || len(cfg.Secret) > 2048 || strings.ContainsAny(cfg.Secret, "\n\r\t ") {
		return capSite{}, failed
	}
	return cfg, nil
}
func (s *Server) authCapAvailable() bool {
	_, err := s.capSettings()
	return err == nil || s.portalAuth.verify != nil
}

func checkCap(ctx context.Context, d *http.Client, cfg capSite, action, answer string) error {
	fail := problem(503, "Cap 服务响应异常，请稍后重试")
	raw, err := json.Marshal(map[string]string{"secret": cfg.Secret, "response": answer, "action": action})
	if err != nil {
		return fail
	}
	request, err := http.NewRequestWithContext(ctx, "POST", cfg.Endpoint+"siteverify", bytes.NewReader(raw))
	if err != nil {
		return fail
	}
	request.Header.Set("Content-Type", "application/json")
	res, err := d.Do(request)
	if err != nil {
		return fail
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	var out struct {
		Success *bool  `json:"success"`
		Action  string `json:"action"`
	}
	if err != nil || len(data) > 16384 || res.StatusCode != 200 && res.StatusCode != 400 || json.Unmarshal(data, &out) != nil || out.Success == nil {
		return fail
	}
	if res.StatusCode != 200 || !*out.Success || out.Action != "" && out.Action != action {
		return problem(403, "请重新完成人机验证")
	}
	return nil
}

func randDigits(n int) (string, error) {
	out := make([]byte, n)
	for i := range out {
		v, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", err
		}
		out[i] = byte('0' + v.Int64())
	}
	return string(out), nil
}

// Draw opaque pixels rather than publishing searchable SVG text, character
// offsets or a data URL. Every request uses a new key, answer and geometry.
func challengeImage(answer string) ([]byte, error) {
	glyphs := [10][7]byte{
		{14, 17, 19, 21, 25, 17, 14}, {4, 12, 4, 4, 4, 4, 14}, {14, 17, 1, 2, 4, 8, 31},
		{30, 1, 1, 14, 1, 1, 30}, {2, 6, 10, 18, 31, 2, 2}, {31, 16, 16, 30, 1, 17, 14},
		{6, 8, 16, 30, 17, 17, 14}, {31, 1, 2, 4, 8, 8, 8}, {14, 17, 17, 14, 17, 17, 14}, {14, 17, 17, 15, 1, 2, 12},
	}
	buf := make([]byte, 470)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 196, 57))
	for y := 0; y < 57; y++ {
		for x := 0; x < 196; x++ {
			canvas.SetRGBA(x, y, color.RGBA{243, 248, 251, 255})
		}
	}
	for i := 60; i < len(buf)-2; i += 3 {
		x, y := int(buf[i])%196, int(buf[i+1])%57
		for n := 0; n < int(buf[i+2])%7; n++ {
			canvas.SetRGBA(x+n, y+n/3, color.RGBA{126, 165, 190, 255})
		}
	}
	for i, v := range []byte(answer) {
		glyph := glyphs[v-'0']
		dx, dy, skew := int(buf[3*i]%6), int(buf[3*i+1]%14), int(buf[3*i+2]%5)-2
		for j := 0; j < 35; j++ {
			for k := 0; k < 25; k++ {
				if glyph[j/5]&(1<<uint(4-k/5)) == 0 {
					continue
				}
				x := 10 + i*36 + k + dx + (j-17)*skew/8
				canvas.SetRGBA(x, 4+j+dy, color.RGBA{byte(8 + dx*5), byte(48 + dy), byte(83 + dy*6), 255})
			}
		}
	}
	var b bytes.Buffer
	err := png.Encode(&b, canvas)
	return b.Bytes(), err
}

func (s *Server) startChallenge(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Purpose string `json:"purpose"`
	}
	if err := portalJSON(w, r, &req); err != nil {
		return nil, err
	}
	p, err := accessPolicy(s.db)
	if err != nil {
		return nil, err
	}
	switch req.Purpose {
	case "register", "signup":
		site, e := commerceConfig(s.db)
		if e != nil {
			return nil, e
		}
		if !site.Registration || !p.RegisterChallenge {
			return nil, problem(409, "未要求注册验证")
		}
	case "login":
		if !s.portalAuth.loginRisk(r, p) {
			return nil, problem(409, "当前登录无需人机验证")
		}
	default:
		return nil, problem(422, "不支持的验证用途")
	}
	if !s.portalAuth.allow("image/"+portalIP(r), 20, time.Minute) {
		return nil, problem(429, "验证刷新过于频繁")
	}
	key := identity.Random()
	browser := portalBrowser(w, r)
	f := portalProof{Purpose: req.Purpose, Browser: browser, Channel: p.Captcha, Expires: time.Now().Unix() + 180, Version: p.Revision}
	switch p.Captcha {
	case "cap":
		if !s.authCapAvailable() {
			return nil, problem(503, "Cap 暂不可用")
		}
		f.Binding = req.Purpose + "." + key
	case "image":
		answer, e := randDigits(5)
		if e != nil {
			return nil, e
		}
		f.Image, e = challengeImage(answer)
		if e != nil {
			return nil, e
		}
		f.Digest = identity.Hash(key + "/" + answer)
	default:
		return nil, problem(409, "人机验证未启用")
	}
	if err = s.portalAuth.issue("captcha/"+key, f); err != nil {
		return nil, err
	}
	return map[string]any{"id": key, "type": p.Captcha, "expires": f.Expires}, nil
}

func (s *Server) verifyChallenge(r *http.Request, p accountPolicy, purpose string, in portalChallenge) error {
	if purpose == "login" && !s.portalAuth.loginRisk(r, p) || (purpose == "register" || purpose == "signup") && !p.RegisterChallenge {
		return nil
	}
	invalid := problem(403, "请刷新并完成人机验证")
	if !commerceKey.MatchString(in.Challenge) || in.Answer == "" || len(in.Answer) > 8192 {
		return invalid
	}
	f, ok := s.portalAuth.lookup("captcha/"+in.Challenge, true)
	if !ok || f.Purpose != purpose || f.Version != p.Revision || f.Channel != p.Captcha ||
		!identity.Matches(f.Browser, browserHash(r, portalBrowserCookie)) {
		return invalid
	}
	if f.Channel == "image" && identity.Matches(f.Digest, identity.Hash(in.Challenge+"/"+in.Answer)) {
		return nil
	}
	if f.Channel != "cap" {
		return invalid
	}
	if s.portalAuth.verify != nil {
		return s.portalAuth.verify(r.Context(), f.Binding, in.Answer)
	}
	cfg, err := s.capSettings()
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if cfg.webConfigured {
		client.Transport = &http.Transport{DialContext: publicSettingsDial, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
	}
	return checkCap(r.Context(), client, cfg, f.Binding, in.Answer)
}

// This response has an opaque, script-only sandbox. The widget never inherits
// a HopAxis document, cookie access or permission to submit or navigate forms.
var capFrame = template.Must(template.New("cap").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="referrer" content="no-referrer">
<title>Cap</title></head><body><cap-widget data-cap-api-endpoint="{{.Endpoint}}" data-cap-action="{{.Action}}" data-cap-worker-count="2"></cap-widget>
<script nonce="{{.Nonce}}">
window.CAP_CSS_NONCE=window.CAP_SCRIPT_NONCE={{.Nonce}};
window.CAP_ISOLATE=true;window.CAP_SILENT=true;window.CAP_DISABLE_WIDGET_REF=true;
window.CAP_CUSTOM_WASM_URL={{.Origin}}+"/assets/cap_wasm_bg.wasm";
window.CAP_CUSTOM_HASHWX_URL={{.Origin}}+"/assets/hashwx.wasm";
window.CAP_PAKO_URL={{.Origin}}+"/assets/pako_inflate.min.js";
const widget=document.querySelector('cap-widget');
function report(token,error){parent.postMessage({id:{{.Key}},token,error},{{.Parent}})}
widget.addEventListener('solve',e=>report(e.detail.token,false));
widget.addEventListener('error',()=>report('',true));
widget.addEventListener('reset',()=>report('',false));
window.addEventListener('load',()=>{if(!customElements.get('cap-widget'))report('',true)});
</script><script nonce="{{.Nonce}}" src="{{.Origin}}/assets/widget.js"></script></body></html>`))

func (s *Server) showChallenge(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("id")
	f, ok := s.portalAuth.lookup("captcha/"+key, false)
	if !ok || !commerceKey.MatchString(key) || f.Channel != r.PathValue("kind") || !identity.Matches(f.Browser, browserHash(r, portalBrowserCookie)) {
		write(w, nil, problem(404, "验证已过期"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if f.Channel == "image" {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(f.Image)
		return
	}
	cfg, err := s.capSettings()
	if err != nil {
		write(w, nil, err)
		return
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || strings.EqualFold(u.Host, r.Host) {
		write(w, nil, problem(503, "请将 Cap 配置为独立站点"))
		return
	}
	origin := "https://" + u.Host
	nonce := identity.Random()
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox allow-scripts; script-src 'nonce-"+nonce+"' 'wasm-unsafe-eval' "+origin+"; worker-src blob:; frame-src 'self' blob:; connect-src "+origin+"; style-src 'nonce-"+nonce+"'; base-uri 'none'; frame-ancestors 'self'; form-action 'none'")
	params := map[string]string{"Endpoint": cfg.Endpoint, "Origin": origin, "Nonce": nonce, "Action": f.Binding, "Key": key, "Parent": "https://" + r.Host}
	if e := capFrame.Execute(w, params); e != nil && !errors.Is(e, context.Canceled) {
		return
	}
}
