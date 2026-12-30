package updatecenter

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestReleaseHistorySources(t *testing.T) {
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	var called int
	payload := `{"tag_name":"v2.10.0","history":[{"tag_name":"v2.4.1","android_unsigned":true},{"tag_name":"v2.4.1"},{"tag_name":"v2.4.2","draft":true},{"tag_name":"v2.4.5","prerelease":true}]}`
	rt := webStub(func(r *http.Request) (*http.Response, error) {
		called++
		return &http.Response{Request: r, StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	if _, e := history(t.Context(), "", 1, rt); e == nil || called != 0 {
		t.Fatal("mirror-only leak")
	}
	t.Setenv("HOPAXIS_UPDATE_INDEX", "https://mirror.invalid/index")
	page, e := history(t.Context(), "", 1, rt)
	if e != nil || len(page.Releases) != 2 || page.Releases[0].Version != "v2.10.0" || page.Releases[1].AndroidUnsigned {
		t.Fatal(page, e)
	}
	t.Setenv("HOPAXIS_UPDATE_INDEX", "")
	t.Setenv("HOPAXIS_MIRROR_ONLY", "0")
	payload = `[{"tag_name":"v2.3.0","body":"v2.3.0"},{"tag_name":"latest"}]`
	if page, e = history(t.Context(), "", 2, rt); e != nil || len(page.Releases) != 1 || page.Page != 2 {
		t.Fatal(page, e)
	}
}
func TestTargetRollbackKeepsFallback(t *testing.T) {
	h, rt := testHost(t)
	rt.active = artifact{"v2.4.0", "v2.4.0"}
	rt.bad = "v2.2.1"
	defer runTestHost(t, h)()
	id := testRequest(t, h, "downgrade", "v2.3.0")
	replyToHost(t, h, Prepare, nil)
	replyToHost(t, h, Switch, nil)
	assertOutcome(t, h, id, "succeeded", "v2.3.0", "v2.4.0")
	id = testRequest(t, h, "downgrade", "v2.2.1")
	replyToHost(t, h, Prepare, nil)
	replyToHost(t, h, Recover, nil)
	assertOutcome(t, h, id, "reverted", "v2.3.0", "v2.4.0")
}
