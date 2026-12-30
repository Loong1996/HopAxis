package nativepack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	maxRequest = 2 << 20
	maxReply   = 3 << 20
)

type envelope struct {
	Protocol string
	ID       string
	Version  string
	Body     json.RawMessage
	Error    string `json:",omitempty"`
}

// Serve accepts a single operation on stdin. There is no HTTP server,
// credential store, terminal, filesystem protocol or generic command.
func Serve[T any](id, version string, handle func(context.Context, T) (any, error)) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(WireVersion, id, version)
		return
	}
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	raw, e := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	var req envelope
	if e != nil || len(raw) > maxRequest || json.Unmarshal(raw, &req) != nil || req.Protocol != WireVersion || req.ID != id || req.Version != version {
		os.Exit(2)
	}
	var in T
	decoder := json.NewDecoder(bytes.NewReader(req.Body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil {
		os.Exit(2)
	}
	ctx, stop := context.WithTimeout(context.Background(), 45*time.Second)
	defer stop()
	result, e := handle(ctx, in)
	out := envelope{Protocol: WireVersion, ID: id, Version: version}
	if e != nil {
		out.Error = "组件请求未完成，请检查配置和通道状态"
	} else if out.Body, e = json.Marshal(result); e != nil {
		os.Exit(3)
	}
	b, e := json.Marshal(out)
	if e != nil || len(b) > maxReply {
		os.Exit(3)
	}
	if _, e = os.Stdout.Write(b); e != nil {
		os.Exit(3)
	}
}
