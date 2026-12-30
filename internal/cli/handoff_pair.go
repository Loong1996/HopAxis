package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func receivePair(ctx context.Context, dir, origin, pin, secret string, rev int64, tlsFiles *handoffTLS, code, address, version string) error {
	if !spec.ValidManagementEndpoint(origin) || !spec.ValidManagementEndpoint(address) || !spec.ValidManagementRelayID(code) || len(secret) < 16 || len(secret) > 1024 || !utf8.ValidString(secret) || secret == code {
		return errors.New("请核对两端 HTTPS 根地址、迁移码和独立交接口令")
	}
	c := &control.MigrationClaim{Code: code, Receiver: identity.Random(), Address: address, Version: version, Revision: rev}
	if e := receiveHandoff(ctx, dir, origin, pin, nil, secret, rev, tlsFiles, c); e != nil {
		return e
	}
	fmt.Printf("接管后使用 --advertise %s，并保持原入口中继可用。\n", address)
	return nil
}
func waitForSource(ctx context.Context, post func(string, any) (*http.Response, error), c control.MigrationClaim, tlsFiles *handoffTLS) error {
	if tlsFiles.cert != "" || tlsFiles.key != "" {
		if e := control.VerifyHandoffTLS(c.Fingerprint, tlsFiles.cert, tlsFiles.key); e != nil {
			return e
		}
	}
	challenge := identity.Hash(c.Receiver)[:16]
	fmt.Printf("请在源控制器核对目标 %s、版本 %s、目录 %d、独立核对码 %s 后审批。\n", c.Address, c.Version, c.Revision, challenge)
	end := time.Now().Add(10 * time.Minute)
	for time.Now().Before(end) {
		resp, e := post("handoff/claim", c)
		if e != nil {
			return e
		}
		var v control.MigrationStatus
		e = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v)
		resp.Body.Close()
		if e != nil || v.Challenge != challenge || v.Address != c.Address || v.Revision != c.Revision || v.Version != c.Version || v.Driver != c.Driver || !time.Now().Before(v.Expires) {
			return errors.New("源端核对信息不匹配或审批已过期")
		}
		if v.CustomTLS && tlsFiles.cert == "" {
			return errors.New("请先准备同身份的 --tls-cert 与 --tls-key")
		}
		if v.Phase == "approved" {
			return nil
		}
		if v.Phase != "requested" {
			return errors.New("交接未获批准")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return errors.New("审批已过期")
}

// The directory lock remains held until the one-use proof is durable.
func storeReceiverProof(dir string, c *control.MigrationClaim) error {
	if c == nil {
		return nil
	}
	file, e := os.OpenFile(filepath.Join(dir, control.HandoffProof), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = file.WriteString(c.Receiver)
	if err := errors.Join(e, file.Sync(), file.Close()); err != nil {
		return err
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
