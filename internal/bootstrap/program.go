// Package bootstrap shares the same checked Linux loader between the console
// and unattended, host-key-verified deployments.
package bootstrap

import _ "embed"

// Program has two literal slots for public settings and the fixed installer
// invocation. No data typed at a password prompt belongs in those slots.
//
//go:embed launch.sh
var Program string
