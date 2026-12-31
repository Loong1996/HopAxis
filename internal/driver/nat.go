package driver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// NAT is explicitly opt-in. The Node owns one high-entropy table name kept
// with its private state. No shared chains, sysctls or global flushes.
type natTable struct {
	binary, name   string
	snapshot       [32]byte
	rules          string
	meterSupported bool
	meters         natMeters
	sampleErr      error
}

func validateNAT(c *config) error {
	dst, err := netip.ParseAddrPort(c.Target)
	bind := c.address.Addr()
	if !bind.Is4() || !bind.IsGlobalUnicast() || !isLocal(bind) || err != nil || dst.Port() == 0 || !dst.Addr().Is4() || !dst.Addr().IsGlobalUnicast() || isLocal(dst.Addr()) {
		return errors.New("NAT requires a specific local IPv4 and a remote fixed unicast IPv4")
	}
	if c.NodeLimits != nil || c.Limits != nil || c.NodeDownMbps != 0 || c.NodeUpMbps != 0 || c.DownMbps != 0 || c.UpMbps != 0 {
		return errors.New("NAT does not support quotas or traffic shaping")
	}
	return nil
}

func forwardingEnabled() error {
	flag, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if err != nil || strings.TrimSpace(string(flag)) != "1" {
		return errors.New("nftables needs administrator-enabled IPv4 forwarding")
	}
	return nil
}

func openNAT(dir string) (*natTable, error) {
	if runtime.GOOS != "linux" || dir == "" {
		return nil, errors.New("NAT requires Linux and a dedicated data directory")
	}
	if err := forwardingEnabled(); err != nil {
		return nil, err
	}
	bin, err := exec.LookPath("nft")
	if err != nil || !filepath.IsAbs(bin) {
		return nil, errors.New("nft binary unavailable")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "nft-table.id")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		raw = make([]byte, 16)
		if _, err = rand.Read(raw); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		_, writeErr := file.Write(raw)
		if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(raw) != 16 {
		return nil, errors.New("invalid NAT table identifier")
	}
	n := &natTable{binary: bin, name: "hopaxis_" + hex.EncodeToString(raw)}
	probe := "add table ip " + n.name + "\nadd chain ip " + n.name + " pre { type nat hook prerouting priority dstnat; }\n"
	if _, err := n.run(context.Background(), probe, "-c", "-f", "-"); err != nil {
		return nil, err
	}
	// Discard any obsolete table left by an unclean Node shutdown. The
	// caller immediately reapplies the last verified local assignment.
	if err := n.close(); err != nil {
		return nil, err
	}
	n.meterSupported = n.probeMeter()
	return n, nil
}

func (n *natTable) run(ctx context.Context, input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.binary, args...)
	sandbox(cmd)
	cmd.Stdin = strings.NewReader(input)
	b, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("nft: %w: %.512s", err, b)
	}
	return b, nil
}

