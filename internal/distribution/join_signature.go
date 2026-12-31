package distribution

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"strings"
)

// JoinSignature checks the same detached signature format as the updater.
// A host that requires signatures must have an independently approved
// matching copy. Neither a URL in a browser request nor the public cache
// may supply a new trust root.
func JoinSignature(dir, version, digest, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	bad := errors.New("签名策略要求在只读分发目录提供同版 SHA256SUMS 和 SHA256SUMS.sig")
	pub, err := base64.StdEncoding.Strict().DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(pub) != key {
		return "", errors.New("HOPAXIS_RELEASE_KEY 不是有效的 Ed25519 公钥")
	}
	if !ValidVersion(version) || dir == "" {
		return "", bad
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", bad
	}
	defer root.Close()
	meta, err := localSnapshot(root, version)
	if err != nil || meta.Digest != digest {
		return "", bad
	}
	raw, err := readSmall(root, version+"/"+ManifestName, MaxManifest)
	if err != nil || hash(raw) != digest {
		return "", bad
	}
	proof, err := readSmall(root, version+"/"+ManifestName+".sig", 128)
	if err != nil {
		return "", bad
	}
	encoded := strings.TrimSpace(string(proof))
	sig, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || !ed25519.Verify(pub, raw, sig) || base64.StdEncoding.EncodeToString(sig) != encoded {
		return "", errors.New("SHA256SUMS 的 Ed25519 签名校验失败")
	}
	return encoded, nil
}
