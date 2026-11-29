package ownerstoretest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type declaredOwnerDB struct {
	name            string
	database        string
	schemaOwnerRole string
	writerRole      string
	runtimeRole     string
	flatLogin       bool
}

func parseOwnerDatabasesScript(t *testing.T) []declaredOwnerDB {
	t.Helper()
	scriptPath := filepath.Join("..", "..", "..", "..", "deploy", "portable", "owner-databases.sh")
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read %s: %v", scriptPath, err)
	}
	content := string(raw)
	if strings.Contains(content, "control_plane") || strings.Contains(content, "console_bff") {
		t.Fatalf("owner-databases.sh must not declare retired control_plane or stateless console_bff")
	}

	ownersMatch := regexp.MustCompile(`(?m)^owners="([^"]+)"`).FindStringSubmatch(content)
	if len(ownersMatch) != 2 {
		t.Fatalf("missing owners= line in %s", scriptPath)
	}
	schemaOwners := strings.Fields(ownersMatch[1])

	flatMatch := regexp.MustCompile(`(?m)^for owner in ([a-z_ ]+); do`).FindAllStringSubmatch(content, -1)
	var flatOwners []string
	for _, m := range flatMatch {
		for _, token := range strings.Fields(m[1]) {
			if token == "ledger" {
				flatOwners = append(flatOwners, token)
			}
		}
	}

	var result []declaredOwnerDB
	for _, owner := range schemaOwners {
		result = append(result, declaredOwnerDB{
			name:            owner,
			database:        "opl_matrix_" + owner,
			schemaOwnerRole: "opl_matrix_" + owner + "_owner",
			writerRole:      "opl_matrix_" + owner + "_writer",
			runtimeRole:     "opl_matrix_" + owner + "_runtime",
		})
	}
	for _, owner := range flatOwners {
		result = append(result, declaredOwnerDB{
			name:            owner,
			database:        "opl_matrix_" + owner,
			schemaOwnerRole: "opl_matrix_" + owner,
			runtimeRole:     "opl_matrix_" + owner,
			flatLogin:       true,
		})
	}

	gotNames := make([]string, 0, len(result))
	for _, item := range result {
		gotNames = append(gotNames, item.name)
	}
	sort.Strings(gotNames)
	expected := []string{
		"build", "capability", "fabric", "gateway", "ledger",
		"resource_catalog", "runtime_control", "serve", "tenant", "workspace",
	}
	if !reflect.DeepEqual(gotNames, expected) {
		t.Fatalf("owner-databases.sh declared owners = %v, want %v", gotNames, expected)
	}
	return result
}

