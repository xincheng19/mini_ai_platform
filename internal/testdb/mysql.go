package testdb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// NewSchema initializes an isolated MySQL test schema and registers its cleanup.
func NewSchema(t testing.TB, ctx context.Context, schemaPath string) *mysql.Config {
	t.Helper()
	dsn := os.Getenv("MINI_AI_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set MINI_AI_TEST_MYSQL_DSN to run the MySQL integration test")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse MySQL test DSN: %v", err)
	}
	cfg.DBName = ""
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.MultiStatements = false

	initSQL, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}

	admin := Open(t, cfg)
	schema := "mini_ai_platform_test_" + strings.ToLower(rand.Text())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+schema); err != nil {
		t.Fatalf("create isolated MySQL test schema: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP DATABASE "+schema); err != nil {
			t.Errorf("drop isolated MySQL test schema: %v", err)
		}
	})

	cfg.DBName = schema
	setupCfg := cfg.Clone()
	setupCfg.MultiStatements = true
	setup := Open(t, setupCfg)
	if _, err := setup.ExecContext(ctx, string(initSQL)); err != nil {
		t.Fatalf("initialize MySQL test schema: %v", err)
	}
	return cfg
}

// Open opens a test connection pool and registers its closure.
func Open(t testing.TB, cfg *mysql.Config) *sql.DB {
	t.Helper()
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatalf("configure MySQL test connection: %v", err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close MySQL test connection: %v", err)
		}
	})
	return db
}