func (n *natTable) program(set map[string]*config, counters map[string]*counter) (string, natMeters) {
	meters := natMeters{}
	var b strings.Builder
	hasManaged := false
	for _, id := range slices.Sorted(maps.Keys(set)) {
		c := set[id]
		if c.Driver != "nftables" && c.Driver != "nftables-managed" {
			continue
		}
		if b.Len() == 0 {
			fmt.Fprintf(&b, "add table ip %s\n", n.name)
			fmt.Fprintf(&b, "add chain ip %s guard { type filter hook prerouting priority -150; policy accept; }\n", n.name)
			fmt.Fprintf(&b, "add chain ip %s pre { type nat hook prerouting priority dstnat; policy accept; }\n", n.name)
			fmt.Fprintf(&b, "add chain ip %s post { type nat hook postrouting priority srcnat; policy accept; }\n", n.name)
		}
		if c.managedNAT() {
			if !hasManaged {
				fmt.Fprintf(&b, "add chain ip %s admission { type filter hook input priority -149; policy accept; }\n", n.name)
				fmt.Fprintf(&b, "add chain ip %s direct { type filter hook forward priority -149; policy accept; }\n", n.name)
				hasManaged = true
			}
			c.managedNFTRules(&b, n.name)
			continue
		}
		var rx, tx string
		if c.Meter {
			rx, tx = n.declareMeters(&b, meters, counters[id])
		}
		dest, _ := netip.ParseAddrPort(c.Target)
		for _, proto := range []string{"tcp", "udp"} {
			if c.Protocol != "both" && c.Protocol != proto {
				continue
			}
			match := fmt.Sprintf("ip daddr %s %s dport %d", c.address.Addr(), proto, c.Port)
			// Use separate return rules to support overlapping prefixes.
			// Evaluate the source guard on every packet, including ongoing
			// connections. A NAT chain sees only the first packet.
			for _, p := range c.Allow {
				fmt.Fprintf(&b, "add rule ip %s guard %s ip saddr %s return\n", n.name, match, p)
			}
			fmt.Fprintf(&b, "add rule ip %s guard %s drop\n", n.name, match)
			fmt.Fprintf(&b, "add rule ip %s pre %s dnat to %s\n", n.name, match, dest)
			// nft 1.0.x needs the transport protocol before it can type the
			// original port. Keep the exact tuple in both NAT and accounting.
			original := fmt.Sprintf("ct status dnat ct original ip daddr %s ct original protocol %s ct original proto-dst %d", c.address.Addr(), proto, c.Port)
			fmt.Fprintf(&b, "add rule ip %s post %s ip daddr %s %s dport %d masquerade\n", n.name, original, dest.Addr(), proto, dest.Port())
			if c.Meter {
				// NAT hooks only see connection setup. In FORWARD both
				// directions expose the backend and the original tuple.
				key := fmt.Sprintf("add rule ip %s hxbytes %s", n.name, original)
				fmt.Fprintf(&b, "%s ct direction original ip daddr %s %s dport %d counter name %s return\n", key, dest.Addr(), proto, dest.Port(), rx)
				fmt.Fprintf(&b, "%s ct direction reply ip saddr %s %s sport %d counter name %s return\n", key, dest.Addr(), proto, dest.Port(), tx)
			}
		}
	}
	return b.String(), meters
}

func (n *natTable) inspect() ([32]byte, error) {
	args := []string{"-n", "list", "table", "ip", n.name}
	if len(n.meters) > 0 {
		args = append([]string{"-s"}, args...)
	}
	data, err := n.run(context.Background(), "", args...)
	return sha256.Sum256(data), err
}

func (n *natTable) health() error {
	return errors.Join(n.sampleErr, n.rulesHealth())
}

func (n *natTable) rulesHealth() error {
	if n.rules == "" {
		return nil
	}
	if err := forwardingEnabled(); err != nil {
		return err
	}
	got, err := n.inspect()
	if err != nil {
		return err
	}
	if got != n.snapshot {
		return errors.New("managed NAT table drifted")
	}
	return nil
}

func (n *natTable) replace(ctx context.Context, set map[string]*config, counters map[string]*counter) error {
	desired, next := n.program(set, counters)
	healthy := n.rulesHealth() == nil
	if healthy && desired == n.rules {
		if n.sampleErr != nil {
			n.sampleErr = n.sample(n.meters)
		}
		return n.sampleErr
	}
	if desired != "" {
		if err := forwardingEnabled(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	prior, old := n.rules, n.meters
	if !healthy && len(old) > 0 {
		// A missing or externally modified table may have lost traffic.
		old.markGap()
		_ = n.sample(old)
	}
	if healthy && len(old) > 0 {
		// Refuse a change if the previous generation cannot be settled.
		n.sampleErr = n.sample(old)
		if n.sampleErr != nil {
			return n.sampleErr
		}
	}
	if err := n.install(desired, next, healthy && len(old) > 0); err != nil {
		if n.rules == prior && n.rulesHealth() == nil {
			return err
		}
		old.markGap()
		return errors.Join(err, n.install(prior, old, false))
	}
	return nil
}

func (n *natTable) close() error {
	// Always remove owned rules on shutdown, including after read failures.
	if len(n.meters) > 0 && n.rulesHealth() == nil {
		if err := n.install("", nil, true); err != nil {
			return errors.Join(err, n.install("", nil, false))
		}
		return nil
	}
	return n.install("", nil, false)
}
