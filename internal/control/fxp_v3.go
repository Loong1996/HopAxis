package control

import (
	"reflect"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A new entry can reuse an existing exit with an identical source grant.
// Validate that exit's current authorization without redeploying it. A
// removal alone must not require the remaining peers to be online.
func fxpV3PeerChecks(before, after spec.Plan) map[string]bool {
	prior := make(map[string]*spec.Listener)
	for i := range before.Listeners {
		l := &before.Listeners[i]
		if l.Role == "entry" && l.FXP != nil {
			prior[l.ID] = l
		}
	}
	exits := make(map[string]bool)
	for i := range after.Listeners {
		l := &after.Listeners[i]
		if l.Role == "entry" && l.FXP != nil && (l.FXP.V3Feature() != "" || l.FXP.Routed || l.FXP.V3Options != nil) && !reflect.DeepEqual(prior[l.ID], l) {
			exits[l.FXP.LinkID] = true
			for _, alt := range l.FXPAlternates {
				exits[alt.LinkID] = true
			}
		}
	}
	return exits
}