// TestAllOwnersCrossDatabaseIsolation verifies against a real PostgreSQL instance
// that all 10 Cloud owners declared in deploy/portable/owner-databases.sh isolate
// both databases and roles: each owner role writes its own table, has no elevated
// cluster attributes, and receives permission denied connecting to any of the
// other 9 owners' databases.
func TestAllOwnersCrossDatabaseIsolation(t *testing.T) {
	owners := parseOwnerDatabasesScript(t)
	adminDSN := EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	ctx := context.Background()

	adminPool, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adminPool.Close() })

	lockConn, err := adminPool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const matrixLockKey = int64(489217341)
	if _, err := lockConn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, matrixLockKey); err != nil {
		_ = lockConn.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = lockConn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, matrixLockKey)
		_ = lockConn.Close()
	})

	cleanup := func() {
		for _, o := range owners {
			_, _ = lockConn.ExecContext(context.Background(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1`, o.database)
			_, _ = lockConn.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+quote(o.database))
		}
		for _, o := range owners {
			roles := []string{o.runtimeRole}
			if !o.flatLogin {
				roles = append(roles, o.writerRole, o.schemaOwnerRole)
			}
			for _, r := range roles {
				_, _ = lockConn.ExecContext(context.Background(), `DROP OWNED BY `+quote(r))
				_, _ = lockConn.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+quote(r))
			}
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	for _, o := range owners {
		if o.flatLogin {
			if _, err := lockConn.ExecContext(ctx, `CREATE ROLE `+quote(o.runtimeRole)+` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '`+WriterPassword+`'`); err != nil {
				t.Fatalf("create flat role %s: %v", o.runtimeRole, err)
			}
			if _, err := lockConn.ExecContext(ctx, `CREATE DATABASE `+quote(o.database)+` OWNER `+quote(o.runtimeRole)); err != nil {
				t.Fatalf("create db %s: %v", o.database, err)
			}
			if _, err := lockConn.ExecContext(ctx, `REVOKE ALL ON DATABASE `+quote(o.database)+` FROM PUBLIC`); err != nil {
				t.Fatal(err)
			}
			ownerConnDSN, err := withDatabaseAndUser(adminDSN, o.database, o.runtimeRole)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("pgx", ownerConnDSN)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS owner_probe (id TEXT PRIMARY KEY)`)
			_ = db.Close()
			if err != nil {
				t.Fatalf("create table in %s: %v", o.database, err)
			}
			continue
		}

		for _, stmt := range []string{
			fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '%s'`, quote(o.schemaOwnerRole), WriterPassword),
			fmt.Sprintf(`CREATE ROLE %s NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION`, quote(o.writerRole)),
			fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '%s'`, quote(o.runtimeRole), WriterPassword),
			fmt.Sprintf(`GRANT %s TO %s WITH ADMIN OPTION`, quote(o.writerRole), quote(o.schemaOwnerRole)),
			fmt.Sprintf(`GRANT %s TO %s`, quote(o.writerRole), quote(o.runtimeRole)),
			fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, quote(o.database), quote(o.schemaOwnerRole)),
			fmt.Sprintf(`REVOKE ALL ON DATABASE %s FROM PUBLIC`, quote(o.database)),
			fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, quote(o.database), quote(o.writerRole)),
		} {
			if _, err := lockConn.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("provision %s (%s): %v", o.name, stmt, err)
			}
		}

		schemaDSN, err := withDatabaseAndUser(adminDSN, o.database, o.schemaOwnerRole)
		if err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("pgx", schemaDSN)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(ctx, fmt.Sprintf(`
			CREATE SCHEMA IF NOT EXISTS %s AUTHORIZATION %s;
			REVOKE ALL ON SCHEMA public FROM PUBLIC;
			CREATE TABLE IF NOT EXISTS %s.owner_probe (id TEXT PRIMARY KEY);
			GRANT USAGE ON SCHEMA %s TO %s;
			GRANT SELECT, INSERT ON ALL TABLES IN SCHEMA %s TO %s;
		`, quote(o.name), quote(o.schemaOwnerRole), quote(o.name), quote(o.name), quote(o.writerRole), quote(o.name), quote(o.writerRole)))
		_ = db.Close()
		if err != nil {
			t.Fatalf("seed schema %s: %v", o.name, err)
		}
	}

	for _, actor := range owners {
		ownDSN, err := withDatabaseAndUser(adminDSN, actor.database, actor.runtimeRole)
		if err != nil {
			t.Fatal(err)
		}
		ownDB, err := sql.Open("pgx", ownDSN)
		if err != nil {
			t.Fatal(err)
		}
		tableRef := quote(actor.name) + `.owner_probe`
		if actor.flatLogin {
			tableRef = `owner_probe`
		}
		if _, err := ownDB.ExecContext(ctx, `INSERT INTO `+tableRef+` (id) VALUES ($1)`, "ok-"+actor.name); err != nil {
			_ = ownDB.Close()
			t.Fatalf("%s runtime failed own write: %v", actor.name, err)
		}
		var superuser, createdb, createrole, replication bool
		if err := ownDB.QueryRowContext(ctx, `SELECT rolsuper, rolcreatedb, rolcreaterole, rolreplication FROM pg_roles WHERE rolname = current_user`).Scan(&superuser, &createdb, &createrole, &replication); err != nil {
			_ = ownDB.Close()
			t.Fatal(err)
		}
		_ = ownDB.Close()
		if superuser || createdb || createrole || replication {
			t.Fatalf("%s runtime has elevated role flags: super=%v createdb=%v createrole=%v replication=%v", actor.name, superuser, createdb, createrole, replication)
		}

		for _, target := range owners {
			if target.database == actor.database {
				continue
			}
			foreignDSN, err := withDatabaseAndUser(adminDSN, target.database, actor.runtimeRole)
			if err != nil {
				t.Fatal(err)
			}
			foreignDB, err := sql.Open("pgx", foreignDSN)
			if err == nil {
				err = foreignDB.PingContext(ctx)
				_ = foreignDB.Close()
			}
			if err == nil {
				t.Fatalf("%s runtime role was allowed to connect to %s database %s", actor.name, target.name, target.database)
			}
			if !strings.Contains(err.Error(), "permission denied") {
				t.Fatalf("%s -> %s failed for unexpected reason: %v", actor.name, target.database, err)
			}
		}
	}
}
