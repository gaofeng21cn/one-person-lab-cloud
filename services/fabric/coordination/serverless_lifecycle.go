package coordination

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/fabric/internal/fabric"
	"opl-cloud/services/internal/ownerservice"
)

type lifecycleCommand struct {
	call                                                     *api.CallContext
	action                                                   api.AuthorizationActionEnum
	kind, workspace, set, version, actionID                  string
	obligation, receipt, instanceRef, archiveKey, archiveSHA string
	days                                                     int32
	archiveAttempt                                           *fabric.ArchiveAttempt
}

func (s *Service) StopResources(ctx context.Context, r *api.StopResourcesCommand) (*api.ResourceReadback, error) {
	return s.mutateLifecycle(ctx, lifecycleCommand{call: r.GetContext(), action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
		kind: "stop", workspace: r.GetWorkspaceId(), set: r.GetResourceSetId(), version: r.GetExpectedResourceVersion(), actionID: r.GetStopActionId(), instanceRef: r.GetInstanceAuthorizationReference()})
}

func (s *Service) StartResources(ctx context.Context, r *api.StartResourcesCommand) (*api.ResourceReadback, error) {
	return s.mutateLifecycle(ctx, lifecycleCommand{call: r.GetContext(), action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTFABRICRESOURCES,
		kind: "start", workspace: r.GetWorkspaceId(), set: r.GetResourceSetId(), version: r.GetExpectedResourceVersion(), obligation: r.GetObligationId(),
		receipt: r.GetConfirmedChargeReceiptId(), instanceRef: r.GetInstanceAuthorizationReference(), days: r.GetPeriodDays()})
}

func (s *Service) ArchiveResources(ctx context.Context, r *api.ArchiveResourcesCommand) (*api.ResourceReadback, error) {
	return s.mutateLifecycle(ctx, lifecycleCommand{call: r.GetContext(), action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES,
		kind: "archive", workspace: r.GetWorkspaceId(), set: r.GetResourceSetId(), version: r.GetExpectedResourceVersion(), actionID: r.GetArchiveActionId(), instanceRef: r.GetInstanceAuthorizationReference()})
}

func (s *Service) RestoreResources(ctx context.Context, r *api.RestoreResourcesCommand) (*api.ResourceReadback, error) {
	return s.mutateLifecycle(ctx, lifecycleCommand{call: r.GetContext(), action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREFABRICRESOURCES,
		kind: "restore", workspace: r.GetWorkspaceId(), set: r.GetResourceSetId(), version: r.GetExpectedResourceVersion(), obligation: r.GetObligationId(),
		receipt: r.GetConfirmedChargeReceiptId(), instanceRef: r.GetInstanceAuthorizationReference(), days: r.GetPeriodDays(), archiveKey: r.GetExpectedArchiveObjectKey(), archiveSHA: r.GetExpectedArchiveSha256()})
}

func (s *Service) PreflightCapacity(ctx context.Context, r *api.PreflightCapacityRequest) (*api.PreflightCapacityResponse, error) {
	if err := peer(ctx, owneridentity.Workspace.Service(), owneridentity.ResourceCatalog.Service()); err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY); err != nil {
		return nil, err
	}
	if r.GetWorkspaceId() == "" || !validPlanBilling(r.GetPlan()) {
		return nil, status.Error(codes.InvalidArgument, "Workspace and approved resource plan are required")
	}
	dispatch, ok := s.Dispatcher.(resourceLifecycleDispatcher)
	if !ok || s.Dispatcher.Provider() != r.GetPlan().GetProvider() {
		return nil, status.Error(codes.FailedPrecondition, "capacity provider unavailable")
	}
	if err := s.checkTenantCapacity(ctx, s.DB, tenant, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	fact, err := dispatch.PreflightCapacity(ctx, CapacityPreflightIntent{TenantID: tenant, WorkspaceID: r.GetWorkspaceId(), ResourceSetID: r.GetExistingResourceSetId(), Purpose: r.GetPurpose(), Plan: r.GetPlan()})
	if err != nil {
		return nil, lifecycleProviderError(err)
	}
	zoneAvailability := make([]*api.ServerlessCapacityZone, 0, len(fact.ZoneAvailability))
	for _, zone := range fact.ZoneAvailability {
		zoneAvailability = append(zoneAvailability, &api.ServerlessCapacityZone{Zone: zone.Zone, Available: zone.Available})
	}
	return &api.PreflightCapacityResponse{Outcome: api.Observation_OBSERVATION_CONFIRMED, FabricTargetId: fact.TargetID, Region: fact.Region,
		AvailabilityZones: fact.Zones, NetworkIsolationReady: fact.NetworkIsolationReady,
		ObservedAt: timestamppb.New(fact.ObservedAt), ZoneAvailability: zoneAvailability}, nil
}

