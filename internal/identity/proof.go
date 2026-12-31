package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"errors"
)

// SignProof uses the existing TLS key. Callers supply domain-separated,
// canonical messages defined by their own protocol, never raw RPC input.
func SignProof(key crypto.Signer, message []byte) (pub, signature []byte, err error) {
	if key == nil {
		return nil, nil, errors.New("未配置签名身份")
	}
	pub, err = x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, nil, err
	}
	switch key.Public().(type) {
	case *ecdsa.PublicKey, *rsa.PublicKey:
		sum := sha256.Sum256(message)
		signature, err = key.Sign(rand.Reader, sum[:], crypto.SHA256)
	case ed25519.PublicKey:
		signature, err = key.Sign(rand.Reader, message, crypto.Hash(0))
	default:
		err = errors.New("不支持的签名身份")
	}
	return
}

func VerifyProof(pin string, pub, signature, message []byte) bool {
	if len(pub) > 4096 || len(signature) > 2048 || !Matches(pin, Hash(string(pub))) {
		return false
	}
	k, e := x509.ParsePKIXPublicKey(pub)
	if e != nil {
		return false
	}
	sum := sha256.Sum256(message)
	switch key := k.(type) {
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(key, sum[:], signature)
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signature) == nil
	case ed25519.PublicKey:
		return ed25519.Verify(key, message, signature)
	}
	return false
}
