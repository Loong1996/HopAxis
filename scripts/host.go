// Package scripts embeds the same Linux lifecycle helper shipped in offline
// media. A fresh installation does not need a second management package.
package scripts

import _ "embed"

//go:embed hopaxis-manage-linux.py
var LinuxManager string
