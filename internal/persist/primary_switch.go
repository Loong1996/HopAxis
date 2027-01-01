package persist

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const sqliteBindingKey = "controller-primary/sqlite-binding-v1"

// A switch never edits deployment secrets or environment variables. An
// operator can remove the original environment after the first web switch.
// A different environment is a configuration conflict, never a new primary.
type primaryBinding struct {
	Target      PrimaryProfile
	Environment string
	Job         string
	LocalSecret string `json:",omitempty"`
}

type primaryJournal struct {
	primaryBinding
	Source       PrimaryProfile
	Retired      bool
	SQLiteDigest string
	SourceSecret string `json:",omitempty"`
}

func originalEnv() string {
	driver, file := os.Getenv("HOPAXIS_DB_DRIVER"), os.Getenv("HOPAXIS_DB_DSN_FILE")
	if driver == "" && file == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(driver+"\x00"+file)))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func readPrimary(path string) (primaryBinding, error) {
	var binding primaryBinding
	data, err := privateFile(path + ".primary")
	if err != nil || json.Unmarshal(data, &binding) != nil || !binding.valid() {
		return binding, errSwitch
	}
	return binding, nil
}

func (b primaryBinding) valid() bool {
	p := b.Target
	valid := p.Driver == "sqlite" && p.Name == "sqlite"
	if m := profileName.FindStringSubmatch(p.Name); m != nil {
		valid = p.Driver == m[2]
	}
	if m := consoleProfile.FindStringSubmatch(p.Name); m != nil {
		valid = p.Driver == m[1] && strings.HasPrefix(b.LocalSecret, "enc1.")
	} else if b.LocalSecret != "" {
		return false
	}
	return valid && validInstallation.MatchString(p.ID) && validInstallation.MatchString(b.Job) && (originalEnv() == "" || originalEnv() == b.Environment)
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func publishFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".binding-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func publishRecord(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return publishFile(path, data)
}