type lifecycleSet struct {
	tenant, workspace, provider, version, targetID string
	plan                                           *api.ResourcePlanSnapshot
	stopped, archived                              bool
	archive                                        fabric.ArchiveFact
}

func loadLifecycleSet(ctx context.Context, tx *sql.Tx, id string) (lifecycleSet, error) {
	set := lifecycleSet{plan: &api.ResourcePlanSnapshot{}}
	var updated time.Time
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT tenant_id,workspace_id,provider,updated_at,approved_specification,COALESCE(fabric_target_id,''),
		stopped_at IS NOT NULL,archived_at IS NOT NULL,
		COALESCE(CASE WHEN archive_confirmed_at IS NOT NULL THEN archive_object_key END,''),COALESCE(archive_sha256,''),COALESCE(archive_size_bytes,0)
		FROM fabric.resource_sets WHERE id=$1 AND observation_result='confirmed'`, id).
		Scan(&set.tenant, &set.workspace, &set.provider, &updated, &raw, &set.targetID, &set.stopped, &set.archived, &set.archive.Key, &set.archive.SHA256, &set.archive.SizeBytes)
	if err != nil {
		return set, persistenceError(err)
	}
	set.version = strconv.FormatInt(updated.UnixNano(), 10)
	if err = protojson.Unmarshal(raw, set.plan); err != nil {
		return set, status.Error(codes.DataLoss, "invalid persisted resource plan")
	}
	if set.targetID != "" {
		set.plan.FabricTargetId = &set.targetID
	}
	return set, nil
}

func (s *Service) GetArchiveDownloadUrl(ctx context.Context, r *api.GetArchiveDownloadUrlRequest) (*api.ArchiveDownloadUrlReadback, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if r.GetWorkspaceId() == "" || r.GetResourceSetId() == "" || r.GetExpectedArchiveObjectKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "Workspace, resource set and archive key are required")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()
	if err = lockLifecycleWorkspace(ctx, tx, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	set, err := loadLifecycleSet(ctx, tx, r.GetResourceSetId())
	if err != nil {
		return nil, err
	}
	if set.workspace != r.GetWorkspaceId() {
		return nil, status.Error(codes.PermissionDenied, "resource set belongs to another Workspace")
	}
	if err = s.authorizeWorkspace(ctx, r.GetContext(), set.workspace, set.tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETFABRICARCHIVEDOWNLOADURL); err != nil {
		return nil, err
	}
	if err = refuseDeletedProvision(ctx, tx, set.workspace, set.tenant); err != nil {
		return nil, err
	}
	if !set.archived || !set.archive.Valid() || set.archive.Key != r.GetExpectedArchiveObjectKey() {
		return nil, status.Error(codes.FailedPrecondition, "requested archive is not confirmed")
	}
	dispatch, ok := s.Dispatcher.(resourceLifecycleDispatcher)
	if !ok || s.Dispatcher.Provider() != set.provider {
		return nil, status.Error(codes.FailedPrecondition, "archive provider unavailable")
	}
	result, err := dispatch.GetArchiveDownloadUrl(ctx, ArchiveDownloadIntent{TenantID: set.tenant, WorkspaceID: set.workspace,
		ResourceSetID: r.GetResourceSetId(), Plan: set.plan, Archive: set.archive})
	if err != nil {
		return nil, lifecycleProviderError(err)
	}
	return &api.ArchiveDownloadUrlReadback{ArchiveObjectKey: set.archive.Key, ArchiveSha256: set.archive.SHA256, ArchiveSizeBytes: set.archive.SizeBytes,
		DownloadUrl: result.URL, ExpiresAt: timestamppb.New(result.ExpiresAt), Outcome: api.Observation_OBSERVATION_CONFIRMED}, nil
}

func lockLifecycleWorkspace(ctx context.Context, tx *sql.Tx, workspace string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:workspace:"+workspace)
	if err != nil {
		return persistenceError(err)
	}
	return nil
}

type lifecycleQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Service) checkTenantCapacity(ctx context.Context, db lifecycleQuery, tenant, workspace string) error {
	limiter, ok := s.Dispatcher.(interface{ TenantActiveLimit() int })
	if !ok || limiter.TenantActiveLimit() <= 0 {
		return nil
	}
	var active int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM fabric.resource_sets rs
		WHERE rs.tenant_id=$1 AND rs.workspace_id<>$2 AND rs.provider=$3
		AND NOT EXISTS (SELECT 1 FROM fabric.operations op WHERE op.resource_id=rs.id AND op.kind='resource_delete' AND op.status='succeeded')
		AND ((rs.stopped_at IS NULL AND rs.archived_at IS NULL AND (rs.observation_result='confirmed' OR rs.fabric_target_id IS NOT NULL))
			OR EXISTS (SELECT 1 FROM fabric.resource_actions a WHERE a.resource_set_id=rs.id AND a.action IN ('start','restore') AND a.observation_result='unknown'))`,
		tenant, workspace, providerTencentTKEServerless).Scan(&active)
	if err != nil {
		return persistenceError(err)
	}
	if active >= limiter.TenantActiveLimit() {
		return status.Error(codes.ResourceExhausted, "tenant active Workspace limit reached")
	}
	return nil
}

