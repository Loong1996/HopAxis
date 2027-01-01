// Command hopaxis-archive runs the optional, controller-only audit store.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}

	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	initialize := flag.Bool("init", false, "一次性创建存储目录、密钥与控制器访问证书")
	data := flag.String("data", "", "独立审计存储目录")
	client := flag.String("client-out", "", "初始化时将控制器证书和密钥写入这个新目录")
	host := flag.String("host", "", "初始化时写入服务端证书的域名或 IP")
	addr := flag.String("listen", "127.0.0.1:9813", "审计存储服务监听的本机地址和端口")
	flag.Parse()
	if *data == "" || flag.NArg() != 0 {
		return errors.New("请指定 --data 目录，使用 --help 查看参数")
	}
	if *initialize {
		if e := evidence.InitializeServer(*data, *client, *host); e != nil {
			return e
		}
		log.Print("初始化完成。请将 --client-out 目录通过受信渠道交给控制器，妥善备份 --data 目录和密钥。")
		return nil
	}
	if *client != "" || *host != "" {
		return errors.New("--client-out 和 --host 仅用于初始化")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	l, e := net.Listen("tcp", *addr)
	if e != nil {
		return e
	}
	log.Printf("HopAxis archive https://%s", l.Addr())
	return evidence.Serve(ctx, l, *data)
}
