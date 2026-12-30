package identity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

var errProtected = errors.New("密钥材料不可用，请恢复相应的本机身份")

func materialBox(root, scope string) (cipher.AEAD, error) {
	if root == "" || scope == "" {
		return nil, errProtected
	}
	k, e := hkdf.Key(sha256.New, []byte(root), nil, "HopAxis stored material v1/"+scope, 32)
	if e != nil {
		return nil, errProtected
	}
	defer clear(k)
	block, e := aes.NewCipher(k)
	if e != nil {
		return nil, errProtected
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Seal small secret fields with a dedicated subkey of the persistent local
// identity. This protects copies of these rows, not loss of the whole host.
func SealMaterial(root, scope, value string) (string, error) {
	box, e := materialBox(root, scope)
	if e != nil {
		return "", e
	}
	buf := []byte(value)
	defer clear(buf)
	return "enc1." + base64.RawStdEncoding.EncodeToString(box.Seal(nil, nil, buf, []byte(scope))), nil
}
func OpenMaterial(root, scope, value string) (string, error) {
	box, e := materialBox(root, scope)
	if e != nil {
		return "", e
	}
	raw, ok := strings.CutPrefix(value, "enc1.")
	if !ok {
		return "", errProtected
	}
	c, e := base64.RawStdEncoding.Strict().DecodeString(raw)
	if e != nil || len(c) < box.Overhead() {
		return "", errProtected
	}
	v, e := box.Open(nil, nil, c, []byte(scope))
	if e != nil {
		return "", errProtected
	}
	defer clear(v)
	return string(v), nil
}
