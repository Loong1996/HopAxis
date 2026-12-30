//go:build !linux

package node

func localPower(*Node) powerAdapter { return nil }
