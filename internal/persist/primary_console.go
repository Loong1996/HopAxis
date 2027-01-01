package persist

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/go-sql-driver/mysql"
)

// Web and file-based profiles have disjoint identifiers. Only the latter
// ever participate in filesystem path construction.
var consoleProfile = regexp.MustCompile(`^web:[A-Za-z0-9_-]{1,48}\.(mysql|postgres)$`)
var dbIdentifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)
var dbHostName = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

type ConsolePrimary struct {
	profile PrimaryProfile
	dsn     string
}

func (c ConsolePrimary) Profile() PrimaryProfile { return c.profile }
func (c ConsolePrimary) Digest() string          { return profileDigest(c.profile, c.dsn) }

// NewConsolePrimary builds a TCP-only DSN from individual fields. Never
// accept driver parameters, arbitrary protocols, sockets, file paths or
// client-side TLS configuration from the browser. No network I/O here.
func NewConsolePrimary(name, driver, host, port, database, user, password string, plain bool) (ConsolePrimary, error) {
	var none ConsolePrimary
	id := "web:" + name + "." + driver
	matched := consoleProfile.FindStringSubmatch(id)
	if matched == nil || matched[1] != driver || !dbIdentifier.MatchString(database) || !dbIdentifier.MatchString(user) ||
		len(password) == 0 || len(password) > 1024 || strings.IndexFunc(password, unicode.IsControl) >= 0 || len(host) > 253 {
		return none, errProfile
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
		if !strings.Contains(host, ":") {
			return none, errProfile
		}
	}
	ip, e := netip.ParseAddr(host)
	if e == nil {
		if ip.Zone() != "" || ip.Is4In6() || !ip.IsGlobalUnicast() && !ip.IsLoopback() {
			return none, errProfile
		}
		host = ip.String()
	} else {
		labels := strings.Split(host, ".")
		for _, part := range labels {
			if !dbHostName.MatchString(part) {
				return none, errProfile
			}
		}
		if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
			return none, errProfile
		}
	}
	if plain && !ip.IsLoopback() {
		return none, errProfile
	}
	if port == "" {
		if driver == "mysql" {
			port = "3306"
		} else {
			port = "5432"
		}
	}
	n, e := strconv.Atoi(port)
	if e != nil || n <= 0 || n > 65535 || strconv.Itoa(n) != port {
		return none, errProfile
	}
	address := net.JoinHostPort(host, port)
	var dsn string
	if driver == "mysql" {
		cfg := mysql.NewConfig()
		cfg.Net, cfg.Addr, cfg.DBName, cfg.User, cfg.Passwd = "tcp", address, database, user, password
		cfg.TLSConfig = "true"
		if plain {
			cfg.TLSConfig = "false"
		}
		cfg.Timeout = 10 * time.Second
		dsn = cfg.FormatDSN()
		parsed, err := mysql.ParseDSN(dsn)
		if err != nil || parsed.Addr != address || parsed.User != user || parsed.Passwd != password || parsed.DBName != database {
			return none, errProfile
		}
	} else {
		ssl := "verify-full"
		if plain {
			ssl = "disable"
		}
		u := url.URL{Scheme: "postgres", Host: address, User: url.UserPassword(user, password), Path: "/" + database, RawQuery: "sslmode=" + ssl + "&connect_timeout=10"}
		dsn = u.String()
	}
	if !safePrimaryDSN(driver, dsn) {
		return none, errProfile
	}
	return ConsolePrimary{profile: PrimaryProfile{Name: id, Driver: driver}, dsn: dsn}, nil
}

func selectProfile(dir, name string, extra []ConsolePrimary) (PrimaryProfile, string, error) {
	if !consoleProfile.MatchString(name) {
		return readProfile(dir, name)
	}
	for _, c := range extra {
		if c.profile.Name == name && safePrimaryDSN(c.profile.Driver, c.dsn) {
			return c.profile, c.dsn, nil
		}
	}
	return PrimaryProfile{}, "", errProfile
}

// Once this target is approved we must be able to open the new primary
// before reading any settings from it. Only the credential of that primary
// is sealed into its existing local switch journal and active binding. A
// controller-specific key stays outside both the database and its exports.
func primaryUnlock(dir string, create bool) (string, error) {
	root := filepath.Join(dir, "database-private")
	if create {
		if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", errProfile
		}
	}
	if !privateDir(root) {
		return "", errProfile
	}
	file := filepath.Join(root, "active.key")
	if create && !exists(file) {
		key := identity.Random() + identity.Random()
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", errProfile
		}
		_, err = f.WriteString(key)
		if errors.Join(err, f.Sync(), f.Close()) != nil || syncDir(root) != nil || syncDir(dir) != nil {
			return "", errProfile
		}
	}
	b, err := privateFile(file)
	if err != nil || len(b) < 52 || len(b) > 128 {
		return "", errProfile
	}
	return string(b), nil
}

func bindingPurpose(p PrimaryProfile) string { return "primary/web/v1/" + p.Name + "/" + p.ID }
func bindConsolePrimary(dir string, p PrimaryProfile, dsn string) (string, error) {
	if !consoleProfile.MatchString(p.Name) || !validInstallation.MatchString(p.ID) || !safePrimaryDSN(p.Driver, dsn) {
		return "", errProfile
	}
	key, err := primaryUnlock(dir, true)
	if err != nil {
		return "", err
	}
	return identity.SealMaterial(key, bindingPurpose(p), dsn)
}
func boundProfile(dir string, p PrimaryProfile, sealed string) (PrimaryProfile, string, error) {
	match := consoleProfile.FindStringSubmatch(p.Name)
	if match == nil {
		if sealed != "" {
			return PrimaryProfile{}, "", errProfile
		}
		return readProfile(dir, p.Name)
	}
	if sealed == "" || match[1] != p.Driver || !validInstallation.MatchString(p.ID) {
		return PrimaryProfile{}, "", errProfile
	}
	key, err := primaryUnlock(dir, false)
	if err != nil {
		return PrimaryProfile{}, "", errProfile
	}
	dsn, err := identity.OpenMaterial(key, bindingPurpose(p), sealed)
	if err != nil || !safePrimaryDSN(p.Driver, dsn) {
		return PrimaryProfile{}, "", errProfile
	}
	return p, dsn, nil
}

// Prevent edits that would make an existing alias disagree with the
// credential used on restart. This reads only the local binding, never SQL.
func ActiveConsolePrimary(dir string) (string, string, error) {
	file := filepath.Join(dir, "controller.db")
	if !exists(file + ".primary") {
		return "", "", nil
	}
	b, e := readPrimary(file)
	if e != nil {
		return "", "", e
	}
	if !consoleProfile.MatchString(b.Target.Name) {
		return "", "", nil
	}
	p, d, e := boundProfile(dir, b.Target, b.LocalSecret)
	if e != nil {
		return "", "", e
	}
	return p.Name, profileDigest(p, d), nil
}
