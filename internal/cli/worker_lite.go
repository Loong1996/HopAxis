//go:build hopaxis_lite

package cli

import (
	"context"
	"errors"
	"flag"
)

func runWorker(context.Context, string, string, *flag.FlagSet, []string) error {
	return errors.New("精简包仅提供控制器。节点请安装对应架构的标准版 HopAxis")
}

const workerCommands = ""
const workerNote = "精简包仅提供控制器及维护命令，Node 需使用标准版独立部署。"
