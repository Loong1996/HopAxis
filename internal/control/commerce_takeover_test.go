package control

import (
	"bytes"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestPortalConcurrentTakeover(t *testing.T) {
	h := accessFixture(t)
	const email = "single-session@example.test"
	user := h.customer(t, email)
	h.config.SingleSession = true
	h.save(t)
	previous := h.loginCustomer(t, email)
	// Simulate a desktop and mobile login racing on two persistent HTTPS
	// connections. Both may authenticate, but only the final commit survives.
	var wait sync.WaitGroup
	start := make(chan struct{})
	sessions := make([]webClient, 2)
	for n := range sessions {
		c := testConsole(t, h.Server)
		wait.Go(func() {
			<-start
			body := []byte(accessJSON(commerceLogin{Email: email, Password: accessPassword}))
			req, err := http.NewRequestWithContext(t.Context(), "POST", c.base+"/portal/login", bytes.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			response, err := c.http.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if response.StatusCode != 200 {
				t.Error("login failed", response.StatusCode)
				return
			}
			for _, cookie := range response.Cookies() {
				if cookie.Name == commerceCookie {
					c.cookie = cookie
				}
			}
			sessions[n] = c
		})
	}
	close(start)
	wait.Wait()
	if t.Failed() {
		return
	}
	previous.call(t, "GET /portal/state", "", 401)
	var retained int64
	for _, c := range sessions {
		if c.cookie == nil {
			t.Fatal("missing customer session")
		}
		alive := h.observedNumber(t, "SELECT COUNT(*) FROM commerce_sessions WHERE account=? AND digest=?", user, identity.Hash(c.cookie.Value))
		retained += alive
		want := 401
		if alive == 1 {
			want = 200
		}
		c.call(t, "GET /portal/state", "", want)
		if alive == 0 {
			c.call(t, "POST /portal/action", accessJSON(voucherRedeem(user, "invalid-unsubmitted-code")), 401)
		}
	}
	if retained != 1 {
		t.Fatal("number of surviving logins", retained)
	}
	total := h.observedNumber(t, "SELECT COUNT(*) FROM commerce_sessions WHERE account=?", user)
	if total != 1 {
		t.Fatal("noncanonical sessions survived", total)
	}
	t.Log("two successful concurrent authentications, one surviving session. Both the old saved cookie and losing connection were rejected")
}
