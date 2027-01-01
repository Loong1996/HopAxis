package control

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func primarySettingsBody(version int64, items ...settingRow) string {
	rows := []any{}
	for _, r := range items {
		rows = append(rows, map[string]any{"previous": 0, "values": r})
	}
	return databaseJSON(map[string]any{"revision": version, "rows": rows, "reset": len(items) == 0, "password": adminTestPass, "confirm": true})
}

func databaseWebRow(alias, driver, port, user, key string) settingRow {
	return settingRow{"name": alias, "driver": driver, "host": "127.0.0.1", "port": port, "database": "hopaxis_console", "user": user, "password": key, "loopback_plain": "1"}
}

const profilePath = "POST /console-settings/db-profiles"

func TestDatabaseWebProfiles(t *testing.T) {
	selectFixtureStore(t)
	s, _ := fixture(t)
	api := testConsole(t, s)
	admin := api.login(t)
	const pass = "test-only-web-rds-key"
	row := databaseWebRow("db1", "mysql", "33306", "test_user", pass)
	body := primarySettingsBody(0, row)
	api.call(t, profilePath, body, 401)
	admin.call(t, profilePath, strings.Replace(body, adminTestPass, "bad", 1), 403)
	admin.call(t, profilePath, strings.Replace(body, "127.0.0.1", "db.example.org", 1), 422)
	admin.call(t, profilePath, strings.Replace(body, "127.0.0.1", "/tmp/other.sock", 1), 422)
	admin.call(t, profilePath, strings.Replace(body, `"host":`, `"dsn":"../../private","host":`, 1), 422)
	raw, _ := admin.call(t, profilePath, body, 200)
	var reply struct{ Revision int64 }
	if json.Unmarshal(raw, &reply) != nil || reply.Revision == 0 || bytes.Contains(raw, []byte(pass)) {
		t.Fatal("profile settings")
	}
	health, _ := admin.call(t, "GET /database/health", "", 200)
	if !strings.Contains(string(health), "web:db1.mysql") || strings.Contains(string(health), pass) || strings.Contains(string(health), "test_user") {
		t.Fatal("unredacted health")
	}
	var stored settingsBook
	settlementCheck(t, persist.Load(s.db, consoleSettingsKey, &stored))
	if strings.Contains(databaseJSON(stored), pass) {
		t.Fatal("unencrypted web settings")
	}
	if _, e := os.Lstat(filepath.Join(s.options.DataDir, "database-private")); !os.IsNotExist(e) {
		t.Fatal("save created boot credentials")
	}
	if _, e := os.Lstat(filepath.Join(s.options.DataDir, "database-targets")); !os.IsNotExist(e) {
		t.Fatal("browser settings wrote DSN files")
	}
	delete(row, "password")
	row["host"] = "127.0.0.2"
	admin.call(t, profilePath, databaseJSON(map[string]any{"revision": reply.Revision, "rows": []any{map[string]any{"previous": 1, "values": row, "keep": []string{"password"}}}, "password": adminTestPass, "confirm": true}), 422)
	admin.call(t, "POST /database/test", `{"target":"web:other.mysql","action":"copy"}`, 409)
	raw, _ = admin.call(t, "POST /database/test", `{"target":"sqlite","action":"copy"}`, 200)
	var ticket struct{ Ticket string }
	settlementCheck(t, json.Unmarshal(raw, &ticket))
	admin.call(t, profilePath, primarySettingsBody(reply.Revision), 200)
	admin.call(t, "POST /database/apply", databaseJSON(map[string]any{"action": "copy", "target": "sqlite", "ticket": ticket.Ticket, "password": adminTestPass, "confirm": true}), 409)
}

func TestDatabaseSwitchWebDocker(t *testing.T) {
	key := os.Getenv("HOPAXIS_SWITCH_FIXTURE")
	if !regexp.MustCompile("^[0-9a-f]{40}$").MatchString(key) {
		t.Skip("requires disposable loopback databases")
	}
	selectFixtureStore(t)
	s, _ := fixture(t)
	save := testConsole(t, s).login(t)
	my := databaseWebRow("alpha", "mysql", os.Getenv("HOPAXIS_SWITCH_MYSQL"), "root", key)
	pg := databaseWebRow("beta", "postgres", os.Getenv("HOPAXIS_SWITCH_POSTGRES"), "hopaxis_test", key)
	for _, v := range []string{my["port"], pg["port"]} {
		if !regexp.MustCompile("^[0-9]{4,5}$").MatchString(v) {
			t.Fatal("invalid fixture port")
		}
	}
	raw, _ := save.call(t, profilePath, primarySettingsBody(0, my, pg), 200)
	var result struct{ Revision int64 }
	settlementCheck(t, json.Unmarshal(raw, &result))
	for _, name := range []string{"web:alpha.mysql", "web:beta.postgres", "sqlite"} {
		t.Log("switch", name)
		s = reopenPrimary(t, s, testConsole(t, s).login(t), name, nil)
		admin := testConsole(t, s).login(t)
		b, _ := admin.call(t, "GET /database/health", "", 200)
		if bytes.Contains(b, []byte(key)) || !bytes.Contains(b, []byte(`"code":"ok"`)) {
			t.Fatal("health")
		}
		m, e := os.ReadFile(filepath.Join(s.options.DataDir, "controller.db.primary"))
		if e != nil || bytes.Contains(m, []byte(key)) || bytes.Contains(m, []byte("127.0.0.1")) {
			t.Fatal("local primary binding")
		}
		if name != "sqlite" {
			if !bytes.Contains(m, []byte("enc1.")) {
				t.Fatal("missing sealed credential")
			}
			admin.call(t, profilePath, primarySettingsBody(result.Revision), 409)
		} else {
			admin.call(t, profilePath, primarySettingsBody(result.Revision), 200)
		}
	}
}
