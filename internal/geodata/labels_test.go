package geodata

import "testing"

func TestMapLabelScope(t *testing.T) {
	labels := labelPoints()
	if len(labels) != 270 {
		t.Fatalf("%d regional points", len(labels))
	}
	for k, p := range labels {
		if p[0] < -90 || p[0] > 90 || p[1] < -180 || p[1] > 180 || p[0] == 0 && p[1] == 0 {
			t.Fatalf("%s %v", k, p)
		}
	}
	for _, p := range Provinces() {
		if k, _, _, ok := Representative(Result{Country: "CN", Province: p}); !ok || k != "CN-"+p {
			t.Fatalf("province %s: %s", p, k)
		}
	}
	if _, _, _, ok := Representative(Result{Kind: "private"}); ok {
		t.Fatal("localized private address")
	}
	if k, _, _, ok := Representative(Result{Country: "US", Province: "XX"}); !ok || k != "US" {
		t.Fatal("missing national fallback")
	}
}
