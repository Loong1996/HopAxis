package updatecenter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/mod/semver"
)

// v2.1 and earlier require a manual switch. They cannot complete the
// supervised update handshake. The saved previous program has its own path.
func HistoryTarget(v string) bool {
	return ValidVersion(v) && semver.Compare(v, "v2.2.0") >= 0
}

type HistoryPage struct {
	Releases []Release `json:"releases"`
	Page     int       `json:"page"`
	More     bool      `json:"more"`
}

func History(ctx context.Context, dir string, page int) (HistoryPage, error) {
	return history(ctx, dir, page, http.DefaultTransport)
}

func history(ctx context.Context, dir string, page int, tr http.RoundTripper) (HistoryPage, error) {
	return LocalIndex(tr).History(ctx, dir, page)
}

func (i Index) History(ctx context.Context, dir string, page int) (HistoryPage, error) {
	result := HistoryPage{Page: page, Releases: []Release{}}
	if page < 1 || page > 500 {
		return result, errors.New("历史页码无效")
	}
	var rows []Release
	paged := dir == "" && (i.URL == "" || i.URL == latestURL)
	if dir != "" {
		items, err := os.ReadDir(dir)
		if err != nil {
			return result, errors.New("离线目录不可读")
		}
		for _, item := range items {
			if !item.IsDir() || !ValidVersion(item.Name()) {
				continue
			}
			fi, e := os.Lstat(filepath.Join(dir, item.Name(), "SHA256SUMS"))
			if e == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= 1<<20 {
				rows = append(rows, Release{Version: item.Name()})
			}
		}
	} else {
		data, err := i.fetchIndex(ctx, true, page)
		if err != nil {
			return result, err
		}
		if paged {
			if json.Unmarshal(data, &rows) != nil {
				return result, errors.New("正式发布列表无效")
			}
			result.More = len(rows) == 20 && page < 500
		} else {
			var index struct {
				Release
				History []Release `json:"history"`
			}
			if json.Unmarshal(data, &index) != nil || index.Pre || index.Draft || !ValidVersion(index.Version) {
				return result, errors.New("镜像版本索引无效")
			}
			rows = append(index.History, index.Release)
		}
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if !ValidVersion(r.Version) || r.Draft || r.Pre || seen[r.Version] {
			continue
		}
		seen[r.Version] = true
		if _, err := time.Parse(time.RFC3339, r.Published); err != nil {
			r.Published = ""
		}
		// History is never an input to mobile discovery or artifact trust.
		result.Releases = append(result.Releases, Release{Version: r.Version, Notes: limitNotes(r.Notes), Published: r.Published})
	}
	slices.SortFunc(result.Releases, func(a, b Release) int { return semver.Compare(b.Version, a.Version) })
	if !paged {
		n := len(result.Releases)
		start := (page - 1) * 20
		result.More = n > start+20 && page < 500
		result.Releases = result.Releases[min(n, start):min(n, start+20)]
	}
	if dir != "" {
		for i, r := range result.Releases {
			file := filepath.Join(dir, r.Version, "notes.md")
			if fi, e := os.Lstat(file); e == nil && fi.Mode().IsRegular() && fi.Size() <= 1<<20 {
				if data, e := os.ReadFile(file); e == nil {
					result.Releases[i].Notes = limitNotes(string(data))
				}
			}
		}
	}
	return result, nil
}
