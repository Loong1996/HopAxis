// Package releasepins gives the controller the same public release pins as
// the installers. New releases cannot embed their own manifest's digest.
package releasepins

import (
	"embed"
	"strings"
)

//go:embed v2.*.sha256
var files embed.FS

// Known returns a private copy. These records come from the build tree,
// never from a user-provided archive, release mirror or on-disk cache.
func Known() map[string]string {
	out := make(map[string]string)
	entries, _ := files.ReadDir(".")
	for _, entry := range entries {
		name := entry.Name()
		data, err := files.ReadFile(name)
		if err == nil {
			out[strings.TrimSuffix(name, ".sha256")] = strings.TrimSpace(string(data))
		}
	}
	return out
}
