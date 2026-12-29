package persist

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// No input SQL reaches a server. A controller call must match a reviewed
// statement and arity. The only generated tokens are PostgreSQL bind numbers.
//
//go:embed statements.sql
var statements string

//go:embed mysql.sql
var mysqlSchema string

//go:embed postgres.sql
var postgresSchema string

// Signature of the SQLite module declarations this pair of native schemas
// implements. Review new tables, triggers and indexes before accepting a change.
const schemaSignature = "2c0e42bd58848563821c9a7fd4a7e9b2f8b40b890985f8afe5ef5d7102d870f1"

func schemaID(schema string) string {
	parts := []string{"CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY, v BLOB NOT NULL)"}
	for _, part := range strings.Split(schema, ";") {
		if part = normalize(part); part != "" {
			parts = append(parts, part)
		}
	}
	sort.Strings(parts)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
}

// Preserve string literals and only normalize whitespace between tokens.
func normalize(q string) string {
	var b strings.Builder
	var literal, space bool
	for _, c := range q {
		if !literal && (c == ' ' || c == '\r' || c == '\n' || c == '\t') {
			space = b.Len() > 0
			continue
		}
		if c == '\'' {
			literal = !literal
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(c)
	}
	return b.String()
}

type statement struct {
	sql                        string
	arity                      int
	ignoreDuplicate, returning bool
}

func bind(q string, pg bool) (string, int) {
	var b strings.Builder
	var literal bool
	n := 0
	for _, c := range q {
		if c == '\'' {
			literal = !literal
		}
		if c == '?' && !literal {
			n++
			if pg {
				b.WriteByte('$')
				b.WriteString(strconv.Itoa(n))
				continue
			}
		}
		b.WriteRune(c)
	}
	return b.String(), n
}

type catalog map[string]statement

func compileCatalog(pg bool) (catalog, error) {
	out := catalog{}
	var key string
	for _, line := range strings.Split(statements, "\n") {
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		if strings.HasPrefix(line, "  ") {
			engine, native, ok := strings.Cut(line[2:], " ")
			if !ok || key == "" || (engine != "mysql" && engine != "postgres") {
				return nil, errors.New("无效的主库语句声明")
			}
			if pg != (engine == "postgres") {
				continue
			}
			line = native
		} else {
			key = line
			if _, exists := out[key]; exists {
				return nil, fmt.Errorf("重复声明主库语句 %q", key)
			}
		}
		_, n := bind(key, false)
		sql, m := bind(line, pg)
		if n != m {
			return nil, fmt.Errorf("主库语句参数不匹配 %q", key)
		}
		out[key] = statement{
			sql: sql, arity: n,
			ignoreDuplicate: !pg && (strings.HasPrefix(key, "INSERT OR IGNORE ") || strings.HasSuffix(key, " ON CONFLICT DO NOTHING")),
			returning:       pg && key == "INSERT INTO jobs(id,body) VALUES(?,?)",
		}
	}
	return out, nil
}

func (c catalog) lookup(query string, n int) (statement, error) {
	if query == "VACUUM INTO ?" {
		return statement{}, errors.New("外部运行主库请使用数据库原生备份与恢复工具")
	}
	v, ok := c[query]
	if !ok {
		v, ok = c[normalize(query)]
	}
	if !ok || v.arity != n {
		return statement{}, fmt.Errorf("外部主库拒绝未登记的 SQL 或参数数量不匹配 (%x)", sha256.Sum256([]byte(query)))
	}
	return v, nil
}
