package control

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

const widgetLibraryAPI = "/plugins/widgets/library"

func widgetPin(raw string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) }
func widgetFile(t *testing.T, model bool) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	item := plugins.LiveLook{Character: "Sun", Costume: "Yellow", Model: "sun.png", Assets: []plugins.LiveAsset{{Name: "sun.png", Data: buf.Bytes()}}}
	var runtime string
	if model {
		item.Model = "sun.model3.json"
		item.Assets = append(item.Assets, plugins.LiveAsset{Name: item.Model, Data: []byte(`{"Version":3,"FileReferences":{"Moc":"sun.moc3","Textures":["sun.png"]}}`)}, plugins.LiveAsset{Name: "sun.moc3", Data: []byte("MOC3 test")})
		bridge, e := os.ReadFile("../../scripts/live2d_bridge.js")
		if e != nil {
			t.Fatal(e)
		}
		runtime = "/* HopAxis Cubism4 Pixi6 display0.4 */\nvoid 0\n;\nvoid 0\n;\nvoid 0\n;\n" + string(bridge) + "\n/* end HopAxis preset */\n"
	}
	return accessJSON(plugins.LiveBundle{Format: "hopaxis.live2d.v2", License: "Test only", Looks: []plugins.LiveLook{item}}), runtime
}
func widgetReview(data, runtime string) liveReview {
	cmd := liveReview{Action: "save", Size: int64(len(data)), Bundle: widgetPin(data), Licensed: true, lifecycleApproval: lifecycleApproval{Password: adminTestPass, Confirm: true}}
	if runtime != "" {
		cmd.Runtime = widgetPin(runtime)
		cmd.Reviewed = true
	}
	return cmd
}
func widgetSend(t *testing.T, c webClient, cmd liveReview, data, runtime string, want int) {
	t.Helper()
	cmd.RuntimeSize = int64(len(runtime))
	c.call(t, "POST "+widgetLibraryAPI, accessJSON(cmd)+"\n"+data+runtime, want, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-HopAxis-Library", "2")
	})
}
func widgetState(t *testing.T, c webClient) liveStatus {
	t.Helper()
	raw, _ := c.call(t, "GET "+widgetLibraryAPI, "", 200)
	return accessRead[liveStatus](t, raw)
}
func TestWidgetLibraryPrimaryOnly(t *testing.T) {
	h := accessFixture(t)
	raw, _ := h.admin.call(t, "POST /keys", `{"name":"test","scope":"write"}`, 200)
	writer := h.admin
	writer.token = accessRead[struct{ Token string }](t, raw).Token
	data, _ := widgetFile(t, false)
	cmd := widgetReview(data, "")
	for _, c := range []webClient{writer, h.guest} {
		widgetSend(t, c, cmd, data, "", 403)
	}
	writer.call(t, "GET "+widgetLibraryAPI, "", 403)
	h.guest.call(t, "GET "+widgetLibraryAPI, "", 401)
	h.admin.call(t, "POST "+widgetLibraryAPI, "{}", 415)
	cmd.Password = "bad"
	widgetSend(t, h.admin, cmd, data, "", 403)
	cmd.Password = adminTestPass
	factor := adminFactor{Mode: "enabled", Secret: identity.Random(), LastStep: 1}
	code := factor.issueCodes()[0]
	if e := persist.Save(h.db, adminFactorKey, factor); e != nil {
		t.Fatal(e)
	}
	widgetSend(t, h.admin, cmd, data, "", 403)
	if widgetState(t, h.admin).Stored {
		t.Fatal("rejected library persisted")
	}
	cmd.OTP = code
	widgetSend(t, h.admin, cmd, data, "", 200)
	before := widgetState(t, h.admin)
	if !before.Available || before.Runtime != "" || before.Bundle != widgetPin(data) || len(before.Looks) != 1 || before.Looks[0].Cubism {
		t.Fatal("unexpected library metadata")
	}
	widgetSend(t, h.admin, cmd, data, "", 409)
	cmd.Expected = before.Revision
	widgetSend(t, h.admin, cmd, data, "", 403) // used recovery code
	raw, _ = h.admin.call(t, "GET /audit", "", 200)
	for _, secret := range []string{code, adminTestPass, data, h.options.DataDir} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("audit disclosure")
		}
	}
	dir := h.liveDir(before.Revision)
	entries, e := os.ReadDir(filepath.Dir(dir))
	if e != nil || len(entries) != 1 {
		t.Fatal("unapproved import residue", e)
	}
	if e = os.WriteFile(filepath.Join(dir, "assets"), []byte(data+" "), 0600); e != nil {
		t.Fatal(e)
	}
	h.widgetAssets.current.Store(nil)
	if widgetState(t, h.admin).Available {
		t.Fatal("changed bytes trusted after restart")
	}
}

