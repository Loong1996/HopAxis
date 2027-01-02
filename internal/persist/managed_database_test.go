package persist

import (
	"crypto/rand"
	"strings"
	"testing"
)

func TestManagedCredentialsRestrictedToFixedSockets(t *testing.T) {
	for _, driver := range []string{"postgres", "mysql"} {
		p := PrimaryProfile{Name: "web:hopaxis_managed." + driver, Driver: driver}
		dsn := managedDSN(driver, rand.Text()+rand.Text())
		if !validBindingDSN(p, dsn) || safePrimaryDSN(driver, dsn) {
			t.Fatal("only managed binding may use this socket")
		}
		if validBindingDSN(p, strings.Replace(dsn, "/data/managed", "/etc", 1)) || validBindingDSN(p, dsn+"?extra=1") {
			t.Fatal("unexpected override")
		}
		p.Name = "web:outside." + driver
		if validBindingDSN(p, dsn) {
			t.Fatal("custom profile can use the managed socket")
		}
	}
}
