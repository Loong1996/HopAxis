package control

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestLinuxManagerOfflinePassword(t *testing.T) {
	dir := t.TempDir()
	origin := Options{DataDir: dir, Password: adminTestPass, Version: "dev"}
	s, err := Open(origin)
	if err != nil {
		t.Fatal(err)
	}
	if s.db.External() {
		t.Fatal("external database forbidden")
	}
	factor := adminFactor{Mode: "enabled", LastStep: 1, Secret: "JBSWY3DPEHPK3PXP"}
	codes := factor.issueCodes()
	if err = persist.Save(s.db, adminFactorKey, factor); err != nil {
		t.Fatal(err)
	}
	command := func() error {
		cmd := exec.Command(os.Getenv("TEST_PASSWORD_CLI"), "passwd", "--data", dir)
		cmd.Stdin = strings.NewReader("new-private-test-credential")
		cmd.Env = []string{"TMPDIR=" + os.Getenv("TMPDIR")}
		return cmd.Run()
	}
	if command() == nil {
		t.Fatal("changed a live controller")
	}
	s.Close()
	if err = command(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(origin)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	handler := s.Handler()
	for _, v := range []struct {
		pass, otp string
		want      int
	}{
		{adminTestPass, "", 401},
		{"new-private-test-credential", "", 428},
		{"new-private-test-credential", codes[0], 200},
		{"new-private-test-credential", codes[0], 403},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "https://localhost/api/v2/login", strings.NewReader(strings.Replace(factorCredentials(v.otp), adminTestPass, v.pass, 1)))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, req)
		if w.Code != v.want {
			t.Fatalf("login got %d want %d", w.Code, v.want)
		}
	}
}
