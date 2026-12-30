// Package release is the single source of the dashboard and release artifacts.
package release

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

// Bundle contains no configuration from the running controller or database.
func Bundle(format string) ([]byte, error) {
	if _, err := market.ExampleSource().Verify([]byte(market.Example)); err != nil {
		return nil, err
	}
	files := map[string][]byte{"market.json": []byte(market.Example), "README.txt": []byte(
		"HopAxis 随版离线市场\n先通过可信发布渠道核对整个压缩包的摘要。解压后按 SHA256SUMS 核对各文件。\n" +
			"在应用市场选择 example 导入 market.json，包含维护工时模块和海港主题。\n" +
			"在插件商店选择导入清单，使用文件名前缀 hopaxis-store 作为来源，并填写 SHA256SUMS 对应摘要。\n" +
			"hopaxis-bbr.json 仅供核对内置原文。内置 BBR 只可从本机商店安装。导入后逐项检查权限并安装。\n")}
	for _, p := range append(plugins.Market(), plugins.Builtin()) {
		m, e := p.Verify()
		if e != nil {
			return nil, e
		}
		files[p.Source+"-"+m.ID+".json"] = []byte(p.Manifest)
	}
	var hashes []string
	for name, b := range files {
		hashes = append(hashes, fmt.Sprintf("%x  %s\n", sha256.Sum256(b), name))
	}
	sort.Strings(hashes)
	files["SHA256SUMS"] = []byte(strings.Join(hashes, ""))
	return archive.Pack(format, files)
}
