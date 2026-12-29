// Package migration converts an offline realmctl v0.12.0 data backup into
// reviewable HopAxis catalog JSON. It never contacts a controller or Node.
package migration

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Run is the hopaxis migrate command. Only the catalog goes to stdout, so
// warnings, blocked imports and progress cannot be mistaken for valid JSON.
func Run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("hopaxis migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("data", "", "realmctl v0.12.0 的 data 目录备份（必填，只读）")
	nodeID := flags.String("node", "", "新 Node ID（必填）")
	address := flags.String("address", "", "对外访问 IP 或域名，默认沿用旧设置")
	basePath := flags.String("base", "", "待合并的 HopAxis 资源目录 JSON（只读）")
	output := flags.String("output", "-", "新建输出文件，默认标准输出")
	check := flags.Bool("check", false, "仅验证可迁移性，不输出资源目录")
	stage := flags.Bool("nodes-only", false, "先只加入 Node 资料，暂不加入模板和线路")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *dir == "" || *nodeID == "" {
		return errors.New("用法 hopaxis migrate --data 旧数据目录 --node 新节点ID [--address 对外地址] [--output 新文件]")
	}
	if *check && *output != "-" {
		return errors.New("--check 与 --output 不能同时使用")
	}
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var st legacyState
	if err = readInput(root, "state.json", &st); err != nil {
		return err
	}
	base := spec.Catalog{Nodes: []spec.Node{}, Templates: []spec.Template{}, Services: []spec.Service{}, Mappings: []spec.Mapping{}}
	if *basePath != "" {
		from, e := os.OpenRoot(filepath.Dir(*basePath))
		if e != nil {
			return e
		}
		defer from.Close()
		var imported *spec.Catalog
		if e = readInput(from, filepath.Base(*basePath), &imported); e != nil {
			return e
		}
		if imported == nil {
			return errors.New("待合并的资源目录不能为空")
		}
		base = *imported
	}
	fmt.Fprintln(stderr, "只读转换。不会切换服务，不导入凭据、用量历史、变更记录和备注。")
	fmt.Fprintln(stderr, "请另行核对 Realm 版本、DNS、超时、网卡及流量统计口径。")
	out, err := convert(st, *nodeID, *address, base, *stage)
	if err = errors.Join(checkOwnership(root, st), err); err != nil {
		return fmt.Errorf("迁移阻塞，未输出资源目录 · %w", err)
	}
	fmt.Fprintf(stderr, "通过检查，原有 %d 条规则。待输出 %d 个节点、%d 个模板、%d 条线路。\n", len(st.Rules), len(out.Nodes), len(out.Templates), len(out.Services))
	if *check {
		return nil
	}
	body, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if *output == "-" {
		_, err = stdout.Write(body)
		return err
	}
	return writeOutput(*dir, *output, body)
}
