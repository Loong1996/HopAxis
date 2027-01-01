package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestAssistantV24Browser(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_ASSISTANT_UI") != "1" {
		t.Skip("needs local Playwright WebKit")
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Error("unexpected provider request")
		}
		fmt.Fprint(w, `{"data":[{"id":"my-model"}]}`)
	}))
	defer mock.Close()
	t.Setenv("HOPAXIS_AI_ENDPOINT", "")
	t.Setenv("HOPAXIS_AI_PROFILES", fmt.Sprintf(`[{"id":"MOCK","endpoint":"%s/v1/chat/completions","model":"initial"}]`, mock.URL))
	t.Setenv("HOPAXIS_AI_KEY_MOCK", "")
	t.Setenv("HOPAXIS_MCP_TOKEN", "")
	f := newSettlementSite(t)
	useGuide(t, f.Server)
	admin := testConsole(t, f.Server).login(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", selfBrowserStart+`
    page.set_viewport_size(dict(width=390,height=844))
    page.goto(origin+'/admin#assistant',wait_until='networkidle')
    def click(name):
        loc('[data-do="'+name+'"]').first.click()
    def proceed():
        loc('#sheet button[type=submit]').click()
    click('assistant-settings')
    click('assistant-profile-edit')
    click('assistant-discover')
    proceed()
    expect(loc('#assistant-models option')).to_have_count(1)
    loc('#sheet [name=model]').fill('my-model')
    loc('[name=temperature]').fill('0.4')
    loc('[name=max_tokens]').fill('600')
    proceed()
    expect(loc('#sheet')).to_contain_text('my-model')
    proceed()
    expect(loc('#sheet [name=enabled]')).not_to_be_checked()
    loc('#sheet [name=hopaxis_rules]').check()
    proceed()
    submit()
    click('assistant-settings')
    click('assistant-clients')
    click('assistant-client-create')
    loc('#sheet [name=name]').fill('工作站')
    loc('#sheet [name=hopaxis_rules]').check()
    proceed()
    expect(loc('#sheet')).to_contain_text('确认签发')
    proceed()
    expect(loc('#assistant-mcp-new')).to_be_visible()
    assert loc('#assistant-mcp-new').input_value().startswith('hamcp_')
    click('assistant-clients')
    expect(loc('#assistant-mcp-new')).to_have_count(0)
    expect(loc('.assistant-client')).to_contain_text('工作站')
    assert not loc('#sheet').get_by_text('hamcp_').count()
    click('assistant-client-revoke')
    proceed()
    expect(loc('#sheet')).to_contain_text('尚未签发')
    click('close')
    click('guide-open')
    loc('[data-guide=insert][data-value=create-plan]').click()
    proceed()
    expect(loc('#guide-flow')).to_have_attribute('data-stage','asking')
    loc('#sheet [name=answer]').fill('本地测试')
    proceed()
    loc('[data-guide=choice]').first.click()
    loc('[data-guide=choice]').first.click()
    for key,value in [('每期多少天','7'),('每期价格','120'),('库存','3')]:
        expect(loc('#guide-flow')).to_contain_text(key)
        loc('#sheet [name=answer]').fill(value)
        proceed()
    expect(loc('#guide-flow')).to_have_attribute('data-stage','review')
    assert page.evaluate("document.querySelector('.sheet-body').scrollWidth<=document.querySelector('.sheet-body').clientWidth+1")
    loc('#sheet [name=confirm]').check()
    proceed()
    expect(loc('#guide-flow')).to_have_attribute('data-stage','completed')
    browser.close()
`)
	input, _ := json.Marshal([]string{strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value, "unused"})
	cmd.Stdin = strings.NewReader(string(input))
	if output, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%v: %s", e, output)
	}
}
