// Command pack emits the same offline archives as the administrator UI.
package main

import (
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/Loong1996/HopAxis/v2/internal/market/release"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("请指定一个空的产物目录")
	}
	if err := os.MkdirAll(os.Args[1], 0755); err != nil {
		log.Fatal(err)
	}
	for _, format := range []string{"zip", "tgz"} {
		data, e := release.Bundle(format)
		if e != nil {
			log.Fatal(e)
		}
		path := filepath.Join(os.Args[1], "HopAxis-market."+format)
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			log.Fatal(e)
		}
		if _, e = f.Write(data); e != nil {
			log.Fatal(e)
		}
		if e = f.Close(); e != nil {
			log.Fatal(e)
		}
		fmt.Printf("%x  %s\n", sha256.Sum256(data), path)
	}
}
