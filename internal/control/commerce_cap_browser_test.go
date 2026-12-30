package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// A local protocol fixture, with real TLS on the widget and verifier. It
// emits the documented cap-widget events but never loads a third party.
const capBrowserWidget = `customElements.define('cap-widget',class extends HTMLElement{
 connectedCallback(){
  let isolated=false
  try{void document.cookie}catch{isolated=true}
  const action=this.dataset.capAction
  for(const name of ['error','offline','solve']){
   const b=document.createElement('button')
   b.id=name;b.textContent=name
   b.onclick=()=>{
    if(!isolated||name==='error'){
     this.dispatchEvent(new CustomEvent('error'));return
    }
    this.dispatchEvent(new CustomEvent('solve',{detail:{token:name+'/'+action}}))
   }
   this.appendChild(b)
  }
 }
})`

func TestCommerceCapBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_COMMERCE_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("HOPAXIS_TEST_COMMERCE_UI=webkit|chromium")
	}
	h := accessFixture(t)
	secret := identity.Random() + identity.Random()
	var register, login, offline atomic.Int32
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("portal cookies left the sandbox")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/assets/widget.js":
			if r.Method != "GET" {
				w.WriteHeader(405)
				return
			}
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			_, _ = io.WriteString(w, capBrowserWidget)
		case "/qa-site/siteverify":
			var body map[string]string
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["secret"] != secret {
				t.Error("invalid verifier request")
				w.WriteHeader(400)
				return
			}
			action := body["action"]
			if len(action) > 64 {
				t.Error("action exceeds Cap limit")
			}
			if body["response"] == "offline/"+action {
				offline.Add(1)
				w.WriteHeader(503)
				return
			}
			if body["response"] != "solve/"+action {
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"success":false}`)
				return
			}
			if strings.HasPrefix(action, "register.") {
				register.Add(1)
			} else if strings.HasPrefix(action, "login.") {
				login.Add(1)
			} else {
				t.Error("unexpected action")
			}
			_, _ = fmt.Fprintf(w, `{"success":true,"action":%q}`, action)
		default:
			w.WriteHeader(404)
		}
	}))
	defer site.Close()
	root, e := filepath.Abs("../../bin/next-release/commerce")
	settlementCheck(t, e)
	settlementCheck(t, os.MkdirAll(root, 0700))
	cfg := capSite{Endpoint: strings.Replace(site.URL, "127.0.0.1", "localhost", 1) + "/qa-site/", Secret: secret}
	file := filepath.Join(t.TempDir(), "cap.json")
	settlementCheck(t, os.WriteFile(file, []byte(accessJSON(cfg)), 0600))
	t.Setenv("HOPAXIS_CAP_FILE", file)
	h.portalAuth.verify = func(ctx context.Context, action, token string) error {
		local, e := readCapSite()
		if e != nil || local != cfg {
			return fmt.Errorf("changed Cap site")
		}
		// The verifier client trusts only httptest's private loopback certificate.
		local.Endpoint = site.URL + "/qa-site/"
		return checkCap(ctx, site.Client(), local, action, token)
	}
	h.config.Captcha = "cap"
	h.config.LoginThreshold = 1
	h.config.RegisterChallenge = true
	h.save(t)
	params, _ := json.Marshal([]string{engine, strings.TrimSuffix(h.guest.base, "/api/v2"), strings.TrimSuffix(cfg.Endpoint, "/qa-site/"), root})
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "../commerce/testdata/cap_browser.py")
	cmd.Stdin = bytes.NewReader(params)
	log, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("%v\n%s", e, log)
	}
	if register.Load() != 1 || login.Load() != 1 || offline.Load() != 1 {
		t.Fatal("unexpected verification counts", register.Load(), login.Load(), offline.Load())
	}
	t.Log(string(log))
}
