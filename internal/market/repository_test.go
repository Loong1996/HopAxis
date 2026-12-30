package market

import (
	"fmt"
	"strings"
	"testing"
)

func TestPinnedRepositories(t *testing.T) {
	config := fmt.Sprintf(`[{"kind":"plugins","id":"lab","key":"%s","github":"https://github.com/Org/Repo","ref":"main","path":"publish/plugins.tgz"}]`, ExampleSource().Key)
	rows, e := Repositories(config, "plugins")
	if e != nil || len(rows) != 1 || rows[0].URL != "https://raw.githubusercontent.com/Org/Repo/main/publish/plugins.tgz" {
		t.Fatal(rows, e)
	}
	first := rows[0].Candidate(nil)
	if first.Active || !rows[0].Candidate(map[string]string{"lab": first.Pin}).Active {
		t.Fatal(first)
	}
	rows[0].URL += "x"
	if rows[0].Candidate(map[string]string{"lab": first.Pin}).Active {
		t.Fatal("destination replaced")
	}
	for _, bad := range []string{
		strings.Replace(config, "github.com", "github.com.invalid", 1), strings.Replace(config, "Org", "../org", 1),
		strings.Replace(config, "publish", "%2e%2e", 1), strings.Replace(config, "plugins.tgz", "run.sh", 1),
		strings.Replace(config, "main", "../x", 1), strings.Replace(config, "lab", "hopaxis-store", 1),
		strings.Replace(config, `"ref":`, `"url":"https://example.invalid","ref":`, 1),
		strings.Replace(config, `"id":`, `"id":"other","id":`, 1),
	} {
		if _, e = Repositories(bad, "plugins"); e == nil {
			t.Fatal("invalid registry accepted", bad)
		}
	}
}
