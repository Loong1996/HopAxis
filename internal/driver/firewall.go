package driver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The read-only inventory checks the tool, OS, permissions and forwarding.
// Actual meter probes need a private kernel chain and run only on first use.
func (m *Manager) natReady(backend string) bool {
	if m.remote.link != nil {
		item, ok := m.remote.link.Status(backend)
		return ok && item.State == "ready"
	}
	if backend == "nftables" && m.nft != nil || backend == "iptables" && m.ipt != nil {
		return true
	}
	for _, item := range m.kernels.items {
		if item.Driver == backend {
			return item.State == "ready"
		}
	}
	return false
}

func (m *Manager) recoverNAT(opt Options) error {
	if opt.DataDir == "" {
		return nil
	}
	for _, item := range []struct {
		enabled      bool
		file, driver string
	}{
		{opt.EnableNFT, "nft-table.id", "nftables"}, {opt.EnableIPTables, "iptables-chain.id", "iptables"},
	} {
		if !item.enabled {
			continue
		}
		if _, e := os.Lstat(filepath.Join(opt.DataDir, item.file)); errors.Is(e, os.ErrNotExist) {
			continue
		} else if e != nil {
			return e
		}
		if err := m.ensureNAT(item.driver, false); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) ensureNAT(backend string, meter bool) error {
	dir := m.kernels.opt.DataDir
	var err error
	switch backend {
	case "nftables":
		if m.nft == nil {
			m.nft, err = openNAT(dir)
		}
		if err == nil && meter && !m.nft.meterSupported {
			return errors.New("nftables metering unsupported")
		}
	case "iptables":
		if m.ipt == nil {
			m.ipt, err = openIPTables(dir)
		}
		if err == nil && meter && !m.ipt.meterSupported {
			return errors.New("iptables metering unsupported")
		}
	}
	return err
}

func (m *Manager) openRequestedNAT(next map[string]*config) error {
	for _, c := range next {
		switch c.Driver {
		case "nftables", "iptables", "nftables-managed", "iptables-managed":
			if err := m.ensureNAT(strings.TrimSuffix(c.Driver, "-managed"), c.Meter && !c.managedNAT()); err != nil {
				return err
			}
		}
	}
	return nil
}
