package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Endpoints and credentials belong to the deployment. Browser input can
// select a profile and tune generation, never redirect a credential.
type Profile struct {
	ID   string `json:"id"`
	Host string `json:"host"`
	Generation
}
type Generation struct {
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"max_tokens"`
}
type Providers map[string]Provider

var profileID = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,31}$")
var presets = map[string]string{
	"openai":    "https://api.openai.com/v1/chat/completions",
	"deepseek":  "https://api.deepseek.com/v1/chat/completions",
	"dashscope": "https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions",
}

func EnvironmentProviders() Providers {
	providers := Providers{}
	legacy := FromEnvironment()
	raw := os.Getenv("HOPAXIS_AI_PROFILES")
	var defs []struct{ ID, Endpoint, Preset, Model string }
	if raw != "" {
		d := json.NewDecoder(strings.NewReader(raw))
		d.DisallowUnknownFields()
		if len(raw) > 65536 || !json.Valid([]byte(raw)) || d.Decode(&defs) != nil || len(defs) > 16 {
			return providers
		}
	}
	secrets := []string{os.Getenv("HOPAXIS_AI_API_KEY"), os.Getenv("HOPAXIS_MCP_TOKEN")}
	seen := map[string]bool{}
	for _, v := range defs {
		if !profileID.MatchString(v.ID) || seen[v.ID] {
			return Providers{}
		}
		seen[v.ID] = true
		secrets = append(secrets, os.Getenv("HOPAXIS_AI_KEY_"+v.ID))
	}
	legacy.secrets = secrets
	if p := legacy.validated(); p.Binding() != "" {
		providers["default"] = p
	}
	for _, v := range defs {
		endpoint := v.Endpoint
		if v.Preset != "" {
			if endpoint != "" {
				continue
			}
			endpoint = presets[v.Preset]
		}
		p := Provider{endpoint: endpoint, model: v.Model, key: os.Getenv("HOPAXIS_AI_KEY_" + v.ID), profile: v.ID, secrets: secrets}.validated()
		if p.Binding() != "" {
			providers[v.ID] = p
		}
	}
	return providers
}
func (p Provider) safe(text string) bool {
	if strings.Contains(text, ClientPrefix) {
		return false
	}
	for _, secret := range p.secrets {
		if secret != "" && strings.Contains(text, secret) {
			return false
		}
	}
	return p.key == "" || !strings.Contains(text, p.key)
}
func (p Provider) Profile() Profile {
	name := p.profile
	if name == "" {
		name = "default"
	}
	g := Generation{Model: p.model, Temperature: 0.3, MaxTokens: 512}
	if p.temperature != nil {
		g.Temperature = *p.temperature
		g.MaxTokens = p.maxTokens
	}
	return Profile{ID: name, Host: p.Host(), Generation: g}
}
func (p Provider) Tune(g Generation) Provider {
	if g.MaxTokens < 1 || g.MaxTokens > 8192 || g.Temperature < 0 || g.Temperature > 2 {
		return Provider{}
	}
	p.temperature = &g.Temperature
	p.maxTokens = g.MaxTokens
	p.model = g.Model
	return p.validated()
}
func (p Provider) Models(ctx context.Context) ([]string, error) {
	if p.Binding() == "" || !strings.HasSuffix(p.endpoint, "/chat/completions") {
		return nil, unavailable
	}
	endpoint := strings.TrimSuffix(p.endpoint, "/chat/completions") + "/models"
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if e != nil {
		return nil, unavailable
	}
	b, e := p.request(req, 1<<20)
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if e != nil || json.Unmarshal(b, &list) != nil || list.Data == nil {
		return nil, unavailable
	}
	ids := []string{}
	for _, item := range list.Data {
		if modelName.MatchString(item.ID) && p.safe(item.ID) {
			ids = append(ids, item.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}
func sharedProfileKey(key string) bool {
	if key == "" {
		return false
	}
	for _, v := range os.Environ() {
		k, value, _ := strings.Cut(v, "=")
		if strings.HasPrefix(k, "HOPAXIS_AI_KEY_") && key == value {
			return true
		}
	}
	return false
}