func TestWidgetLibraryRuntimeChecks(t *testing.T) {
	h := accessFixture(t)
	data, sdk := widgetFile(t, true)
	cmd := widgetReview(data, sdk)
	no := cmd
	no.Reviewed = false
	widgetSend(t, h.admin, no, data, sdk, 422)
	no = cmd
	no.Licensed = false
	widgetSend(t, h.admin, no, data, sdk, 422)
	no = cmd
	no.Bundle = strings.Repeat("0", 64)
	widgetSend(t, h.admin, no, data, sdk, 422)
	no = cmd
	no.Runtime = strings.Repeat("0", 64)
	widgetSend(t, h.admin, no, data, sdk, 422)
	broken := strings.Replace(sdk, "end HopAxis preset", "end other", 1)
	widgetSend(t, h.admin, widgetReview(data, broken), data, broken, 422)
	broken = strings.Replace(sdk, "\n/* end HopAxis preset */", "void 0\n/* end HopAxis preset */", 1)
	widgetSend(t, h.admin, widgetReview(data, broken), data, broken, 422)
	dataPNG, _ := widgetFile(t, false)
	widgetSend(t, h.admin, widgetReview(dataPNG, sdk), dataPNG, sdk, 422)
	other := strings.Replace(data, "sun.png", "../x.js", 1)
	widgetSend(t, h.admin, widgetReview(other, sdk), other, sdk, 422)
	t.Setenv("HOPAXIS_LIVE2D_RUNTIME_SHA256", strings.Repeat("a", 64))
	widgetSend(t, h.admin, cmd, data, sdk, 409)
	t.Setenv("HOPAXIS_LIVE2D_RUNTIME_SHA256", cmd.Runtime)
	widgetSend(t, h.admin, cmd, data, sdk, 200)
	before := widgetState(t, h.admin)
	if !before.Available || before.Runtime != cmd.Runtime || !before.PinRequired || !before.Looks[0].Cubism {
		t.Fatal("missing pinned runtime")
	}
	h.widgetAssets.current.Store(nil)
	t.Setenv("HOPAXIS_LIVE2D_RUNTIME_SHA256", strings.Repeat("a", 64))
	if widgetState(t, h.admin).Available {
		t.Fatal("host pin ignored")
	}
	t.Setenv("HOPAXIS_LIVE2D_RUNTIME_SHA256", cmd.Runtime)
	preset := filepath.Join(t.TempDir(), "runtime")
	if e := os.WriteFile(preset, []byte(sdk), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOPAXIS_LIVE2D_RUNTIME", preset)
	cmd.Expected = before.Revision
	widgetSend(t, h.admin, cmd, data, sdk, 422)
	widgetSend(t, h.admin, cmd, data, "", 200)
	after := widgetState(t, h.admin)
	if !after.HostRuntime || !after.Available || after.Revision == before.Revision {
		t.Fatal("missing host runtime")
	}
	if _, e := os.Stat(h.liveDir(before.Revision)); !os.IsNotExist(e) {
		t.Fatal("obsolete library retained")
	}
	t.Setenv("HOPAXIS_LIVE2D_BUNDLE", "/nonexistent")
	if !widgetState(t, h.admin).Locked {
		t.Fatal("host override allowed")
	}
	remove := liveReview{Action: "remove", Expected: after.Revision, lifecycleApproval: cmd.lifecycleApproval}
	widgetSend(t, h.admin, remove, "", "", 409)
	t.Setenv("HOPAXIS_LIVE2D_BUNDLE", "")
	widgetSend(t, h.admin, remove, "", "", 200)
	if widgetState(t, h.admin).Available {
		t.Fatal("library still active")
	}
	if raw, e := os.ReadFile(preset); e != nil || string(raw) != sdk {
		t.Fatal("removed host preset")
	}
}
func TestWidgetLibraryStreamingProxy(t *testing.T) {
	h := accessFixture(t)
	data, sdk := widgetFile(t, true)
	cmd := widgetReview(data, sdk)
	cmd.RuntimeSize = int64(len(sdk))
	raw := accessJSON(cmd) + "\n" + data + sdk
	stream := func(r *http.Request) {
		r.ContentLength = -1
		r.TransferEncoding = []string{"chunked"}
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-HopAxis-Library", "2")
	}
	h.admin.call(t, "POST "+widgetLibraryAPI, raw+"x", 422, stream)
	h.admin.call(t, "POST "+widgetLibraryAPI, raw, 200, stream)
	if !widgetState(t, h.admin).Available {
		t.Fatal("streamed library unavailable")
	}
}
func TestWidgetLibraryRefusesSymlink(t *testing.T) {
	h := accessFixture(t)
	other := t.TempDir()
	if e := os.Symlink(other, filepath.Join(h.options.DataDir, "widget-library")); e != nil {
		t.Skip(e)
	}
	data, _ := widgetFile(t, false)
	widgetSend(t, h.admin, widgetReview(data, ""), data, "", 409)
	if entries, e := os.ReadDir(other); e != nil || len(entries) != 0 {
		t.Fatal("symlink followed")
	}
}
