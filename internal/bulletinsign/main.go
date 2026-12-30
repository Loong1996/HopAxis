// Command bulletinsign builds a developer announcement envelope entirely offline.
// The 32-byte Ed25519 seed never belongs on the receiving controller.
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

func main() {
	if e := run(os.Args[1:], os.Stdin, os.Stdout); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || (args[0] != "new" && args[0] != "sign") {
		return errors.New("用法：bulletinsign new 私钥文件 或 bulletinsign sign 私钥文件 < 公告.json")
	}
	if args[0] == "new" {
		pub, priv, e := ed25519.GenerateKey(nil)
		if e != nil {
			return e
		}
		f, e := os.OpenFile(args[1], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = f.Write(priv.Seed())
		if closeErr := f.Close(); e == nil {
			e = closeErr
		}
		if e != nil {
			return e
		}
		_, e = fmt.Fprintln(out, hex.EncodeToString(pub))
		return e
	}
	info, e := os.Lstat(args[1])
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != ed25519.SeedSize {
		return errors.New("请指定仅本人可读的开发者私钥文件")
	}
	seed, e := os.ReadFile(args[1])
	if e != nil || len(seed) != ed25519.SeedSize {
		return errors.New("读取私钥失败")
	}
	raw, e := io.ReadAll(io.LimitReader(in, (32<<10)+1))
	var header struct {
		Schema      string
		Revision    int64
		Title, Body string
	}
	if e != nil || len(raw) > 32<<10 || json.Unmarshal(raw, &header) != nil || header.Schema != "hopaxis-developer/v1" || header.Revision < 1 || header.Title == "" || header.Body == "" {
		return errors.New("请提供 32 KiB 内、包含修订号及标题正文的 hopaxis-developer/v1 公告")
	}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), raw)
	return json.NewEncoder(out).Encode(map[string][]byte{"payload": raw, "signature": sig})
}
