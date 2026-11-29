package ledger

import (
	"context"
	"database/sql"
	"hash/fnv"
	"net/url"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

// TestOwnerDatabaseIsolation proves the ledger owner's real migration entrypoint
// installs its tables into the isolated opl_ledger database under its flat
// login role and refuses cross-schema and cross-database access.
func TestOwnerDatabaseIsolation(t *testing.T) {
	adminDSN := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	ctx := context.Background()

	const (
		database     = "opl_ledger"
		otherDB      = "opl_ledger_other"
		ledgerRole   = "opl_ledger"
		neighborRole = "opl_ledger_neighbor"
		neighborSch  = "opl_isolation_neighbor"
		password     = ownerstoretest.WriterPassword
	)

	adminDB, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })

	lockConn, err := adminDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte("opl-owner-isolation\x00" + database))
	if _, err := lockConn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, int64(hash.Sum64())); err != nil {
		_ = lockConn.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = lockConn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, int64(hash.Sum64()))
		_ = lockConn.Close()
	})

	dropDB := func(name string) {
		_, _ = lockConn.ExecContext(context.Background(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1`, name)
		_, _ = lockConn.ExecContext(context.Background(), `DROP DATABASE IF EXISTS "`+name+`"`)
	}
	dropDB(database)
	dropDB(otherDB)
	for _, role := range []string{ledgerRole, neighborRole} {
		_, _ = lockConn.ExecContext(ctx, `DROP OWNED BY "`+role+`"`)
		_, _ = lockConn.ExecContext(ctx, `DROP ROLE IF EXISTS "`+role+`"`)
		if _, err := lockConn.ExecContext(ctx, `CREATE ROLE "`+role+`" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '`+password+`'`); err != nil {
			t.Fatalf("create role %s: %v", role, err)
		}
	}
	t.Cleanup(func() {
		dropDB(database)
		dropDB(otherDB)
		for _, role := range []string{ledgerRole, neighborRole} {
			_, _ = lockConn.ExecContext(context.Background(), `DROP OWNED BY "`+role+`"`)
			_, _ = lockConn.ExecContext(context.Background(), `DROP ROLE IF EXISTS "`+role+`"`)
		}
	})

	if _, err := lockConn.ExecContext(ctx, `CREATE DATABASE "`+database+`" OWNER "`+ledgerRole+`"`); err != nil {
		t.Fatalf("create %s: %v", database, err)
	}
	if _, err := lockConn.ExecContext(ctx, `REVOKE ALL ON DATABASE "`+database+`" FROM PUBLIC`); err != nil {
		t.Fatalf("revoke public on %s: %v", database, err)
	}
	if _, err := lockConn.ExecContext(ctx, `CREATE DATABASE "`+otherDB+`" OWNER "`+neighborRole+`"`); err != nil {
		t.Fatalf("create %s: %v", otherDB, err)
	}
	if _, err := lockConn.ExecContext(ctx, `REVOKE ALL ON DATABASE "`+otherDB+`" FROM PUBLIC`); err != nil {
		t.Fatalf("revoke public on %s: %v", otherDB, err)
	}

	scopedAdmin := ledgerIsolationDSN(t, adminDSN, database, "")
	scopedAdminDB, err := sql.Open("pgx", scopedAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopedAdminDB.ExecContext(ctx, `
		CREATE SCHEMA IF NOT EXISTS "`+neighborSch+`" AUTHORIZATION "`+neighborRole+`";
		SET ROLE "`+neighborRole+`";
		CREATE TABLE IF NOT EXISTS "`+neighborSch+`".owner_records (id text PRIMARY KEY);
		INSERT INTO "`+neighborSch+`".owner_records (id) VALUES ('neighbor-record') ON CONFLICT DO NOTHING;
		RESET ROLE;`); err != nil {
		_ = scopedAdminDB.Close()
		t.Fatalf("plant neighbor schema: %v", err)
	}
	_ = scopedAdminDB.Close()

	ledgerDSN := ledgerIsolationDSN(t, adminDSN, database, ledgerRole)
	db, err := sql.Open("pgx", ledgerDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewPostgresStore(db)
	if err := store.Install(ctx); err != nil {
		t.Fatalf("install ledger migrations: %v", err)
	}

	for _, table := range []string{"evidence_receipts", "review_policies", "reconciliation_reports", "idempotency_keys", "evidence_index_entries"} {
		var present bool
		if err := db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&present); err != nil {
			t.Fatal(err)
		}
		if !present {
			t.Fatalf("ledger table %s was not created by Install", table)
		}
	}

	receipt, err := store.RecordReceipt(ctx, ReceiptInput{
		Type:           "evidence.isolation_probe.v1",
		Status:         "completed",
		Surface:        "internal",
		WorkspaceID:    "ws-isolation",
		IdempotencyKey: "ledger-isolation-probe-1",
	})
	if err != nil {
		t.Fatalf("record ledger receipt as opl_ledger: %v", err)
	}
	if receipt.ReceiptID == "" {
		t.Fatal("expected persisted receipt id")
	}

	var superuser, createdb, createrole, replication bool
	if err := db.QueryRowContext(ctx, `SELECT rolsuper, rolcreatedb, rolcreaterole, rolreplication FROM pg_roles WHERE rolname = current_user`).Scan(&superuser, &createdb, &createrole, &replication); err != nil {
		t.Fatal(err)
	}
	if superuser || createdb || createrole || replication {
		t.Fatalf("opl_ledger role has elevated attributes: super=%v createdb=%v createrole=%v replication=%v", superuser, createdb, createrole, replication)
	}

	var neighborID string
	if err := db.QueryRowContext(ctx, `SELECT id FROM "`+neighborSch+`".owner_records LIMIT 1`).Scan(&neighborID); err == nil {
		t.Fatalf("opl_ledger read neighbor record %q", neighborID)
	} else if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("unexpected neighbor read error: %v", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE "`+neighborSch+`".intrusion (id integer)`); err == nil {
		t.Fatal("opl_ledger created table in neighbor schema")
	} else if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("unexpected neighbor create error: %v", err)
	}

	foreignDB, err := sql.Open("pgx", ledgerIsolationDSN(t, adminDSN, otherDB, ledgerRole))
	if err == nil {
		err = foreignDB.PingContext(ctx)
		_ = foreignDB.Close()
	}
	if err == nil {
		t.Fatalf("opl_ledger connected to foreign database %s", otherDB)
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("foreign connect failed for unexpected reason: %v", err)
	}
}

func ledgerIsolationDSN(t *testing.T, baseDSN, database, user string) string {
	t.Helper()
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + database
	if user != "" {
		host := parsed.Hostname()
		port := parsed.Port()
		if port == "" {
			port = "5432"
		}
		parsed.Host = host + ":" + port
		parsed.User = url.UserPassword(user, ownerstoretest.WriterPassword)
	}
	return parsed.String()
}
