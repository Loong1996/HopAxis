package market

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// Repository records exist only on the controller. A browser can select
// their pins, but cannot set or override the network destination or key.
type Repository struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Key    string `json:"key"`
	URL    string `json:"url,omitempty"`
	Github string `json:"github,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Path   string `json:"path,omitempty"`
}

type Candidate struct {
	ID          string `json:"id"`
	Host        string `json:"host,omitempty"`
	Github      string `json:"github,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Pin         string `json:"pin"`
	Active      bool   `json:"active"`
}

func (r Repository) Source() Source {
	s := Source{ID: r.ID, Key: r.Key}
	if r.URL != "" {
		s.Mirrors = []string{r.URL}
	}
	return s
}
func (r Repository) Candidate(selected map[string]string) Candidate {
	raw, _ := json.Marshal(r)
	pin := digest(raw)
	u, _ := url.Parse(r.URL)
	gh := r.Github
	if gh != "" {
		gh += "@" + r.Ref + "/" + r.Path
	}
	return Candidate{ID: r.ID, Host: u.Host, Github: gh, Fingerprint: r.Source().Fingerprint(), Pin: pin, Active: selected[r.ID] == pin}
}

var repoSegment = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,99}$`)

func Repositories(raw string, kind string) ([]Repository, error) {
	if raw == "" {
		return nil, nil
	}
	var rows, out []Repository
	bad := errors.New("请检查 HOPAXIS_MARKET_REGISTRY 中的类型、来源、公钥与固定 HTTPS 或 GitHub 地址")
	if len(raw) > 64<<10 || !strict([]byte(raw), &rows) || len(rows) > 24 {
		return nil, bad
	}
	seen := map[string]bool{}
	for _, r := range rows {
		k := r.Kind + "/" + r.ID
		if (r.Kind != "market" && r.Kind != "plugins") || !slug.MatchString(r.ID) || seen[k] || r.Source().public() == nil ||
			r.Kind == "market" && r.ID == "example" || r.Kind == "plugins" && (r.ID == "hopaxis" || r.ID == "hopaxis-store") {
			return nil, bad
		}
		seen[k] = true
		if r.Github != "" {
			repo, ok := strings.CutPrefix(r.Github, "https://github.com/")
			if !ok || r.URL != "" || strings.Count(repo, "/") != 1 || !repoSegment.MatchString(r.Ref) || len(r.Path) > 256 || !strings.HasSuffix(r.Path, ".json") && !strings.HasSuffix(r.Path, ".zip") && !strings.HasSuffix(r.Path, ".tgz") {
				return nil, bad
			}
			for part := range strings.SplitSeq(repo+"/"+r.Path, "/") {
				if !repoSegment.MatchString(part) {
					return nil, bad
				}
			}
			r.URL = "https://raw.githubusercontent.com/" + repo + "/" + r.Ref + "/" + r.Path
		} else if r.Path != "" || r.Ref != "" {
			return nil, bad
		}
		if r.URL != "" {
			u, e := url.Parse(r.URL)
			if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(r.URL, "?#\\") || len(r.URL) > 2048 || strings.HasSuffix(u.Host, ":") {
				return nil, bad
			}
		}
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out, nil
}
