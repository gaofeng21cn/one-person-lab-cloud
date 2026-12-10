package module

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/officialapp"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/runtime-control/catalog"
	"opl-cloud/services/runtime-control/migrations"
)

// Run executes the RuntimeControl owner module until ctx is canceled.
func Run(ctx context.Context, env ownerservice.ModuleEnv) error {
	config, err := ownerservice.LoadConfig(env.Env, ownerservice.OwnerRuntimeControl, ":8183")
	if err != nil {
		return err
	}
	config.TLS.InProc = env.InProc

	source, err := migrations.Source()
	if err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	bootstrap, err := ownerservice.Start(runCtx, config, source, func(server *ownerservice.Server, database *ownerservice.Database) error {
		if database == nil {
			return ownerservice.ErrHandlersNotImplemented
		}
		schemaPath, schemaDigest := env.Env("OPL_RUNTIME_PUBLISHER_SCHEMA_PATH"), env.Env("OPL_RUNTIME_PUBLISHER_SCHEMA_DIGEST")
		if schemaPath == "" || schemaDigest == "" {
			return ownerservice.ErrHandlersNotImplemented
		}
		tls := config.TLS
		capabilityConn, err := dialPeer(config, env.Env, tls, owneridentity.Capability, env.Env("OPL_CAPABILITY_ADDR"))
		if err != nil {
			return err
		}
		if err := server.TrackCloser(capabilityConn); err != nil {
			capabilityConn.Close()
			return err
		}
		authorizer, idConn, err := ownerservice.AuthorizerFromConfig(config)
		if err != nil {
			return err
		}
		if idConn != nil {
			if err := server.TrackCloser(idConn); err != nil {
				idConn.Close()
				return err
			}
		}
		service, err := catalog.New(database.DB(), authorizer, api.NewCapabilityProductServiceClient(capabilityConn), schemaPath, schemaDigest)
		if err != nil {
			return err
		}
		if err := service.Register(server); err != nil {
			return err
		}
		if officialSyncEnabled(env.Env("OPL_OFFICIAL_APP_SYNC_ENABLED")) {
			interval := officialSyncInterval(env.Env("OPL_OFFICIAL_APP_SYNC_INTERVAL_MINUTES"))
			syncCtx, cancelSync := context.WithCancel(runCtx)
			syncDone := make(chan struct{})
			go func() {
				defer close(syncDone)
				runOfficialReleaseSyncLoop(syncCtx, service, interval)
			}()
			if err := server.TrackCloser(closerFunc(func() error {
				cancelSync()
				<-syncDone
				return nil
			})); err != nil {
				cancelSync()
				<-syncDone
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer bootstrap.Close()
	return ownerservice.ServeContext(runCtx, bootstrap.Server)
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func officialSyncEnabled(raw string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	return trimmed != "0" && trimmed != "false" && trimmed != "off" && trimmed != "disabled"
}

func officialSyncInterval(raw string) time.Duration {
	const defaultMinutes = 15
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultMinutes * time.Minute
	}
	minutes, err := strconv.Atoi(trimmed)
	if err != nil || minutes < 1 || minutes > 1440 {
		return defaultMinutes * time.Minute
	}
	return time.Duration(minutes) * time.Minute
}

func runOfficialReleaseSyncLoop(ctx context.Context, service *catalog.Service, interval time.Duration) {
	syncOnce := func() {
		passCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		res, err := service.SyncOfficialReleases(passCtx, officialapp.DefaultClient(), officialapp.OfficialPublisherNamespaceID, false)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("official OPL App release sync failed", "error", err)
			}
			return
		}
		if len(res.RegisteredVersions) > 0 || res.PromotedDefault {
			slog.Info(
				"official OPL App releases synchronized",
				"latestVersion", res.LatestVersion,
				"registeredVersions", res.RegisteredVersions,
				"promotedDefault", res.PromotedDefault,
				"defaultRuntimeVersionId", res.DefaultRuntimeVersionID,
			)
		}
	}

	initialTimer := time.NewTimer(5 * time.Second)
	select {
	case <-ctx.Done():
		initialTimer.Stop()
		return
	case <-initialTimer.C:
	}
	syncOnce()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			syncOnce()
		}
	}
}

func dialPeer(config ownerservice.Config, getenv func(string) string, tls owneridentity.TLSConfig, target owneridentity.Owner, address string) (*grpc.ClientConn, error) {
	if address == "" {
		return nil, fmt.Errorf("%s address is required", target)
	}
	options, err := tls.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(target), getenv("OPL_"+strings.ToUpper(target.String())+"_TOKEN"))
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(address, options...)
}
