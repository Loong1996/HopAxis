package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineSigner(t *testing.T) {
	key := filepath.Join(t.TempDir(), "private")
	var pub, output bytes.Buffer
	if e := run([]string{"new", key}, nil, &pub); e != nil {
		t.Fatal(e)
	}
	if run([]string{"new", key}, nil, &output) == nil {
		t.Fatal("overwrote key")
	}
	data := `{"schema":"hopaxis-developer/v1","revision":1,"title":"维护","body":"说明","publish_at":100,"expires_at":200}`
	if e := run([]string{"sign", key}, strings.NewReader(data), &output); e != nil {
		t.Fatal(e)
	}
	var v struct{ Payload, Signature []byte }
	k, e := hex.DecodeString(strings.TrimSpace(pub.String()))
	if e != nil || json.Unmarshal(output.Bytes(), &v) != nil || string(v.Payload) != data || !ed25519.Verify(k, v.Payload, v.Signature) {
		t.Fatal("invalid envelope")
	}
	if run([]string{"sign", key}, strings.NewReader("{}"), &output) == nil {
		t.Fatal("signed unrelated payload")
	}
}
