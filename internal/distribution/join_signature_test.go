package distribution

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestJoinSignatureRequiresIndependentPin(t *testing.T) {
	root := t.TempDir()
	tag := "v2.7.0"
	dir := filepath.Join(root, tag)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw := sums(testAssets())
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.StdEncoding.EncodeToString
	file := filepath.Join(dir, ManifestName)
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = JoinSignature(root, tag, hash(raw), encode(pub)); err == nil {
		t.Fatal("no proof required")
	}
	proof := encode(ed25519.Sign(key, raw))
	if err = os.WriteFile(file+".sig", []byte(proof+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if signature, e := JoinSignature(root, tag, hash(raw), encode(pub)); e != nil || signature != proof {
		t.Fatal("valid proof", e)
	}
	pub2, _, _ := ed25519.GenerateKey(nil)
	for _, request := range [][2]string{{hash(raw), encode(pub2)}, {hash(raw), "invalid"}, {hash(nil), encode(pub)}} {
		if _, e := JoinSignature(root, tag, request[0], request[1]); e == nil {
			t.Fatal("accepted incorrect key or digest")
		}
	}
	if err = os.WriteFile(file+".sig", []byte(encode(ed25519.Sign(key, append(raw, 1)))), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := JoinSignature(root, tag, hash(raw), encode(pub)); e == nil {
		t.Fatal("accepted unrelated signature")
	}
}
