//go:build !hopaxis_lite

package main

import (
	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
)

var version = "dev"

func main() { nativepack.Serve(nativepack.Models, version, assistant.SendApproved) }
