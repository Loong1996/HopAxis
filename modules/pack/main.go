// Command pack creates signed HopAxis market indexes offline.
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/market"
)

func main() {
	path := flag.String("key", "", "离线种子文件")
	create := flag.Bool("new-key", false, "生成新种子并输出公钥")
	source := flag.String("source", "", "来源 ID")
	revision := flag.Int64("revision", 0, "目录修订号")
	flag.Parse()
	if *path == "" {
		log.Fatal("请提供 -key 种子文件路径")
	}
	if *create {
		public, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			log.Fatal(err)
		}
		out, err := os.OpenFile(*path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			log.Fatal(err)
		}
		if _, err = fmt.Fprintln(out, hex.EncodeToString(key.Seed())); err != nil {
			log.Fatal(err)
		}
		if err = out.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%x\n", public)
		return
	}
	b, err := os.ReadFile(*path)
	if err != nil {
		log.Fatal(err)
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("需要 64 位十六进制 Ed25519 种子")
	}
	var manifests [][]byte
	for _, p := range flag.Args() {
		body, err := os.ReadFile(p)
		if err != nil {
			log.Fatal(err)
		}
		manifests = append(manifests, body)
	}
	raw, err := market.Sign(*source, *revision, manifests, ed25519.NewKeyFromSeed(seed))
	if err != nil {
		log.Fatal(err)
	}
	if _, err = os.Stdout.Write(raw); err != nil {
		log.Fatal(err)
	}
}
