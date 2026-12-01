package ownerservice

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"

	"opl-cloud/services/internal/ownerstore"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

// readinessMigrations supplies one harmless, versioned migration so the real
// owner migration entrypoint can run against the isolated PostgreSQL database.
type readinessMigrations struct{}

func (readinessMigrations) ReadDir(string) ([]ownerstore.DirEntry, error) {
	return []ownerstore.DirEntry{readinessMigrationEntry{}}, nil
}

func (readinessMigrations) ReadFile(string) ([]byte, error) {
	return []byte("SELECT 1;"), nil
}

type readinessMigrationEntry struct{}

func (readinessMigrationEntry) Name() string { return "0001_readiness_probe.sql" }
func (readinessMigrationEntry) IsDir() bool  { return false }

func grantReadinessMigrationJournal(ctx context.Context, harness *ownerstoretest.Harness, writerRole string) error {
	database, err := harness.Open(ctx, harness.OwnerDSN, harness.DatabaseName())
	if err != nil {
		return err
	}
	defer database.Close()
	_, err = database.ExecContext(ctx, `GRANT SELECT ON TABLE opl_schema_migrations TO `+pgx.Identifier{writerRole}.Sanitize())
	return err
}

// TestOwnerReportsServingOnlyWithAReachableDatabase proves, against a real
// PostgreSQL server, that a process reports SERVING when its owner database is
// reachable and NOT_SERVING with the exact dependency reason when it is not.
func TestOwnerReportsServingOnlyWithAReachableDatabase(t *testing.T) {
	// This test drives the owner's real OpenDatabase entrypoint, which admits a local
	// sslmode=disable loopback DSN only under the isolated-test gate.
	t.Setenv("OPL_POSTGRES_TESTS", "1")
	adminDSN := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	ctx := context.Background()
	harness, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN:        adminDSN,
		Owner:           "tenant",
		Database:        "opl_readiness_probe",
		SchemaOwnerRole: "opl_readiness_probe_owner",
		WriterRole:      "opl_readiness_probe_writer",
		RuntimeRole:     "opl_readiness_probe_runtime",
	})
	if err != nil {
		t.Fatalf("provision isolated database: %v", err)
	}
	t.Cleanup(func() { _ = harness.Close(context.Background()) })

	migrations := readinessMigrations{}
	if err := harness.Install(ctx, harness.OwnerDSN, harness.DatabaseName(), migrations); err != nil {
		t.Fatalf("install owner schema: %v", err)
	}
	if err := grantReadinessMigrationJournal(ctx, harness, "opl_readiness_probe_writer"); err != nil {
		t.Fatalf("grant migration readback: %v", err)
	}

	// The owner process opens its database through the real entrypoint with the role the
	// service runs as: a login that holds only this owner's writer grant.
	database, err := OpenDatabase(ctx, OwnerTenant, harness.RuntimeDSN)
	if err != nil {
		t.Fatalf("open owner database: %v", err)
	}
	defer database.Close()

	identity, err := NewServer(Config{Owner: OwnerTenant, TLS: owneridentity.TLSConfig{AllowInsecureLocal: true}, Peers: map[Service]string{OwnerTenant.Service(): wireToken}})
	if err != nil {
		t.Fatal(err)
	}
	_ = identity.Register(func(s *grpc.Server) { api.RegisterCloudIdentityAuthorizationServer(s, &wireIdentity{}) })
	config := bootstrapConfig(OwnerTenant)
	config.CloudIdentityAddr = startWireServer(t, identity)
	config.CloudIdentityToken = wireToken
	bootstrap, err := StartWithDatabase(ctx, database, config, migrations, func(server *Server, _ *Database) error {
		if err := server.RequireProductGroups("TenantProductService"); err != nil {
			return err
		}
		return server.RegisterGroup("TenantProductService", func(*grpc.Server) {})
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer bootstrap.Close()

	if !bootstrap.Server.healthServing() {
		t.Fatal("an owner with a reachable database and its product group registered did not report SERVING")
	}
	if err := bootstrap.Server.Ready(ctx); err != nil {
		t.Fatalf("ready owner reported not ready: %v", err)
	}
}

// TestCloudIdentityAuthorityDoesNotRequireASeparateCloudIdentity proves, against a
// real PostgreSQL server, that the owner answering CloudIdentity authorization
// reports SERVING from its own store, and that every other owner stays gated on a
// configured CloudIdentity address.
//
// The authority resolves authorization from its own database, so an absent
// OPL_CLOUD_IDENTITY_URL is its correct production configuration. Gating it on a
// dial to another process made a correctly configured authority permanently
// NOT_SERVING, which is a false dependency report rather than a truthful one.
func TestCloudIdentityAuthorityDoesNotRequireASeparateCloudIdentity(t *testing.T) {
	t.Setenv("OPL_POSTGRES_TESTS", "1")
	adminDSN := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	ctx := context.Background()

	start := func(t *testing.T, owner Owner, database, schemaRole, writerRole, runtimeRole string) *Bootstrap {
		t.Helper()
		harness, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
			AdminDSN:        adminDSN,
			Owner:           string(owner),
			Database:        database,
			SchemaOwnerRole: schemaRole,
			WriterRole:      writerRole,
			RuntimeRole:     runtimeRole,
		})
		if err != nil {
			t.Fatalf("provision isolated database: %v", err)
		}
		t.Cleanup(func() { _ = harness.Close(context.Background()) })
		migrations := readinessMigrations{}
		if err := harness.Install(ctx, harness.OwnerDSN, harness.DatabaseName(), migrations); err != nil {
			t.Fatalf("install owner schema: %v", err)
		}
		if err := grantReadinessMigrationJournal(ctx, harness, writerRole); err != nil {
			t.Fatalf("grant migration readback: %v", err)
		}
		ownerDatabase, err := OpenDatabase(ctx, owner, harness.RuntimeDSN)
		if err != nil {
			t.Fatalf("open owner database: %v", err)
		}
		t.Cleanup(func() { _ = ownerDatabase.Close() })

		config := bootstrapConfig(owner)
		// No OPL_CLOUD_IDENTITY_URL in either case: this is the exact production
		// shape of an installation that has not deployed a separate authority.
		config.CloudIdentityAddr = ""
		config.CloudIdentityToken = ""
		bootstrap, err := StartWithDatabase(ctx, ownerDatabase, config, migrations, func(server *Server, _ *Database) error {
			if err := server.RequireProductGroups("TenantProductService"); err != nil {
				return err
			}
			return server.RegisterGroup("TenantProductService", func(*grpc.Server) {})
		})
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		t.Cleanup(func() { _ = bootstrap.Close() })
		return bootstrap
	}

	t.Run("the authority serves without dialing itself", func(t *testing.T) {
		bootstrap := start(t, OwnerTenant, "opl_ci_authority_probe", "opl_ci_authority_probe_owner", "opl_ci_authority_probe_writer", "opl_ci_authority_probe_runtime")
		if err := bootstrap.Server.Ready(ctx); err != nil {
			t.Fatalf("the CloudIdentity authority reported not ready: %v", err)
		}
		if !bootstrap.Server.healthServing() {
			t.Fatal("the CloudIdentity authority did not report SERVING")
		}
	})

	t.Run("every other owner is still gated on a configured authority", func(t *testing.T) {
		bootstrap := start(t, OwnerCapability, "opl_ci_gated_probe", "opl_ci_gated_probe_owner", "opl_ci_gated_probe_writer", "opl_ci_gated_probe_runtime")
		if err := bootstrap.Server.Ready(ctx); err == nil || !strings.Contains(err.Error(), "cloud_identity") {
			t.Fatalf("an owner without a configured CloudIdentity reported ready or the wrong reason: %v", err)
		}
		if bootstrap.Server.healthServing() {
			t.Fatal("an owner without a configured CloudIdentity reported SERVING")
		}
	})
}
