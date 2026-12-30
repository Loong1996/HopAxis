package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBulletinDeveloperSignedSource(t *testing.T) {
	s, _ := fixture(t)
	api := testConsole(t, s)
	admin := api.login(t)
	const get = "GET /bulletins/developer"
	const post = "POST /bulletins/developer"
	pub, priv, e := ed25519.GenerateKey(nil)
	settlementCheck(t, e)
	t.Setenv("HOPAXIS_DEVELOPER_PUBLIC_KEY", hex.EncodeToString(pub))
	path := filepath.Join(t.TempDir(), "source.json")
	t.Setenv("HOPAXIS_DEVELOPER_FEED_FILE", path)
	api.call(t, get, "", 401)
	sign := func(rev int, title string) string {
		v := developerMessage{Schema: "hopaxis-developer/v1", Revision: int64(rev), bulletinText: bulletinText{Title: title, Body: "**维护**", Rich: true, Popup: true, PublishAt: time.Now().Unix() - 30, ExpiresAt: time.Now().Unix() + 1800}}
		data := []byte(accessJSON(v))
		return accessJSON(developerEnvelope{data, ed25519.Sign(priv, data)})
	}
	load := func(rev int, read, bad bool) {
		raw, _ := admin.call(t, get, "", 200)
		state := accessRead[struct {
			Revision    int
			Read        bool
			SourceError bool `json:"source_error"`
		}](t, raw)
		if state.Revision != rev || state.Read != read || state.SourceError != bad {
			t.Fatal(string(raw))
		}
	}
	put := func(raw string, want int) {
		admin.call(t, post, accessJSON(map[string]string{"action": "import", "source": raw}), want)
	}
	settlementCheck(t, os.WriteFile(path, []byte(sign(1, "通知")), 0600))
	load(1, false, false)
	admin.call(t, post, `{"action":"read","revision":1}`, 200)
	load(1, true, false)
	put(sign(1, "替换"), 409)
	put(sign(2, "<img>"), 422)
	forged := accessRead[developerEnvelope](t, []byte(sign(2, "伪造")))
	forged.Payload[4] ^= 1
	put(accessJSON(forged), 422)
	put(sign(2, "修订"), 200)
	load(2, false, true)
	admin.call(t, post, `{"action":"read","revision":1}`, 409)
	settlementCheck(t, os.WriteFile(path, []byte(sign(3, "第三次")), 0600))
	load(3, false, false)
	t.Setenv("HOPAXIS_DEVELOPER_PUBLIC_KEY", strings.Repeat("01", 32))
	raw, _ := admin.call(t, get, "", 200)
	if strings.Contains(string(raw), "第三次") {
		t.Fatal("cached item survived loss of signing trust")
	}
}
