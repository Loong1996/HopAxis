package geodata

import (
	_ "embed"
	"encoding/json"
	"sync"
)

// Representative points from the pinned public-domain Natural Earth DBF
// tables. They describe regions and must never be used as a device location.
//
//go:embed labels.json
var labelFile []byte

var labelPoints = sync.OnceValue(func() map[string][2]float64 {
	var points map[string][2]float64
	if json.Unmarshal(labelFile, &points) != nil {
		return nil
	}
	return points
})

func Representative(r Result) (code string, latitude, longitude float64, ok bool) {
	code = r.Country
	if r.Province != "" {
		key := r.Country + "-" + r.Province
		if xy, found := labelPoints()[key]; found {
			return key, xy[0], xy[1], true
		}
	}
	point, ok := labelPoints()[code]
	return code, point[0], point[1], ok
}
