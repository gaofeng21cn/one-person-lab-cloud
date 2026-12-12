package module

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/gateway-integration/migrations"
	"opl-cloud/services/gateway-integration/usagearchive"
	"opl-cloud/services/internal/ownerservice"
)

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func directoryCacheTTL(raw string) time.Duration {
	if strings.TrimSpace(raw) == "" {
		return 15 * time.Second
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || ms <= 0 || ms > int64((1<<63-1)/time.Millisecond) {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

// Run executes the Gateway Integration & CloudIdentity deployment unit until ctx is canceled.
func Run(ctx context.Context, env ownerservice.ModuleEnv) error {
	config, e := ownerservice.LoadConfig(env.Env, ownerservice.OwnerTenant, ":8187")
	if e != nil {
		return e
	}
	config.TLS.InProc = env.InProc

	gatewayDSN := strings.TrimSpace(env.Env("OPL_GATEWAY_DATABASE_URL"))
	if gatewayDSN == "" {
		return fmt.Errorf("OPL_GATEWAY_DATABASE_URL is required for durable User identity and OCI bindings")
	}
	var directory *identity.GatewayDirectory
	if email, password := strings.TrimSpace(env.Env("OPL_GATEWAY_DIRECTORY_EMAIL")), env.Env("OPL_GATEWAY_DIRECTORY_PASSWORD"); email != "" || password != "" {
		directory = &identity.GatewayDirectory{Email: email, Password: password}
	}
	gateway, e := identity.NewGatewayWithDirectory(env.Env("OPL_SUB2API_URL"), directory)
	if e != nil {
		return e
	}
	gateway.SetDirectoryIdentityCacheTTL(directoryCacheTTL(env.Env("OPL_DIRECTORY_IDENTITY_CACHE_TTL_MS")))
	gateway.SetOperatorDirectoryCacheTTL(directoryCacheTTL(env.Env("OPL_OPERATOR_DIRECTORY_CACHE_TTL_MS")))
	source, e := migrations.Source()
	if e != nil {
		return e
	}
	boot, e := ownerservice.Start(ctx, config, source, func(server *ownerservice.Server, db *ownerservice.Database) error {
		if db == nil {
			return ownerservice.ErrHandlersNotImplemented
		}
		admins := []string{}
		if v := strings.TrimSpace(env.Env("OPL_PLATFORM_ADMIN_SUBJECTS")); v != "" {
			admins = strings.Split(v, ",")
		}
		invitationTTL, e := time.ParseDuration(strings.TrimSpace(env.Env("OPL_INVITATION_TTL")))
		if e != nil {
			return fmt.Errorf("OPL_INVITATION_TTL must be an explicit Go duration such as 168h: %w", e)
		}
		s, e := identity.New(db.DB(), gateway, []byte(env.Env("OPL_SESSION_SIGNING_KEY")), admins, invitationTTL)
		if e != nil {
			return e
		}
		registryHost, registryNamespace := strings.TrimSpace(env.Env("OPL_WORKSPACE_REGISTRY_HOST")), strings.TrimSpace(env.Env("OPL_WORKSPACE_REGISTRY_NAMESPACE"))
		if (registryHost == "") != (registryNamespace == "") {
			return fmt.Errorf("OPL_WORKSPACE_REGISTRY_HOST and OPL_WORKSPACE_REGISTRY_NAMESPACE must be supplied together")
		}
		s.ConfigureRegistry(registryHost, registryNamespace)

		gatewayDB, e := ownerservice.OpenDatabase(ctx, owneridentity.Gateway, gatewayDSN)
		if e != nil {
			return e
		}
		gatewaySource, e := gatewaymigrations.Source()
		if e != nil {
			gatewayDB.Close()
			return e
		}
		if e = gatewayDB.Migrate(ctx, gatewaySource); e != nil {
			gatewayDB.Close()
			return e
		}
		if e = server.TrackCloser(gatewayDB); e != nil {
			gatewayDB.Close()
			return e
		}
		store, e := identity.NewGatewayStore(gatewayDB.DB())
		if e != nil {
			return e
		}
		if e = server.AddReadinessCheck("gateway_database", gatewayDB.Ready); e != nil {
			return e
		}
		s.GatewayStore = store
		// The historical OCI destinations live in the frozen Tenant table. This
		// one-time pass moves them into the Gateway owner's single destination
		// mapping, which is the only place a destination is written from now on.
		// An unavailable owner store is different from a reported row: the pass
		// cannot be trusted to have completed, so it fails the startup the same
		// way the owner refuses to serve with an incomplete handover.
		summary, handoverErr := s.HandoverRepositoryBindings(ctx)
		slog.Info("repository binding handover",
			"scanned", summary.Scanned, "moved", summary.Moved, "already", summary.Already,
			"released", summary.Released, "released_unheld", summary.ReleasedUnheld,
			"unattributable", summary.Unattributable,
			"conflicting", summary.Conflicting, "failed", summary.Failed,
			"moved_refs", summary.MovedRefs)
		if handoverErr != nil {
			slog.Error("repository binding handover failed", "error", handoverErr.Error())
			return handoverErr
		}
		// A row the owner could not attribute or serve is a destination nobody
		// holds. The runtime fallback read is retired, so the frozen table keeps
		// that destination as provenance only and a new actor could take it and
		// reach another Tenant's OCI artifacts. The owner therefore refuses to
		// serve while a residual row exists; the operator resolves the named
		// rows and the service starts on the next attempt.
		if residual := summary.ResidualError(); residual != nil {
			slog.Error("repository binding handover needs an operator",
				"unattributable", summary.UnattributableRefs,
				"conflicting", summary.ConflictingRefs,
				"failed", summary.FailedRefs,
				"released_unheld", summary.ReleasedUnheldRefs)
			return residual
		}

		group := strings.TrimSpace(env.Env("OPL_GATEWAY_WORKSPACE_KEY_GROUP"))
		if group == "" {
			group = "Codex"
		}
		issuer, err := identity.NewGatewayWorkspaceKeyIssuer(s.Gateway, group)
		if err != nil {
			return err
		}
		s.KeyIssuer = issuer
		s.WorkspaceKeyGroup = group
		catalog, grantSigner, err := identity.ConfigureServiceGrantsFromEnv(env.Env)
		if err != nil {
			return err
		}
		s.ConfigureServiceGrants(catalog, grantSigner)
		oidcProvider, err := identity.ConfigureOIDCFromEnv(env.Env)
		if err != nil {
			return err
		}
		s.ConfigureOIDC(oidcProvider)
		usageArchive, err := usagearchive.NewStoreFromEnv(env.Env)
		if err != nil {
			return err
		}
		s.ConfigureUsageArchive(usageArchive)
		s.ConfigureFeatureFlags(env.Env)
		s.ConfigureSegmentDefaultRules(identity.ParseSegmentDefaultRulesFromEnv(env.Env))
		s.ConfigureSessionTTLFromEnv(env.Env)
		if err := s.ConfigurePasskeysFromEnv(env.Env); err != nil {
			return err
		}
		if err := s.ConfigureNotificationEmailFromEnv(env.Env); err != nil {
			return err
		}
		telemetryCtx, cancelTelemetry := context.WithCancel(ctx)
		telemetryDone := make(chan struct{})
		go func() {
			defer close(telemetryDone)
			s.RunServiceUsageTelemetry(telemetryCtx)
		}()
		if err := server.TrackCloser(closerFunc(func() error {
			cancelTelemetry()
			<-telemetryDone
			return nil
		})); err != nil {
			cancelTelemetry()
			<-telemetryDone
			return err
		}
		cleanupCtx, cancelCleanup := context.WithCancel(ctx)
		cleanupDone := make(chan struct{})
		go func() {
			defer close(cleanupDone)
			ticker := time.NewTicker(15 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-cleanupCtx.Done():
					return
				case now := <-ticker.C:
					if _, err := s.CleanupExpiredAuthState(cleanupCtx, now); err != nil && cleanupCtx.Err() == nil {
						slog.Warn("expired tenant auth state cleanup failed", "error", err)
					}
				}
			}
		}()
		if err := server.TrackCloser(closerFunc(func() error {
			cancelCleanup()
			<-cleanupDone
			return nil
		})); err != nil {
			cancelCleanup()
			<-cleanupDone
			return err
		}
		if fabricAddr, fabricToken := strings.TrimSpace(env.Env("OPL_FABRIC_ADDR")), strings.TrimSpace(env.Env("OPL_FABRIC_TOKEN")); fabricAddr != "" && fabricToken != "" {
			options, err := config.TLS.DialOptions(owneridentity.Tenant.Service(), owneridentity.Fabric.Service(), fabricToken)
			if err != nil {
				return err
			}
			conn, err := grpc.NewClient(fabricAddr, options...)
			if err != nil {
				return err
			}
			if err = server.TrackCloser(conn); err != nil {
				conn.Close()
				return err
			}
			s.SecretStore = identity.NewFabricManagedSecretStore(api.NewFabricCoordinationClient(conn))
		}
		// The receipt owner is where this owner's own administrator balance
		// change is acknowledged. An absent address is a deployment that has not
		// placed that owner yet, so the owner records no receipt and the command
		// reports the missing receipt rather than claiming one. The Gateway
		// Integration process is the tenant deployment unit, so it presents the
		// tenant transport principal to the receipt owner.
		if address := strings.TrimSpace(env.Env("OPL_LEDGER_ADDR")); address != "" {
			options, e := config.TLS.DialOptions(owneridentity.Tenant.Service(), owneridentity.Ledger.Service(), env.Env("OPL_LEDGER_TOKEN"))
			if e != nil {
				return e
			}
			conn, e := grpc.NewClient(address, options...)
			if e != nil {
				return e
			}
			if e = server.TrackCloser(conn); e != nil {
				conn.Close()
				return e
			}
			s.Ledger = api.NewLedgerCoordinationClient(conn)
		}
		for _, peer := range []struct {
			target  owneridentity.Owner
			address string
			token   string
			assign  func(*grpc.ClientConn)
		}{
			{owneridentity.Build, "OPL_BUILD_ADDR", "OPL_BUILD_TOKEN", func(c *grpc.ClientConn) { s.BuildCommit = api.NewOwnerCommitReadbackClient(c) }},
			{owneridentity.Workspace, "OPL_WORKSPACE_ADDR", "OPL_WORKSPACE_TOKEN", func(c *grpc.ClientConn) {
				s.WorkspaceCommit = api.NewOwnerCommitReadbackClient(c)
				s.TenantWorkspaces = api.NewTenantWorkspaceCoordinationClient(c)
				s.WorkspaceAuthReadback = api.NewWorkspaceAuthorizationReadbackClient(c)
				s.WorkspacePlanChange = api.NewWorkspacePlanChangeReadbackClient(c)
			}},
			{owneridentity.Serve, "OPL_SERVE_ADDR", "OPL_SERVE_TOKEN", func(c *grpc.ClientConn) { s.ServeCommit = api.NewOwnerCommitReadbackClient(c) }},
		} {
			address := strings.TrimSpace(env.Env(peer.address))
			if address == "" {
				continue
			}
			options, e := config.TLS.DialOptions(owneridentity.Tenant.Service(), peer.target.Service(), env.Env(peer.token))
			if e != nil {
				return e
			}
			conn, e := grpc.NewClient(address, options...)
			if e != nil {
				return e
			}
			if e = server.TrackCloser(conn); e != nil {
				conn.Close()
				return e
			}
			peer.assign(conn)
		}
		tenantSweepCtx, cancelTenantSweep := context.WithCancel(ctx)
		tenantSweepDone := make(chan struct{})
		go func() {
			defer close(tenantSweepDone)
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-tenantSweepCtx.Done():
					return
				case <-ticker.C:
					if _, err := s.SweepPendingTenantOperations(tenantSweepCtx); err != nil && tenantSweepCtx.Err() == nil {
						slog.Warn("pending tenant lifecycle sweep failed", "error", err)
					}
				}
			}
		}()
		if err := server.TrackCloser(closerFunc(func() error {
			cancelTenantSweep()
			<-tenantSweepDone
			return nil
		})); err != nil {
			cancelTenantSweep()
			<-tenantSweepDone
			return err
		}
		return s.Register(server)
	})
	if e != nil {
		return e
	}
	defer boot.Close()
	return ownerservice.ServeContext(ctx, boot.Server)
}
