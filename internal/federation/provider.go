// Package federation verifies external identities. It has no access to local
// accounts or sessions. Only explicit Google signup requests an authoritative
// verified email. Normal login needs only the stable provider subject.
package federation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type credentials struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}
type settings struct {
	Origin   string       `json:"origin"`
	Google   *credentials `json:"google"`
	Telegram *credentials `json:"telegram"`
}

type Provider struct {
	ID       string
	Origin   string
	config   oauth2.Config
	verifier *oidc.IDTokenVerifier
	client   *http.Client
}

const Path = "/api/v2/portal/federation/"
const Invalid = "第三方身份验证失败，请重新授权。"

// Load accepts no administrator-supplied identity or JWKS endpoints. An origin
// is explicit so that a Host or forwarded header cannot change redirect_uri.
func Load(path string) (map[string]*Provider, error) {
	out := make(map[string]*Provider)
	if path == "" {
		return out, nil
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, errors.New("无法读取第三方登录配置")
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 32768 {
		return nil, errors.New("第三方登录配置必须为私有文件（0400 或 0600）")
	}
	return Decode(f)
}

// Decode applies identical client and origin validation to panel-managed
// credentials. All identity-provider endpoints remain fixed.
func Decode(r io.Reader) (map[string]*Provider, error) {
	out := make(map[string]*Provider)
	var cfg settings
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cfg) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("第三方登录配置格式错误")
	}
	origin, e := url.Parse(cfg.Origin)
	if e != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || origin.RequestURI() != "/" || origin.Fragment != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Opaque != "" || strings.ContainsAny(cfg.Origin, "#?\\") {
		return nil, errors.New("第三方登录 origin 应为不含路径的 HTTPS 源站")
	}
	cfg.Origin = "https://" + origin.Host
	for kind, c := range map[string]*credentials{"google": cfg.Google, "telegram": cfg.Telegram} {
		if c == nil {
			continue
		}
		if c.ClientID == "" || c.ClientSecret == "" || strings.ContainsAny(c.ClientID+c.ClientSecret, "\t\r\n ") {
			return nil, errors.New("请核对第三方客户端 ID 和密钥")
		}
		var p *Provider
		if kind == "google" {
			p = newProvider(kind, cfg.Origin, *c, "https://accounts.google.com", "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "https://www.googleapis.com/oauth2/v3/certs", oauth2.AuthStyleInParams)
		} else {
			p = newProvider(kind, cfg.Origin, *c, "https://oauth.telegram.org", "https://oauth.telegram.org/auth", "https://oauth.telegram.org/token", "https://oauth.telegram.org/.well-known/jwks.json", oauth2.AuthStyleInHeader)
		}
		out[kind] = p
	}
	return out, nil
}
func newProvider(kind, origin string, c credentials, issuer, auth, token, jwks string, style oauth2.AuthStyle) *Provider {
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cfg := oauth2.Config{
		ClientID: c.ClientID, ClientSecret: c.ClientSecret, Scopes: []string{oidc.ScopeOpenID}, RedirectURL: origin + Path + "callback/" + kind,
		Endpoint: oauth2.Endpoint{AuthURL: auth, TokenURL: token, AuthStyle: style},
	}
	keyset := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), jwks)
	verifier := oidc.NewVerifier(issuer, keyset, &oidc.Config{ClientID: c.ClientID, SupportedSigningAlgs: []string{"RS256"}})
	return &Provider{kind, origin, cfg, verifier, client}
}
func (p *Provider) Authorization(state, nonce, pkce string) string {
	return p.config.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(pkce))
}

// RegistrationAuthorization requests email only with explicit consent to
// create a new customer. Existing links always use the original openid scope.
func (p *Provider) RegistrationAuthorization(state, nonce, pkce string) string {
	if p.ID != "google" {
		return ""
	}
	return p.config.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(pkce), oauth2.SetAuthURLParam("scope", "openid email"))
}

func (p *Provider) Subject(ctx context.Context, code, nonce, pkce string) (string, error) {
	sub, _, err := p.Proof(ctx, code, nonce, pkce, false)
	return sub, err
}

func (p *Provider) Proof(ctx context.Context, code, nonce, pkce string, register bool) (string, string, error) {
	deny := errors.New(Invalid)
	if code == "" || len(code) > 4096 || nonce == "" || pkce == "" {
		return "", "", deny
	}
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, p.client), 14*time.Second)
	defer cancel()
	opts := []oauth2.AuthCodeOption{oauth2.VerifierOption(pkce)}
	if p.ID == "telegram" {
		opts = append(opts, oauth2.SetAuthURLParam("client_id", p.config.ClientID))
	}
	token, e := p.config.Exchange(ctx, code, opts...)
	if e != nil {
		return "", "", deny
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || len(raw) > 32768 {
		return "", "", deny
	}
	id, e := p.verifier.Verify(ctx, raw)
	if e != nil || id.Nonce != nonce || id.Subject == "" || len(id.Subject) > 255 || strings.ContainsAny(id.Subject, "\x00\n\r") {
		return "", "", deny
	}
	var more struct {
		AuthorizedParty string `json:"azp"`
	}
	if id.Claims(&more) != nil || (len(id.Audience) > 1 || more.AuthorizedParty != "") && more.AuthorizedParty != p.config.ClientID {
		return "", "", deny
	}
	now := time.Now()
	if id.IssuedAt.Before(now.Add(-10*time.Minute)) || id.IssuedAt.After(now.Add(time.Minute)) || !id.Expiry.After(now) {
		return "", "", deny
	}
	if id.AccessTokenHash != "" && id.VerifyAccessToken(token.AccessToken) != nil {
		return "", "", deny
	}
	if !register {
		return id.Subject, "", nil
	}
	var profile struct {
		Email        string `json:"email"`
		Verified     bool   `json:"email_verified"`
		HostedDomain string `json:"hd"`
	}
	if p.ID != "google" || id.Claims(&profile) != nil || !profile.Verified || len(profile.Email) > 254 {
		return "", "", deny
	}
	email := strings.ToLower(profile.Email)
	user, domain, ok := strings.Cut(email, "@")
	if !ok || user == "" || domain == "" || strings.Contains(domain, "@") || domain != "gmail.com" && !strings.EqualFold(profile.HostedDomain, domain) {
		return "", "", deny
	}
	return id.Subject, email, nil
}
