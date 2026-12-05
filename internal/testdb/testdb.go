// Package testdb gives each test a fresh, empty set of tables in a real
// Postgres database.
package testdb

import (
	"net/url"
	"os"
	"testing"

	"inventory-management-system/internal/database"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// Open drops and recreates the given Postgres schema, creates the tables in
// it and returns a connection that uses it. Each test package passes its own
// schema name so packages can run in parallel without touching each other.
//
// The test is skipped when TEST_DATABASE_URL is not set.
func Open(t *testing.T, schema string) *gorm.DB {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to run database tests")
	}

	admin, err := database.Connect(base)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	quoted := pgx.Identifier{schema}.Sanitize()
	for _, sql := range []string{"DROP SCHEMA IF EXISTS " + quoted + " CASCADE", "CREATE SCHEMA " + quoted} {
		if err := admin.Exec(sql).Error; err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	database.Close(admin)

	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("TEST_DATABASE_URL must be a postgres:// URL: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	db, err := database.Connect(u.String())
	if err != nil {
		t.Fatalf("connect to test schema: %v", err)
	}
	t.Cleanup(func() { database.Close(db) })
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}
