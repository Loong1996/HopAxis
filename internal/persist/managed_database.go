package persist

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Only application-created socket DSNs are allowed. Do not relax the TCP
// policy for DSNs supplied by callers or operator profiles.
var managedKey = regexp.MustCompile("^[A-Z2-7]{52}$")

func managedDSN(driver, key string) string {
	switch driver {
	case "mysql":
		return "hopaxis:" + key + "@unix(/data/managed/mysql/socket/mysql.sock)/hopaxis?timeout=10s"
	case "postgres":
		return "host=/data/managed/postgres/socket port=5432 user=hopaxis dbname=hopaxis sslmode=disable connect_timeout=10 password=" + key
	}
	return ""
}
func validManaged(p PrimaryProfile, dsn string) bool {
	if p.Name != "web:hopaxis_managed."+p.Driver {
		return false
	}
	_, key, found := strings.Cut(dsn, "password=")
	if p.Driver == "mysql" {
		key, _, found = strings.Cut(strings.TrimPrefix(dsn, "hopaxis:"), "@")
	}
	if !found {
		return false
	}
	return managedKey.MatchString(key) && managedDSN(p.Driver, key) == dsn
}

func validBindingDSN(p PrimaryProfile, dsn string) bool {
	return safePrimaryDSN(p.Driver, dsn) || validManaged(p, dsn)
}

func ManagedPrimary(dir, driver string, create bool) (ConsolePrimary, error) {
	var none ConsolePrimary
	if filepath.Dir(dir) == "/data/installations" && validInstallation.MatchString(filepath.Base(dir)) {
		dir = "/data"
	}
	if dir != "/data" || driver != "mysql" && driver != "postgres" {
		return none, errProfile
	}
	base := filepath.Join(dir, "managed")
	if create {
		if err := os.Mkdir(base, 0700); err != nil && !os.IsExist(err) {
			return none, err
		}
	}
	if !privateDir(base) {
		return none, errProfile
	}
	target := filepath.Join(base, driver)
	if _, err := os.Lstat(target); create && os.IsNotExist(err) {
		// Stage two independent, random passwords inside the private parent. Only
		// the driver-specific subdirectory is mounted in the database container.
		stage, e := os.MkdirTemp(base, ".init-")
		if e != nil {
			return none, e
		}
		defer os.RemoveAll(stage)
		socket := filepath.Join(stage, "socket")
		if os.Mkdir(socket, 0700) != nil || os.Chmod(socket, os.ModeSticky|0777) != nil || os.Chmod(stage, 0711) != nil {
			return none, errProfile
		}
		for _, file := range []string{"password", "root"} {
			path := filepath.Join(stage, file)
			if os.WriteFile(path, []byte(rand.Text()+rand.Text()), 0400) != nil || os.Chmod(path, 0444) != nil {
				return none, errProfile
			}
		}
		if err = os.Rename(stage, target); err != nil {
			return none, err
		}
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return none, errProfile
	}
	file := filepath.Join(target, "password")
	info, err = os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 52 || info.Mode().Perm()&0222 != 0 {
		return none, errProfile
	}
	key, err := os.ReadFile(file)
	if err != nil || !managedKey.Match(key) {
		return none, errProfile
	}
	return ConsolePrimary{profile: PrimaryProfile{Name: "web:hopaxis_managed." + driver, Driver: driver}, dsn: managedDSN(driver, string(key))}, nil
}