func lockTenantCapacity(ctx context.Context, tx *sql.Tx, tenant string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:capacity:"+tenant)
	if err != nil {
		return persistenceError(err)
	}
	return nil
}

func isTerminalStartRejection(err error) bool {
	return errors.Is(err, fabric.ErrServerlessCapacityRejected) ||
		errors.Is(err, fabric.ErrProviderPlanUnavailable) ||
		errors.Is(err, fabric.ErrProviderPlanInvalid) ||
		errors.Is(err, fabric.ErrArchiveIntegrity) ||
		errors.Is(err, errLifecycleUnsupported)
}

func lifecycleProviderError(err error) error {
	switch {
	case errors.Is(err, fabric.ErrServerlessCapacityRejected):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, errLifecycleUnsupported), errors.Is(err, fabric.ErrLocalArchiveDownload), errors.Is(err, fabric.ErrProviderPlanInvalid), errors.Is(err, fabric.ErrProviderPlanUnavailable):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, fabric.ErrArchiveIntegrity), errors.Is(err, fabric.ErrLaunchStageBindingConflict):
		return status.Error(codes.DataLoss, err.Error())
	default:
		return status.Error(codes.Unavailable, "provider lifecycle readback unavailable")
	}
}

func refuseLifecycleInFlight(ctx context.Context, tx *sql.Tx, set, except string) error {
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fabric.resource_actions WHERE resource_set_id=$1 AND command_id<>$2
		AND action IN ('stop','start','archive','restore') AND observation_result='unknown')`, set, except).Scan(&pending)
	if err != nil {
		return persistenceError(err)
	}
	if pending {
		return status.Error(codes.Aborted, "another resource lifecycle action awaits readback")
	}
	return nil
}

func (s *Service) mutateLifecycle(ctx context.Context, c lifecycleCommand) (*api.ResourceReadback, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, c.call); err != nil {
		return nil, err
	}
	if c.workspace == "" || c.set == "" || c.version == "" || strings.TrimSpace(c.call.GetIdempotencyKey()) == "" ||
		((c.kind == "archive" || c.kind == "stop") && c.actionID == "") {
		return nil, status.Error(codes.InvalidArgument, "Workspace, resource set, expected version and action identity are required")
	}
	if c.actionID == "" {
		c.actionID = "raction_" + shortDigest(c.set, c.kind, c.call.GetActorId(), c.call.GetIdempotencyKey())
	}
	frozen, err := json.Marshal([]any{c.kind, c.workspace, c.set, c.version, c.actionID, c.obligation, c.receipt, c.instanceRef, c.days, c.archiveKey, c.archiveSHA, c.call.GetActorId(), c.call.GetIdempotencyKey()})
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "resource lifecycle input invalid")
	}
	starting := c.kind == "start" || c.kind == "restore"
	if c.kind == "archive" {
		c.archiveAttempt = &fabric.ArchiveAttempt{}
	}
	claimTransaction := true
	for {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, persistenceError(err)
		}
		out, advance, err := s.lifecycleAttempt(ctx, tx, c, frozen, starting, claimTransaction)
		_ = tx.Rollback()
		if !advance || err != nil {
			return out, err
		}
		claimTransaction = false
	}
}

func (s *Service) lifecycleAttempt(ctx context.Context, tx *sql.Tx, c lifecycleCommand, frozen []byte, starting, claimOnly bool) (*api.ResourceReadback, bool, error) {
	fail := func(err error) (*api.ResourceReadback, bool, error) { return nil, false, err }
	if err := lockLifecycleWorkspace(ctx, tx, c.workspace); err != nil {
		return fail(err)
	}
	set, err := loadLifecycleSet(ctx, tx, c.set)
	if err != nil {
		return fail(err)
	}
	if set.workspace != c.workspace {
		return fail(status.Error(codes.PermissionDenied, "resource set belongs to another Workspace"))
	}
	if err = s.authorizeWorkspace(ctx, c.call, set.workspace, set.tenant, c.action); err != nil {
		return fail(err)
	}
	if err = refuseDeletedProvision(ctx, tx, set.workspace, set.tenant); err != nil {
		return fail(err)
	}
	dispatch, ok := s.Dispatcher.(resourceLifecycleDispatcher)
	if !ok || s.Dispatcher.Provider() != set.provider || (set.provider != providerTencentTKEServerless && set.provider != providerLocalDocker) {
		return fail(status.Error(codes.FailedPrecondition, "resource lifecycle provider unavailable"))
	}
	key := c.call.GetIdempotencyKey()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:idem:"+set.tenant+":"+c.call.GetActorId()+":"+key); err != nil {
		return fail(persistenceError(err))
	}
	claimKey := "lifecycle:" + shortDigest(set.tenant, c.call.GetActorId(), key)
	var boundAction string
	err = tx.QueryRowContext(ctx, `SELECT command_id FROM fabric.resource_actions WHERE provider_idempotency_key=$1`, claimKey).Scan(&boundAction)
	if err == nil && boundAction != c.actionID {
		return fail(status.Error(codes.AlreadyExists, "idempotency key has a different resource lifecycle command"))
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fail(persistenceError(err))
	}
	var matches bool
	var state string
	var replay, observationsJSON []byte
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(approved_input->'request'=$2::jsonb,false),observation_result,approved_input->'readback',approved_input->'archiveObservations'
		FROM fabric.resource_actions WHERE command_id=$1`, c.actionID, frozen).Scan(&matches, &state, &replay, &observationsJSON)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fail(persistenceError(err))
	}
	if err == nil && !matches {
		return fail(status.Error(codes.AlreadyExists, "resource lifecycle action is bound to a different command"))
	}
	if state == "confirmed" || state == "rejected" {
		out := &api.ResourceReadback{}
		if protojson.Unmarshal(replay, out) != nil {
			return fail(status.Error(codes.DataLoss, "invalid lifecycle replay"))
		}
		return out, false, nil
	}
	if set.version != c.version {
		return fail(status.Error(codes.Aborted, "resource set version changed"))
	}
	if err = refuseLifecycleInFlight(ctx, tx, c.set, c.actionID); err != nil {
		return fail(err)
	}
	if (c.kind == "stop" && (set.stopped || set.archived)) || ((c.kind == "archive" || c.kind == "start") && (!set.stopped || set.archived)) ||
		(c.kind == "restore" && (!set.archived || !set.archive.Valid() || set.archive.Key != c.archiveKey || set.archive.SHA256 != c.archiveSHA)) {
		return fail(status.Error(codes.FailedPrecondition, "resource set does not allow this lifecycle transition"))
	}
	var funding []byte
	if set.provider == providerTencentTKEServerless && c.instanceRef == "" {
		return fail(status.Error(codes.FailedPrecondition, "Instance authorization reference is required"))
	}
	if set.provider == providerTencentTKEServerless && starting {
		if c.days <= 0 || c.obligation == "" || c.receipt == "" {
			return fail(status.Error(codes.InvalidArgument, "period, obligation and confirmed charge receipt are required"))
		}
		evidence, confirmed := s.serverlessChargeEvidence(ctx, c.call, c.workspace, c.obligation, c.receipt, nil, c.days)
		if !confirmed {
			return fail(status.Error(codes.FailedPrecondition, "Ledger serverless ceiling charge not confirmed"))
		}
		var spent bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM fabric.resource_actions WHERE resource_set_id=$1
			AND command_id<>$2 AND authorization_receipt_ref=$3 AND action IN ('allocate','start','restore'))`,
			c.set, c.actionID, c.receipt).Scan(&spent); err != nil {
			return fail(persistenceError(err))
		}
		if spent {
			return fail(status.Error(codes.FailedPrecondition, "Ledger charge already funds a different lifecycle action"))
		}
		funding = evidence
		if err = lockTenantCapacity(ctx, tx, set.tenant); err != nil {
			return fail(err)
		}
		if err = s.checkTenantCapacity(ctx, tx, set.tenant, set.workspace); err != nil {
			return fail(err)
		}
	}
	if claimOnly {
		if state == "" {
			if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.resource_actions(id,resource_set_id,command_id,action,provider_idempotency_key,
				approved_input,observation_result,authorization_receipt_ref)
				VALUES($1,$2,$3,$4,$5,jsonb_build_object('request',$6::jsonb,'fundingEvidence',$7::jsonb),'unknown',NULLIF($8,''))`,
				"raction_"+shortDigest(c.set, c.actionID), c.set, c.actionID, c.kind, claimKey, frozen, funding, c.receipt); err != nil {
				return fail(persistenceError(err))
			}
		}
		if err = tx.Commit(); err != nil {
			return fail(persistenceError(err))
		}
		return nil, true, nil
	}
	current, err := readResourceResult(ctx, tx, c.set)
	if err != nil {
		return fail(persistenceError(err))
	}
	intent := LifecycleIntent{TenantID: set.tenant, WorkspaceID: set.workspace, ResourceSetID: c.set, ActionID: c.actionID, Plan: set.plan, Current: current, Archive: set.archive}
	if c.kind == "archive" && set.provider == providerTencentTKEServerless {
		intent.ArchiveAttempt = c.archiveAttempt
		intent.ArchiveAttempt.Observations = fabric.ArchiveObservations{}
		if len(observationsJSON) > 0 && json.Unmarshal(observationsJSON, &intent.ArchiveAttempt.Observations) != nil {
			return fail(status.Error(codes.DataLoss, "invalid archive observations"))
		}
	}
	out, err := runLifecycle(ctx, tx, dispatch, c, set, intent)
	if errors.Is(err, fabric.ErrArchiveCheckpoint) {
		return nil, true, nil
	}
	if err != nil {
		return fail(err)
	}
	raw, err := protojson.Marshal(out)
	if err != nil {
		return fail(err)
	}
	observation := "confirmed"
	if out.GetOutcome() == api.Observation_OBSERVATION_REJECTED {
		observation = "rejected"
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result=$2,evidence_ref=$1,
		approved_input=approved_input || jsonb_build_object('readback',$3::jsonb),updated_at=clock_timestamp() WHERE command_id=$1`, c.actionID, observation, raw); err != nil {
		return fail(persistenceError(err))
	}
	if err = tx.Commit(); err != nil {
		return fail(persistenceError(err))
	}
	return out, false, nil
}

func runLifecycle(ctx context.Context, tx *sql.Tx, d resourceLifecycleDispatcher, c lifecycleCommand, set lifecycleSet, in LifecycleIntent) (*api.ResourceReadback, error) {
	out := &api.ResourceReadback{ResourceSetId: c.set, WorkspaceId: set.workspace, Outcome: api.Observation_OBSERVATION_CONFIRMED}
	var observed time.Time
	switch c.kind {
	case "stop":
		result, err := d.StopResources(ctx, in)
		if err != nil || !result.PodAbsent {
			return nil, lifecycleProviderError(err)
		}
		out.PodAbsent = true
		err = tx.QueryRowContext(ctx, `UPDATE fabric.resource_sets SET stopped_at=clock_timestamp(),
			hot_retention_deadline=clock_timestamp()+($2 * interval '1 hour'),observed_at=clock_timestamp(),updated_at=clock_timestamp()
			WHERE id=$1 RETURNING updated_at`, c.set, set.plan.GetHotRetentionHours()).Scan(&observed)
		if err != nil {
			return nil, persistenceError(err)
		}
	case "archive":
		var previous fabric.ArchiveObservations
		if in.ArchiveAttempt != nil {
			previous = in.ArchiveAttempt.Observations
		}
		result, err := d.ArchiveResources(ctx, in)
		if in.ArchiveAttempt != nil && previous != in.ArchiveAttempt.Observations {
			raw, marshalErr := json.Marshal(in.ArchiveAttempt.Observations)
			if marshalErr != nil {
				return nil, marshalErr
			}
			if _, saveErr := tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET approved_input=approved_input || jsonb_build_object('archiveObservations',$2::jsonb),
				updated_at=clock_timestamp() WHERE command_id=$1 AND observation_result='unknown'`, c.actionID, raw); saveErr != nil {
				return nil, persistenceError(saveErr)
			}
			if err != nil {
				// An unknown action retains its actual provider observations across reconciliation and restart.
				if commitErr := tx.Commit(); commitErr != nil {
					return nil, persistenceError(commitErr)
				}
				if errors.Is(err, fabric.ErrArchiveCheckpoint) {
					return nil, err
				}
			}
		}
		if err != nil || !result.PodAbsent || !result.Archive.Valid() {
			return nil, lifecycleProviderError(err)
		}
		key, sha, size := result.Archive.Key, result.Archive.SHA256, result.Archive.SizeBytes
		out.PodAbsent = true
		out.ArchiveObjectKey, out.ArchiveSha256, out.ArchiveSizeBytes = &key, &sha, &size
		err = tx.QueryRowContext(ctx, `UPDATE fabric.resource_sets SET archived_at=clock_timestamp(),archive_confirmed_at=clock_timestamp(),
			archive_object_key=$2,archive_sha256=$3,archive_size_bytes=$4,hot_retention_deadline=NULL,
			cold_retention_deadline=clock_timestamp()+($5 * interval '1 day'),observed_at=clock_timestamp(),updated_at=clock_timestamp()
			WHERE id=$1 RETURNING updated_at`, c.set, key, sha, size, set.plan.GetColdRetentionDays()).Scan(&observed)
		if err != nil {
			return nil, persistenceError(err)
		}
	case "start", "restore":
		var result StartResourcesResult
		var err error
		if c.kind == "restore" {
			result, err = d.RestoreResources(ctx, in)
		} else {
			result, err = d.StartResources(ctx, in)
		}
		if err != nil {
			if isTerminalStartRejection(err) {
				return &api.ResourceReadback{
					ResourceSetId:   c.set,
					WorkspaceId:     set.workspace,
					ResourceVersion: set.version,
					Outcome:         api.Observation_OBSERVATION_REJECTED,
					ObservedAt:      timestamppb.New(time.Now().UTC()),
				}, nil
			}
			return nil, lifecycleProviderError(err)
		}
		resources := result.Resources
		if resources == nil || resources.Binding == nil || resources.Storage.ProviderResourceID == "" {
			return nil, lifecycleProviderError(fabric.ErrLaunchStageBindingConflict)
		}
		data, err := json.Marshal(resources)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET approved_input=approved_input || jsonb_build_object('resources',$2::jsonb)
			WHERE command_id=$1`, c.actionID, data); err != nil {
			return nil, persistenceError(err)
		}
		if c.kind == "restore" {
			storage, err := json.Marshal(resources.Storage)
			if err != nil {
				return nil, err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET provider_resource_ref=$2,observed_specification=$3,
				observed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND resource_set_id=$4 AND kind='storage'`,
				resources.Storage.ID, resources.Storage.ProviderResourceID, storage, c.set); err != nil {
				return nil, persistenceError(err)
			}
		}
		err = tx.QueryRowContext(ctx, `UPDATE fabric.resource_sets SET stopped_at=NULL,archived_at=NULL,
			hot_retention_deadline=NULL,cold_retention_deadline=NULL,archive_object_key=NULL,archive_sha256=NULL,
			archive_size_bytes=NULL,archive_confirmed_at=NULL,observed_at=clock_timestamp(),updated_at=clock_timestamp()
			WHERE id=$1 RETURNING updated_at`, c.set).Scan(&observed)
		if err != nil {
			return nil, persistenceError(err)
		}
		out.ExecutionResources, out.ApplicationPlacement = resources.Binding, resources.Placement
	}
	out.ResourceVersion = strconv.FormatInt(observed.UnixNano(), 10)
	out.ObservedAt = timestamppb.New(observed)
	return out, nil
}
