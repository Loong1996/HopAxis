package driver

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A standby path replaces intermediate Nodes only. Require the same number
// of TLS layers, same ordered exits and same credentials for every shared
// relay. A dial address may vary with the immediately preceding Node.
func (c *config) prepareRelayPaths() error {
	type relayIdentity struct {
		depth                    int
		name, user, password, ca string
	}
	known := make(map[string]relayIdentity)
	endpoints := make(map[[2]string]string)
	var paths [][]string
	validate := func(hops, exits []spec.Tunnel) error {
		prev := c.ID
		check := func(t spec.Tunnel, depth int) error {
			id := relayIdentity{depth, t.ServerName, t.Username, t.Password, t.CA}
			if old, ok := known[t.RelayID]; ok && old != id {
				return errors.New("inconsistent relay identity or depth across paths")
			}
			known[t.RelayID] = id
			key := [2]string{prev, t.Endpoint}
			if other := endpoints[key]; other != "" && other != t.RelayID {
				return errors.New("ambiguous relay endpoint")
			}
			endpoints[key] = t.RelayID
			return nil
		}
		ids := make([]string, len(hops))
		for i, hop := range hops {
			if err := check(hop, i); err != nil {
				return err
			}
			prev, ids[i] = hop.RelayID, hop.RelayID
		}
		for _, prior := range paths {
			if slices.Equal(prior, ids) {
				return errors.New("duplicate relay path")
			}
		}
		paths = append(paths, ids)
		for _, exit := range exits {
			if err := check(exit, len(hops)); err != nil {
				return err
			}
		}
		return nil
	}
	exits := append([]spec.Tunnel{*c.Tunnel}, c.Alternatives...)
	if err := validate(c.RelayChain, exits); err != nil {
		return err
	}
	c.RelayPaths = slices.Clone(c.RelayPaths)
	for i, path := range c.RelayPaths {
		if len(path.RelayChain) != len(c.RelayChain) || len(path.Exits) != len(exits) {
			return errors.New("incomplete relay path")
		}
		for j, t := range path.Exits {
			if t.RelayID != exits[j].RelayID || t.Endpoint == "" {
				return errors.New("standby path changed the configured exits")
			}
		}
		backup := *c
		backup.RelayPaths, backup.relayBackups, backup.relayChain, backup.additional = nil, nil, nil, nil
		first := path.Exits[0]
		backup.Tunnel, backup.Alternatives, backup.RelayChain = &first, path.Exits[1:], path.RelayChain
		if err := backup.prepareTunnel(); err != nil {
			return err
		}
		if err := backup.prepareRelayChoices(); err != nil {
			return err
		}
		normalized := append([]spec.Tunnel{first}, backup.Alternatives...)
		if err := validate(backup.RelayChain, normalized); err != nil {
			return err
		}
		c.RelayPaths[i] = spec.RelayPath{RelayChain: backup.RelayChain, Exits: normalized}
		c.relayBackups = append(c.relayBackups, &backup)
		for j, choice := range c.additional {
			choice.relayBackups = append(choice.relayBackups, backup.additional[j])
		}
	}
	return nil
}

// Try complete authenticated chains in priority order within this exit's
// existing deadline. Once the final exit has replied, changing intermediate
// relays cannot repair a rejected business target. No payload has been sent.
func (c *config) dialRelayPaths(ctx context.Context, d *net.Dialer, network, target string) (net.Conn, int, error) {
	if len(c.relayBackups) == 0 {
		conn, err := c.dialRelay(ctx, d, network, target)
		return conn, 0, err
	}
	deadline, _ := ctx.Deadline()
	var err error
	for i := 0; i <= len(c.relayBackups); i++ {
		if e := ctx.Err(); e != nil {
			return nil, 0, e
		}
		path := c
		if i != 0 {
			path = c.relayBackups[i-1]
		}
		budget := time.Until(deadline) / time.Duration(len(c.relayBackups)+1-i)
		child, cancel := context.WithTimeout(ctx, budget)
		conn, e := path.dialRelay(child, d, network, target)
		cancel()
		if e == nil {
			return conn, i, nil
		}
		if rejection, ok := e.(*relayRejection); ok && rejection.exit {
			return nil, 0, e
		}
		err = e
	}
	return nil, 0, err
}
