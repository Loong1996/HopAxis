package federation

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"golang.org/x/oauth2"
)

func TestOnlyPrivateSettings(t *testing.T) {
	if p, e := Load(""); e != nil || len(p) != 0 {
		t.Fatal("default must be disabled")
	}
	f := filepath.Join(t.TempDir(), "cfg")
	if e := os.WriteFile(f, []byte(`{"origin":"https://panel.example.test","google":{"client_id":"test","client_secret":"x"},"telegram":{"client_id":"42","client_secret":"y"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := Load(f)
	if e != nil || len(p) != 2 {
		t.Fatal(e)
	}
	for id, provider := range p {
		u, _ := url.Parse(provider.Authorization("state", "nonce", oauth2.GenerateVerifier()))
		q := u.Query()
		if q.Get("state") != "state" || q.Get("nonce") != "nonce" || q.Get("code_challenge_method") != "S256" || q.Get("scope") != "openid" || q.Get("redirect_uri") != "https://panel.example.test"+Path+"callback/"+id || q.Get("client_secret") != "" {
			t.Fatal("bad request or secret disclosure")
		}
	}
	if e = os.Chmod(f, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = Load(f); e == nil {
		t.Fatal("accepted public credentials")
	}
}

func TestOIDCWithLocalProvider(t *testing.T) {
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	signer, e := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "test"))
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"google", "telegram"} {
		t.Run(id, func(t *testing.T) {
			verifier := oauth2.GenerateVerifier()
			style := oauth2.AuthStyleInParams
			if id == "telegram" {
				style = oauth2.AuthStyleInHeader
			}
			doc := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"}}}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(doc)
			})
			mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
				if r.FormValue("code_verifier") != verifier || r.FormValue("client_id") != "test" {
					t.Error("PKCE or client ID missing")
				}
				if id == "telegram" {
					u, p, ok := r.BasicAuth()
					if !ok || u != "test" || p != "secret" {
						t.Error("Basic auth missing")
					}
				} else if r.FormValue("client_secret") != "secret" {
					t.Error("missing credential")
				}
				now := time.Now().Unix()
				claims := map[string]any{"iss": "https://provider.example.test", "aud": "test", "sub": "123", "iat": now, "exp": now + 300, "nonce": "nonce"}
				switch r.FormValue("code") {
				case "gmail", "workspace", "unverified", "arbitrary", "hd-mismatch":
					scenario := r.FormValue("code")
					claims["email"] = "user@example.test"
					claims["email_verified"] = scenario != "unverified"
					if scenario == "workspace" {
						claims["hd"] = "example.test"
					}
					if scenario == "hd-mismatch" {
						claims["hd"] = "other.test"
					}
					if scenario == "gmail" || scenario == "unverified" {
						claims["email"] = "MixedCase@gmail.com"
					}
				case "wrong-issuer":
					claims["iss"] = "another"
				case "wrong-audience":
					claims["aud"] = "other"
				case "expired":
					claims["exp"] = now - 1
				case "future":
					claims["iat"] = now + 350
				case "wrong-azp":
					claims["azp"] = "other"
				case "missing-nonce":
					delete(claims, "nonce")
				case "wrong-nonce":
					claims["nonce"] = "x"
				case "missing-subject":
					delete(claims, "sub")
				}
				raw, e := jwt.Signed(signer).Claims(claims).Serialize()
				if e != nil {
					t.Error(e)
				}
				if r.FormValue("code") == "bad-signature" {
					raw = raw[:len(raw)-8] + "invalidx"
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "local", "id_token": raw, "token_type": "Bearer"})
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			p := newProvider(id, "https://panel.example.test", credentials{"test", "secret"}, "https://provider.example.test", server.URL+"/auth", server.URL+"/token", server.URL+"/keys", style)
			if id == "google" {
				u, _ := url.Parse(p.RegistrationAuthorization("s", "n", verifier))
				if u.Query().Get("scope") != "openid email" {
					t.Fatal("missing registration email scope")
				}
			} else if p.RegistrationAuthorization("s", "n", verifier) != "" {
				t.Fatal("untrusted signup issuer")
			}
			for _, code := range []string{"gmail", "workspace", "unverified", "arbitrary", "hd-mismatch", "wrong-nonce", "wrong-issuer"} {
				sub, email, err := p.Proof(context.Background(), code, "nonce", verifier, true)
				ok := id == "google" && (code == "gmail" || code == "workspace")
				if ok && (err != nil || sub != "123" || email == "" || code == "gmail" && email != "mixedcase@gmail.com") || !ok && (err == nil || sub != "" || email != "") {
					t.Fatal("invalid signup proof", id, code)
				}
			}
			for _, code := range []string{"ok", "wrong-issuer", "wrong-audience", "expired", "future", "wrong-azp", "missing-nonce", "wrong-nonce", "missing-subject", "bad-signature"} {
				sub, e := p.Subject(context.Background(), code, "nonce", verifier)
				if code == "ok" {
					if e != nil || sub != "123" {
						t.Fatalf("valid exchange rejected: %v", e)
					}
				} else if e == nil || sub != "" {
					t.Fatalf("invalid exchange accepted: %s", code)
				}
			}
		})
	}
}
