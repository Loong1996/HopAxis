package node

import (
	"crypto/x509"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// PendingIdentity is the read-only migration check for the original systemd
// directory. It must not create a missing store, expose the key, write a new
// identity or take ownership away from the old process. The installer invokes
// it both before shutdown and again with the writer stopped and locked.
func PendingIdentity(dir, id, pin string) (string, error) {
	return RecoveryIdentity(dir, id, pin, "")
}

// RecoveryIdentity accepts a preexisting certificate only when the original
// dashboard has already committed to that very same key. A lost enrollment
// response can leave the controller further ahead than the local database.
func RecoveryIdentity(dir, id, pin, expected string) (string, error) {
	refuse := errors.New("无法核对原机未登记身份，或已有证书、业务及待上报用量。请保留原数据并检查节点状态")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", refuse
	}
	root, e := filepath.EvalSymlinks(dir)
	if e != nil || root != dir && (dir != "/var/lib/hopaxis/node" || root != "/var/lib/private/hopaxis/node") {
		return "", refuse
	}
	info, e := os.Stat(root)
	if e != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", refuse
	}
	entries, e := os.ReadDir(root)
	if e != nil {
		return "", refuse
	}
	for _, entry := range entries {
		file, e := entry.Info()
		if e != nil {
			return "", refuse
		}
		switch entry.Name() {
		case "node.db", "node.db-wal", "node.db-shm", "node.db.lock":
			if !file.Mode().IsRegular() || file.Mode().Perm()&0077 != 0 {
				return "", refuse
			}
		case statusSocket:
			if file.Mode()&os.ModeSocket == 0 {
				return "", refuse
			}
		default:
			return "", refuse
		}
	}
	address := url.URL{Scheme: "file", Path: filepath.Join(root, "node.db")}
	options := "?mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=busy_timeout(2000)"
	if _, err := os.Lstat(filepath.Join(root, "node.db-wal")); os.IsNotExist(err) {
		options += "&immutable=1"
	}
	db, e := sql.Open("sqlite", address.String()+options)
	if e != nil {
		return "", refuse
	}
	defer db.Close()
	tx, e := db.Begin()
	if e != nil {
		return "", refuse
	}
	defer tx.Rollback()
	var occupied int
	if tx.QueryRow("SELECT EXISTS(SELECT 1 FROM outbox) OR EXISTS(SELECT 1 FROM pending) OR EXISTS(SELECT 1 FROM kv WHERE k NOT IN (?,?))", "identity", communicationMeterKey).Scan(&occupied) != nil || occupied != 0 {
		return "", refuse
	}
	var auth enrollment
	if persist.Load(tx, "identity", &auth) != nil || auth.ID != id || auth.Pair.Key == "" || !identity.Matches(auth.Pin, strings.ToLower(pin)) {
		return "", refuse
	}
	csr, _, e := identity.CSR(id, auth.Pair.Key)
	if e != nil {
		return "", refuse
	}
	signed, e := x509.ParseCertificateRequest(csr)
	if e != nil || signed.CheckSignature() != nil {
		return "", refuse
	}
	digest := identity.Hash(string(signed.RawSubjectPublicKeyInfo))
	if expected != "" && !identity.Matches(digest, expected) {
		return "", refuse
	}
	if auth.Pair.Cert != "" {
		cert, e := auth.Pair.TLS()
		if expected == "" || e != nil || cert.Leaf == nil || cert.Leaf.Subject.CommonName != id || !identity.Matches(identity.Fingerprint(cert.Leaf), expected) {
			return "", refuse
		}
	}
	return digest, nil
}
