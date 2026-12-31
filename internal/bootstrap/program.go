// Package bootstrap shares the same checked Linux loader between the console
// and unattended, host-key-verified deployments.
package bootstrap

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"
)

// Program has two literal slots for public settings and the fixed installer
// invocation. No data typed at a password prompt belongs in those slots.
//
//go:embed launch.sh
var Program string

// Loader contains no per-user data. The GUI supplies both functions
// locally and verifies these exact bytes before interpreting any of them.
var Loader = strings.NewReplacer("#HA_PARAMS", "ha_public", "#HA_JOIN", "ha_install").Replace(Program)
var LoaderHash = fmt.Sprintf("%x", sha256.Sum256([]byte(Loader)))
var LoaderPath = "/api/v2/public/node-loader/" + LoaderHash + ".sh"
