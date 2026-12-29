package persist

import (
	"strings"
	"testing"
)

func TestExternalArchiveLayout(t *testing.T) {
	tables, err := archiveTables()
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != strings.Count(mysqlSchema, "CREATE TABLE ") || len(tables) != strings.Count(postgresSchema, "CREATE TABLE ") {
		t.Fatal("missing table")
	}
	seen := map[string]bool{}
	sequences := 0
	for _, table := range tables {
		if seen[table.name] || table.name == "" || len(table.columns) == 0 || len(table.columns) != len(table.types) {
			t.Fatalf("invalid table %#v", table)
		}
		seen[table.name] = true
		if table.sequence != "" {
			sequences++
		}
		if strings.Count(table.query(false, true), "?") != len(table.columns) || strings.Count(table.query(true, true), "$") != len(table.columns) {
			t.Fatal(table.name)
		}
		if strings.Contains(table.query(false, false), "pending_node") {
			t.Fatal("generated column included")
		}
	}
	if sequences != strings.Count(mysqlSchema, "AUTO_INCREMENT") || sequences != strings.Count(postgresSchema, "AS IDENTITY") {
		t.Fatal("lost counter")
	}
	if len(ExternalArchiveSchema()) != 64 {
		t.Fatal("invalid schema digest")
	}
}
