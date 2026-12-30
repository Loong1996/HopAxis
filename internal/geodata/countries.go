package geodata

import (
	"slices"
	"sync"
)

// Countries returns codes actually present in the pinned access-control index.
// Province records count as CN. Observation-only uploads never change this set.
var Countries = sync.OnceValues(func() ([]string, error) {
	d, err := Builtin()
	if err != nil {
		return nil, err
	}
	seen := map[uint32]bool{}
	for _, t := range []table{d.geo4, d.geo6} {
		for i := 0; i < t.len(); i++ {
			v := t.value(i)
			if v&province != 0 {
				v = 0x434e
			}
			if v != 0 {
				seen[v] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, code(v))
	}
	slices.Sort(out)
	return out, nil
})
