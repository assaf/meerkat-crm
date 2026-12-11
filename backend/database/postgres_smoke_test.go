package database

import (
	"os"
	"testing"
)

// TestInitDBPostgresSmoke runs the Postgres migrations against DATABASE_URL
// when set (skipped otherwise, e.g. in CI without a database).
func TestInitDBPostgresSmoke(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	db, err := InitDBPostgres(dsn)
	if err != nil {
		t.Fatalf("InitDBPostgres: %v", err)
	}
	if !IsPostgres() {
		t.Fatal("expected postgres dialect")
	}
	var n int64
	if err := db.Raw("SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&n).Error; err != nil {
		t.Fatalf("query: %v", err)
	}
	t.Logf("public tables: %d", n)
	if n < 20 {
		t.Fatalf("expected at least 20 public tables, got %d", n)
	}
}

func TestPostgresLatestVersion(t *testing.T) {
	v, err := postgresLatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if v != 44 {
		t.Fatalf("latest postgres migration = %d, want 44", v)
	}
}

// TestOpenPostgresSmoke exercises the serverless cold-start path against
// DATABASE_URL when set: version check only, no migration setup.
func TestOpenPostgresSmoke(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	db, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatalf("OpenPostgres: %v", err)
	}
	if !IsPostgres() {
		t.Fatal("expected postgres dialect")
	}
	var n int
	if err := db.Raw("SELECT count(*) FROM contacts").Scan(&n).Error; err != nil {
		t.Fatalf("query: %v", err)
	}
	t.Logf("contacts: %d", n)
}
