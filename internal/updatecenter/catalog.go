package updatecenter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/mod/semver"
)

const latestURL = "https://api.github.com/repos/Loong1996/HopAxis/releases/latest"

type ReleaseAsset struct {
	Name  string `json:"name"`
	State string `json:"state"`
}
type Release struct {
	AndroidUnsigned bool   `json:"android_unsigned,omitempty"`
	Android         bool   `json:"android,omitempty"`
	IOS             bool   `json:"ios,omitempty"`
	Version         string `json:"tag_name"`
	Notes           string `json:"body,omitempty"`
	Published       string `json:"published_at,omitempty"`
	Pre             bool   `json:"prerelease,omitempty"`
	Draft           bool   `json:"draft,omitempty"`
}

func Newer(v, current string) bool {
	return ValidVersion(v) && ValidVersion(current) && semver.Compare(v, current) > 0
}
func limitNotes(s string) string {
	const max = 8000
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// Check only discovers versions. A successful check never authorizes code,
// selects a download URL or changes the local verification policy.
func Check(ctx context.Context, dir string) (Release, error) {
	return check(ctx, dir, http.DefaultTransport)
}

// Index is an immutable source for one metadata check or history query.
// Its transport and URL stay paired even when the administrator changes
// settings on a different controller in the same process.
type Index struct {
	URL        string
	MirrorOnly string
	Transport  http.RoundTripper
}

func LocalIndex(tr http.RoundTripper) Index {
	return Index{URL: os.Getenv("HOPAXIS_UPDATE_INDEX"), MirrorOnly: os.Getenv("HOPAXIS_MIRROR_ONLY"), Transport: tr}
}

func check(ctx context.Context, dir string, tr http.RoundTripper) (Release, error) {
	return LocalIndex(tr).Check(ctx, dir)
}

func (i Index) Check(ctx context.Context, dir string) (Release, error) {
	if dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return Release{}, errors.New("本机离线发布目录不可读")
		}
		var versions []string
		for _, item := range entries {
			if !item.IsDir() || !ValidVersion(item.Name()) {
				continue
			}
			fi, e := os.Lstat(filepath.Join(dir, item.Name(), "SHA256SUMS"))
			if e == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= 1<<20 {
				versions = append(versions, item.Name())
			}
		}
		if len(versions) == 0 {
			return Release{}, errors.New("离线目录未找到带 SHA256SUMS 的正式版")
		}
		latest := slices.MaxFunc(versions, semver.Compare)
		notes := ""
		file := filepath.Join(dir, latest, "notes.md")
		if fi, e := os.Lstat(file); e == nil && fi.Mode().IsRegular() && fi.Size() <= 1<<20 {
			if body, err := os.ReadFile(file); err == nil {
				notes = limitNotes(string(body))
			}
		}
		return Release{Version: latest, Notes: notes}, nil
	}
	data, err := i.fetchIndex(ctx, false, 0)
	if err != nil {
		return Release{}, err
	}
	source := i.URL
	if source == "" {
		source = latestURL
	}
	return decodeLatest(data, source)
}
func (i Index) fetchIndex(ctx context.Context, history bool, page int) ([]byte, error) {
	source, mode := i.URL, i.MirrorOnly
	if mode != "" && mode != "0" && mode != "1" {
		return nil, errors.New("HOPAXIS_MIRROR_ONLY 只接受 0 或 1")
	}
	if source == "" {
		source = latestURL
	}
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.IndexFunc(u.Hostname(), func(r rune) bool { return r > 127 }) >= 0 {
		return nil, errors.New("版本索引必须是无凭据的 HTTPS 地址")
	}
	host := "." + strings.ToLower(strings.TrimRight(u.Hostname(), "."))
	if mode == "1" && (strings.HasSuffix(host, ".github.com") || strings.HasSuffix(host, ".githubusercontent.com") || strings.HasSuffix(host, ".ghcr.io")) {
		return nil, errors.New("当前禁止 GitHub 回源，请配置 HOPAXIS_UPDATE_INDEX 或离线目录")
	}
	client := http.Client{Transport: i.Transport, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if history && source == latestURL {
		source = strings.TrimSuffix(latestURL, "/latest") + "?per_page=20&page=" + strconv.Itoa(page)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, errors.New("版本索引无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "HopAxis-Update-Center")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("版本索引连接失败，请检查网络或镜像")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("版本索引暂不可用，请检查镜像和请求频率")
	}
	limit := int64(1 << 20)
	if history {
		limit = 8 << 20
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("索引超过大小限制或读取失败")
	}
	return data, nil
}
func decodeLatest(data []byte, source string) (Release, error) {
	var index struct {
		Release
		Assets []ReleaseAsset `json:"assets"`
	}
	if len(data) > 1<<20 || json.Unmarshal(data, &index) != nil || !ValidVersion(index.Version) || index.Draft || index.Pre {
		return Release{}, errors.New("索引未返回有效的 v2 正式版")
	}
	release := index.Release
	// Mobile clients may open the GitHub release, never a URL from a
	// custom feed. Only a confirmed official listing can advertise binaries.
	release.Android, release.IOS, release.AndroidUnsigned = false, false, false
	if source == latestURL {
		for _, a := range index.Assets {
			if a.State != "uploaded" {
				continue
			}
			switch a.Name {
			case "HopAxis-android.apk":
				release.Android = true
			case "HopAxis-unsigned.apk":
				release.AndroidUnsigned = true
			case "HopAxis-unsigned.ipa":
				release.IOS = true
			}
		}
	}
	if _, err := time.Parse(time.RFC3339, release.Published); err != nil {
		release.Published = ""
	}
	release.Notes = limitNotes(release.Notes)
	return release, nil
}
