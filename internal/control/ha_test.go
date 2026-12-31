package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestHAIdentityAndStandaloneGuard(t *testing.T) {
	s, _ := fixture(t)
	p := persist.PrimaryProfile{Driver: "postgres", ID: "installation"}
	o := Options{HAID: "standby-2", DataDir: t.TempDir(), Advertise: "https://127.0.0.1:4443"}
	o.HAPin = clusterPin(p, s.auth.Root.Cert, s.Fingerprint(), o.Advertise)
	b, err := json.Marshal(s.auth)
	if err != nil {
		t.Fatal(err)
	}
	if err = o.ValidateHA(); err != nil {
		t.Fatal(err)
	}
	if err = o.haCheck("127.0.0.1")(p, b); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []persist.PrimaryProfile{{Driver: "mysql", ID: p.ID}, {Driver: "postgres", ID: "different"}} {
		if o.haCheck("127.0.0.1")(wrong, b) == nil {
			t.Fatal("unrelated database was accepted")
		}
	}
	if o.haCheck("unrelated.invalid")(p, b) == nil || o.haCheck("127.0.0.1")(p, []byte("{}")) == nil {
		t.Fatal("failed to verify the panel")
	}
	for _, change := range []func(*Options){
		func(v *Options) { v.HAID = "a/b" }, func(v *Options) { v.HAPin = strings.Repeat("Z", 64) }, func(v *Options) { v.HAID = "" },
		func(v *Options) { v.Password = "unexpected" }, func(v *Options) { v.Advertise = "" }, func(v *Options) { v.UpdateBridge = "/var/tmp" },
	} {
		v := o
		change(&v)
		if v.ValidateHA() == nil {
			t.Fatal("accepted inconsistent configuration")
		}
	}
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	if next, e := Open(o); e == nil {
		next.Close()
		t.Fatal("started on local SQLite")
	}
	if _, err = os.Stat(filepath.Join(o.DataDir, "controller.db")); !os.IsNotExist(err) {
		t.Fatal("created a local primary")
	}
}

func TestHAGuardSharedOperations(t *testing.T) {
	s, _ := fixture(t)
	s.options.HAID = "alpha"
	admin := testConsole(t, s).login(t)
	admin.call(t, "POST /database/test", `{"action":"copy","target":"sqlite"}`, 409)
	admin.call(t, "POST /database/apply", `{"action":"restore","confirm":true}`, 409)
	admin.call(t, "POST /handoff/pair", "{}", 409)
	admin.call(t, "POST /handoff", "{}", 409)
}
