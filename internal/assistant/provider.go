package assistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Credentials never enter SQLite, browser settings or the operational report.
// The deployment operator fixes the only possible destination. The controller
// administrator explicitly opts in to this exact endpoint and model.
type Provider struct {
	endpoint    string
	model       string
	key         string
	profile     string
	temperature *float64
	maxTokens   int
	secrets     []string
}

var modelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

func FromEnvironment() Provider {
	p := Provider{
		endpoint: os.Getenv("HOPAXIS_AI_ENDPOINT"),
		model:    os.Getenv("HOPAXIS_AI_MODEL"),
		key:      os.Getenv("HOPAXIS_AI_API_KEY"),
	}
	return p.validated()
}

func (p Provider) validated() Provider {
	u, err := url.Parse(p.endpoint)
	if err != nil || len(p.endpoint) > 2048 || u.User != nil || u.Hostname() == "" || strings.ContainsAny(p.endpoint, "?#") || !strings.HasSuffix(u.Path, "/chat/completions") || !modelName.MatchString(p.model) {
		return Provider{}
	}
	if u.Scheme != "https" {
		addr, err := netip.ParseAddr(u.Hostname())
		if u.Scheme != "http" || err != nil || !addr.IsLoopback() {
			return Provider{}
		}
	}
	if len(p.key) > 4096 || strings.IndexFunc(p.key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return Provider{}
	}
	// Neither deployment credential may appear in a host, path or model ID.
	// Disable inference too if an operator accidentally reuses the MCP token.
	mcp := os.Getenv("HOPAXIS_MCP_TOKEN")
	for _, secret := range []string{p.key, mcp} {
		if secret != "" && (strings.Contains(p.model, secret) || strings.Contains(u.Host, secret) || strings.Contains(u.Path, secret)) {
			return Provider{}
		}
	}
	if mcp != "" && mcp == p.key || strings.HasPrefix(p.key, ClientPrefix) || !p.safe(p.model+"\n"+u.Host+"\n"+u.Path+"\n"+p.profile) {
		return Provider{}
	}
	return p
}

func (p Provider) Binding() string {
	if p.endpoint == "" {
		return ""
	}
	raw := p.endpoint + "\n" + p.model
	if p.temperature != nil {
		settings, _ := json.Marshal([]any{p.profile, *p.temperature, p.maxTokens})
		raw += "\n" + string(settings)
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (p Provider) Host() string {
	if p.endpoint == "" {
		return ""
	}
	u, _ := url.Parse(p.endpoint)
	return u.Host
}

var unavailable = errors.New("模型服务不可用")

func (p Provider) Analyze(ctx context.Context, report Report) (string, error) {
	if p.endpoint == "" || report.Health != nil || report.Quota != nil {
		return "", unavailable
	}
	facts, err := json.Marshal(report)
	if err != nil {
		return "", unavailable
	}
	return p.explain(ctx, "你是 HopAxis 只读运维助手。仅根据传入的统计摘要，用简体中文给出最值得关注的现象及控制台内的检查建议。缺少证据时说明限制。禁止索取凭据、编写命令、链接或声称执行过操作。", facts)
}

// ExplainStep accepts only known operation IDs and a cursor. No prompt,
// amount, host, account or conversational history ever enters the request.
func (p Provider) ExplainStep(ctx context.Context, kinds []string, step int) (string, error) {
	if p.Binding() == "" || len(kinds) > 12 || step < 0 || step >= len(kinds) {
		return "", unavailable
	}
	labels := []string{}
	for _, k := range kinds {
		op, ok := OperationFor(k)
		if !ok || op.Scope == Personal {
			return "", unavailable
		}
		labels = append(labels, op.Label)
	}
	facts, _ := json.Marshal(map[string]any{"steps": labels, "current": step + 1})
	return p.explain(ctx, "你是 HopAxis 的只读助手。依据计划中的操作类型和当前步骤，简短说明应先核对的对象、顺序与风险。没有账号、金额或实际运行状态，不能推断它们。禁止请求凭据、提供命令或链接、声称已执行或要求用户确认。", facts)
}

func (p Provider) explain(ctx context.Context, instructions string, facts []byte) (string, error) {
	body := map[string]any{
		"model": p.model, "max_tokens": 512, "stream": false,
		"messages": []map[string]string{
			{"role": "system", "content": instructions},
			{"role": "user", "content": string(facts)},
		},
	}
	if p.temperature != nil {
		body["temperature"] = *p.temperature
		body["max_tokens"] = p.maxTokens
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", unavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	return p.send(req)
}

func (p Provider) send(req *http.Request) (string, error) {
	b, err := p.request(req, 64<<10)
	if err != nil {
		return "", err
	}
	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(b, &result) != nil || len(result.Choices) == 0 {
		return "", unavailable
	}
	answer := strings.TrimSpace(result.Choices[0].Message.Content)
	if answer == "" || len(answer) > 8192 || !p.safe(answer) {
		return "", unavailable
	}
	return answer, nil
}

func (p Provider) request(req *http.Request, limit int64) ([]byte, error) {
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	// No environment proxy, redirect, cookie jar or automatic retry.
	client := &http.Client{Timeout: 18 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true, MaxResponseHeaderBytes: 16384, DisableCompression: true,
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, unavailable
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, unavailable
	}
	return b, nil
}
