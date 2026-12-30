package control

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestMergeMappingPages(t *testing.T) {
	target := isolatedMergeSite(t)
	guest := testConsole(t, target)
	admin := guest.login(t)
	catalog := spec.Catalog{Nodes: []spec.Node{{ID: "base", Name: "Controlled fixture", Address: "192.0.2.45", Pool: "6100-6250"}}}
	for i := range mergeMappingPageSize + 4 {
		catalog.Destinations = append(catalog.Destinations, spec.Destination{ID: fmt.Sprintf("demo-%d", i), Name: fmt.Sprint(i), Target: fmt.Sprintf("192.0.2.90:%d", 4100+i)})
	}
	raw := []byte(accessJSON(catalog))
	input := MergeRequest{Format: "catalog", Source: "test-namespace", SHA256: identity.Hash(string(raw))}
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	observer := loginStaff(t, guest, staffCredentials)
	guest.call(t, "GET /merge", "", 401)
	observer.call(t, "GET /merge", "", 403)
	for _, action := range []string{"preview", "apply"} {
		callMerge(t, observer, action, input, raw, 403)
		callMerge(t, guest, action, input, raw, 401)
	}
	for _, header := range []string{"Origin", "Authorization", "Sec-Fetch-Site"} {
		admin.call(t, "POST /merge/preview", "", 403, func(r *http.Request) { r.Header.Set(header, "cross-site") })
	}
	confirmed, first := reviewMerge(t, admin, input, raw)
	if len(first.Mapping) != mergeMappingPageSize || first.More != 5 || first.Mapped != 505 || first.MappingPage != 1 {
		t.Fatal("incorrect first page", len(first.Mapping), first.More)
	}
	input.MappingPage = 2
	next := callMerge(t, admin, "preview", input, raw, 200)
	if len(next.Mapping) != 5 || next.Preview != "" || next.Digest != first.Digest || next.More != 0 {
		t.Fatal("second page changed outcome, created an approval or lost records", next.Mapping)
	}
	input.MappingPage = 3
	callMerge(t, admin, "preview", input, raw, 422)
	result := callMerge(t, admin, "apply", confirmed, raw, 200)
	if result.Status != "applied" {
		t.Fatal("could not confirm from original page")
	}
	path := "GET /merge?id=" + result.ID + "&page="
	observer.call(t, path+"2", "", 403)
	admin.call(t, path+"3", "", 422)
	data, _ := admin.call(t, path+"2", "", 200)
	saved := accessRead[MergeReport](t, data)
	if !slices.Equal(next.Mapping, saved.Mapping) || saved.MappingPage != 2 || saved.More != 0 || saved.Digest != first.Digest {
		t.Fatal("receipt lost mapping page")
	}
	if warnings, e := mergeRollbackWarnings(target.db); e != nil || len(warnings) != 0 {
		t.Fatal("ordinary catalog incorrectly blocked downgrade", warnings)
	}
	t.Log("505 mappings before confirmation and on receipt. Staff, guest and cross-origin access denied")
}