func digestSQLite(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", errSwitch
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (s *Store) Primary() (PrimaryProfile, string, error) {
	path := strings.TrimSuffix(s.lock.Name(), ".lock")
	if exists(path + ".primary") {
		b, err := readPrimary(path)
		return b.Target, b.Job, err
	}
	if !s.External() {
		return localProfile(), "", nil
	}
	driver, id, err := s.binding()
	return PrimaryProfile{Driver: driver, ID: id}, "", err
}

// Called only with the application drained and both writer locks held. Once
// an intent is visible, the old handler MUST stop even on ambiguous I/O. The
// next Open resolves it under controller.db.lock, before opening any writer.
func (s *Store) CommitPrimary(ctx context.Context, target *PrimaryTarget, job string) (restart bool, err error) {
	path := strings.TrimSuffix(s.lock.Name(), ".lock")
	dir := filepath.Dir(path)
	stage := filepath.Join(dir, "database-history", job)
	abs, err := filepath.Abs(target.dir)
	if err != nil || !target.restored || abs != stage || !privateDir(stage) || exists(path+".switch") || exists(filepath.Join(stage, "old.db")) {
		return false, errSwitch
	}
	source, _, err := s.Primary()
	if err != nil {
		return false, err
	}
	j := primaryJournal{primaryBinding: primaryBinding{Target: target.profile, Job: job, Environment: originalEnv()}, Source: source}
	if consoleProfile.MatchString(source.Name) {
		previous, e := readPrimary(path)
		if e != nil || previous.Target != source {
			return false, errSwitch
		}
		// Verify the existing active key before attempting to provision a new one.
		if _, _, e = boundProfile(dir, source, previous.LocalSecret); e != nil {
			return false, errSwitch
		}
		j.SourceSecret = previous.LocalSecret
	}
	if target.webDSN != "" {
		j.LocalSecret, err = bindConsolePrimary(dir, target.profile, target.webDSN)
		if err != nil {
			return false, err
		}
	}
	if !j.valid() {
		return false, errSwitch
	}
	if target.local != nil {
		if err = target.local.Close(); err != nil {
			return false, err
		}
		if j.SQLiteDigest, err = digestSQLite(filepath.Join(stage, "next.db")); err != nil {
			return false, err
		}
	} else {
		_, dsn, e := boundProfile(dir, target.profile, j.LocalSecret)
		if e != nil || profileDigest(target.profile, dsn) != target.digest {
			return false, errProfile
		}
	}
	if err = s.VerifyPrimary(ctx); err != nil {
		return false, err
	}
	if !s.External() {
		if err = checkpoint(ctx, s.DB); err != nil {
			return false, err
		}
		j.Retired = true // Directory lock and durable intent fence the SQLite writer.
	}
	if err = syncDir(stage); err != nil {
		return false, err
	}
	if err = syncDir(filepath.Dir(stage)); err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = publishRecord(path+".switch", j); err != nil {
		return exists(path + ".switch"), err
	}
	if s.External() {
		err = withSession(ctx, s.DB, func(c *sql.Conn) error {
			q, _ := bind("UPDATE hopaxis_runtime SET version=? WHERE singleton=1 AND installation=? AND version=?", source.Driver == "postgres")
			return updateOne(ctx, c, q, "retired-"+job, source.ID, schemaSignature)
		})
		if err != nil {
			return true, err
		}
		j.Retired = true
		if err = publishRecord(path+".switch", j); err != nil {
			return true, err
		}
	}
	return true, nil
}

// Recovery uses the old connection only to determine whether the retirement
// transaction committed. If it did not, discard the intent, leaving the target
// unusable. An inaccessible or mismatched database is never guessed at.
func runtimeBinding(ctx context.Context, dir string, p PrimaryProfile, job string, activate bool, sealed string) (bool, error) {
	var dsn string
	if !activate && p.Name == "" {
		data, err := os.ReadFile(os.Getenv("HOPAXIS_DB_DSN_FILE"))
		if err != nil {
			return false, errProfile
		}
		dsn = strings.TrimRight(string(data), "\r\n")
	} else {
		profile, d, err := boundProfile(dir, p, sealed)
		if err != nil || p.Driver != profile.Driver {
			return false, errProfile
		}
		dsn = d
	}
	db, err := sql.Open(p.Driver, dsn)
	if err != nil {
		return false, errProfile
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return false, targetConnectionError(err)
	}
	defer c.Close()
	pg := p.Driver == "postgres"
	if err = (&session{conn: c}).acquire(ctx, pg); err != nil {
		return false, errSwitch
	}
	var id, version string
	if err = c.QueryRowContext(ctx, "SELECT installation,version FROM hopaxis_runtime WHERE singleton=1").Scan(&id, &version); err != nil || id != p.ID {
		return false, errSwitch
	}
	if !activate {
		if version == schemaSignature {
			return false, nil
		}
		if version != "retired-"+job {
			return false, errSwitch
		}
	} else if version == "pending" {
		q, _ := bind("UPDATE hopaxis_runtime SET version=? WHERE singleton=1 AND installation=? AND version='pending'", pg)
		if err = updateOne(ctx, c, q, schemaSignature, p.ID); err != nil {
			return false, errSwitch
		}
	} else if version != schemaSignature {
		return false, errSwitch
	}
	return true, nil
}

func finishSwitch(path, schema string) error {
	dir := filepath.Dir(path)
	var j primaryJournal
	data, err := privateFile(path + ".switch")
	if err != nil || json.Unmarshal(data, &j) != nil || !j.valid() || schemaID(schema) != schemaSignature {
		return errSwitch
	}
	stage := filepath.Join(dir, "database-history", j.Job)
	if !privateDir(filepath.Dir(stage)) || !privateDir(stage) {
		return errSwitch
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if !j.Retired {
		if (j.Source.Driver != "mysql" && j.Source.Driver != "postgres") || !validInstallation.MatchString(j.Source.ID) {
			return errSwitch
		}
		retired, err := runtimeBinding(ctx, dir, j.Source, j.Job, false, j.SourceSecret)
		if err != nil {
			return err
		}
		if !retired {
			if err = os.Remove(path + ".switch"); err != nil {
				return err
			}
			return syncDir(dir)
		}
		j.Retired = true
		if err = publishRecord(path+".switch", j); err != nil {
			return err
		}
	}
	if j.Source.Driver != "sqlite" && j.Source.Driver != "mysql" && j.Source.Driver != "postgres" {
		return errSwitch
	}
	if j.Source.Driver == "sqlite" && !exists(filepath.Join(stage, "old.db")) {
		// The old SQLite handle was checkpointed before intent and has closed.
		// Keep the old file privately for offline recovery. Never pair its WAL
		// or shared-memory file with the incoming database.
		for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
			if suffix != "" && !exists(path+suffix) {
				continue
			}
			if err = os.Rename(path+suffix, filepath.Join(stage, "old.db"+suffix)); err != nil {
				return err
			}
		}
		if err = syncDir(stage); err != nil {
			return err
		}
		if err = syncDir(dir); err != nil {
			return err
		}
	}
	if j.Target.Driver == "sqlite" {
		next := filepath.Join(stage, "next.db")
		if !exists(path) {
			if exists(path+"-wal") || exists(path+"-shm") || exists(path+"-journal") {
				return errSwitch
			}
			if err = os.Rename(next, path); err != nil {
				return err
			}
			if err = syncDir(dir); err != nil {
				return err
			}
		}
		digest, e := digestSQLite(path)
		if e != nil || digest != j.SQLiteDigest {
			return errSwitch
		}
		if exists(path + ".external") {
			if err = os.Remove(path + ".external"); err != nil {
				return err
			}
		}
	} else {
		if exists(path) {
			return errSwitch
		}
		if _, err = runtimeBinding(ctx, dir, j.Target, j.Job, true, j.LocalSecret); err != nil {
			return err
		}
		if err = publishFile(path+".external", []byte(j.Target.Driver+" "+j.Target.ID+"\n")); err != nil {
			return err
		}
	}
	if err = publishRecord(path+".primary", j.primaryBinding); err != nil {
		return err
	}
	if err = os.Remove(path + ".switch"); err != nil {
		return err
	}
	return syncDir(dir)
}

// An approved target always contains an administrator identity. Never let
// first-run password provisioning initialize an empty or truncated replica.
func checkPrimaryIdentity(db DB) error {
	var raw json.RawMessage
	if Load(db, "auth", &raw) != nil || len(raw) == 0 {
		return errSwitch
	}
	return nil
}

func managedDB(path, schema string, check ControllerCheck) (*sql.DB, error) {
	b, err := readPrimary(path)
	if err != nil {
		return nil, err
	}
	p := b.Target
	if p.Driver == "sqlite" {
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || exists(path+".external") {
			return nil, errSwitch
		}
		return nil, nil
	}
	marker, err := privateFile(path + ".external")
	if err != nil || string(marker) != p.Driver+" "+p.ID+"\n" || exists(path) || schemaID(schema) != schemaSignature {
		return nil, errSwitch
	}
	_, dsn, err := boundProfile(filepath.Dir(path), p, b.LocalSecret)
	if err != nil {
		return nil, err
	}
	db, err := openSession(path, p.Driver, dsn, check)
	if err != nil {
		return nil, err
	}
	if err = checkPrimaryIdentity(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
