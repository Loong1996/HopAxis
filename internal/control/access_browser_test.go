package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// HOPAXIS_TEST_ACCESS_UI=both uses local, disposable controllers. The browser
// and test resolver never contact a public hostname.
func TestAccessBrowser(t *testing.T) {
	engines := os.Getenv("HOPAXIS_TEST_ACCESS_UI")
	if engines == "" {
		t.Skip("set HOPAXIS_TEST_ACCESS_UI=chromium, webkit or both")
	}
	for _, which := range []string{"chromium", "webkit"} {
		if engines != "both" && engines != which {
			continue
		}
		t.Run(which, func(t *testing.T) {
			s, c := fixture(t)
			setAccessResolver(s, &accessResolver{})
			for _, id := range []string{"first", "second"} {
				c.Templates = append(c.Templates, spec.Template{ID: id, Name: "入口 " + id, Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}})
			}
			submit(t, s, c, 1)
			if err := s.db.Update(func(tx *sql.Tx) error {
				_, err := commerceCreate(tx, "trial@access.test", []byte("fixture"), "")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			web := testConsole(t, s).login(t)
			b, _ := json.Marshal([]string{strings.TrimSuffix(web.base, "/api/v2"), web.cookie.Value})
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "python3", "-B", "../../scripts/test_access_browser.py", which)
			cmd.Stdin = bytes.NewReader(b)
			out, e := cmd.CombinedOutput()
			if e != nil {
				t.Fatalf("access UI %v\n%s", e, out)
			}
			t.Log(string(out))
		})
	}
}
