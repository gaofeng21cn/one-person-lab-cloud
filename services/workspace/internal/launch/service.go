// Package launch owns accepted Workspace orders and their recoverable resource intent.
package launch

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

type Service struct {
	api.UnimplementedWorkspaceProductServiceServer
	api.UnimplementedWorkspacePlanChangeReadbackServer
	api.UnimplementedOwnerCommitReadbackServer
	api.UnimplementedWorkspaceAccessReadbackServer
	api.UnimplementedTenantWorkspaceCoordinationServer
	api.UnimplementedWorkspaceAuthorizationReadbackServer
	Store                                    *ownerstore.Store
	ServerlessInstanceAuthorizationReference string
	Auth                                     *ownerservice.Authorizer
	Catalog                                  api.CatalogCoordinationClient
	CatalogProduct                           api.ResourceCatalogProductServiceClient
	Fabric                                   api.FabricCoordinationClient
	FabricPlanTransition                     api.FabricPlanTransitionReadbackClient
	PurchaseEligibility                      PurchaseEligibilityReader
	Identity                                 api.CloudIdentityAuthorizationClient
	Ledger                                   api.LedgerCoordinationClient
	LedgerPlanChange                         api.LedgerPlanChangeEvidenceClient
	Capability                               api.CapabilityProductServiceClient
	// RuntimeReleases is the Runtime Control read surface. A default OPL App order
	// resolves its immutable artifact from the approved Runtime Release instead of
	// a CapabilityVersion.
	RuntimeReleases  api.RuntimeControlProductServiceClient
	Serve            api.ServeAgentCoordinationClient
	ServeProduct     api.ServeProductServiceClient
	ServeCredentials api.ServeRuntimeAdapterClient
	ServePlanChange  api.ServePlanChangeControlClient
	// Gateway is the wallet authority the original order is charged from. A Local
	// no-charge order funds itself through the Ledger receipt, so an unset Gateway
	// leaves a paid order awaiting its funding owner instead of inventing a charge.
	Gateway           api.GatewayCoordinationClient
	GatewayPlanChange api.GatewayPlanChangeSettlementClient
	accessNow         func() time.Time
	// providerReconciledAt bounds the provider reconcile: re-reading one
	// resource set per active Workspace is a provider cost, so the owner asks
	// Fabric only on this cadence instead of on every worker pass.
	providerReconciledAt time.Time
	wakeCh               chan struct{}
}

func New(db *sql.DB, auth *ownerservice.Authorizer, catalog api.CatalogCoordinationClient, fabric api.FabricCoordinationClient, identity api.CloudIdentityAuthorizationClient) (*Service, error) {
	if db == nil || auth == nil || catalog == nil || fabric == nil || identity == nil {
		return nil, errors.New("Workspace database, authorization, Catalog, Fabric and identity are required")
	}
	store, err := ownerstore.New(db, "workspace")
	if err != nil {
		return nil, err
	}
	return &Service{Store: store, Auth: auth, Catalog: catalog, Fabric: fabric, Identity: identity, wakeCh: make(chan struct{}, 1)}, nil
}
func (s *Service) Register(server *ownerservice.Server) error {
	return server.RegisterGroup("WorkspaceProductService", func(g *grpc.Server) {
		api.RegisterWorkspaceProductServiceServer(g, s)
		api.RegisterWorkspacePlanChangeReadbackServer(g, s)
		api.RegisterOwnerCommitReadbackServer(g, s)
		api.RegisterWorkspaceAccessReadbackServer(g, s)
		api.RegisterTenantWorkspaceCoordinationServer(g, s)
		api.RegisterWorkspaceAuthorizationReadbackServer(g, s)
	})
}
func id(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}
func wire(m proto.Message) json.RawMessage {
	b, err := protojson.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}
func dbError(err error) error {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ownerstore.ErrOperationNotFound) {
		return status.Error(codes.NotFound, "Workspace order not found")
	}
	return status.Error(codes.Unavailable, "Workspace persistence unavailable")
}
func workspaceResource(value string) *api.AuthorizationResource {
	r := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE}
	if value != "" {
		r.Id = proto.String(value)
	}
	return r
}
func (s *Service) authorize(ctx context.Context, c *api.CallContext, a api.AuthorizationActionEnum, resource *api.AuthorizationResource, tid string) error {
	return s.Auth.Authorize(ctx, c, a, resource, ownerservice.ResourceScope{TenantID: tid})
}

// acceptedOrder is immutable user intent. Transport session secrets are never
// persisted; recovery uses the bounded grant issued for this exact commit.
type acceptedOrder struct {
	Serverless                             *serverlessOrder `json:"serverless,omitempty"`
	Request                                json.RawMessage  `json:"request,omitempty"`
	Quote                                  json.RawMessage  `json:"quote,omitempty"`
	AuthorizationContextID                 string           `json:"authorizationContextId"`
	InputDigest                            string           `json:"inputDigest"`
	InstanceAuthorizationReference         string           `json:"instanceAuthorizationReference,omitempty"`
	RetentionArchiveAuthorizationContextID string           `json:"retentionArchiveAuthorizationContextId,omitempty"`
	RetentionArchiveAcceptedAt             string           `json:"retentionArchiveAcceptedAt,omitempty"`
	RetentionSweep                         bool             `json:"retentionSweep,omitempty"`
	AutoRenewal                            bool             `json:"autoRenewal,omitempty"`
	ConsentAcceptedAt                      string           `json:"consentAcceptedAt,omitempty"`
	RenewalConsentID                       string           `json:"renewalConsentId,omitempty"`
	SubscriptionID                         string           `json:"subscriptionId,omitempty"`
	SubscriptionPeriodID                   string           `json:"subscriptionPeriodId,omitempty"`
	ComputePlanID                          string           `json:"computePlanId,omitempty"`
	StoragePlanID                          string           `json:"storagePlanId,omitempty"`
	PeriodMonths                           int32            `json:"periodMonths,omitempty"`
	TargetPeriodStart                      string           `json:"targetPeriodStart,omitempty"`
}
type orderResult struct {
	CapacityConfirmed           bool            `json:"capacityConfirmed,omitempty"`
	FabricTargetID              string          `json:"fabricTargetId,omitempty"`
	ServerlessCapacityPreflight json.RawMessage `json:"serverlessCapacityPreflight,omitempty"`
	ServerlessStopSettlement    json.RawMessage `json:"serverlessStopSettlement,omitempty"`
	ServerlessStop              json.RawMessage `json:"serverlessStop,omitempty"`
	ServerlessArchive           json.RawMessage `json:"serverlessArchive,omitempty"`
	ServerlessVersion           string          `json:"serverlessVersion,omitempty"`
	ServerlessKeyDone           bool            `json:"serverlessKeyDone,omitempty"`
	RetentionArchiving          bool            `json:"retentionArchiving,omitempty"`

	GrantID             string          `json:"grantId,omitempty"`
	Acceptance          json.RawMessage `json:"acceptance,omitempty"`
	FabricOperationID   string          `json:"fabricOperationId,omitempty"`
	ResourceSetID       string          `json:"resourceSetId,omitempty"`
	ResourceReadback    json.RawMessage `json:"resourceReadback,omitempty"`
	ZeroChargeReceipt   json.RawMessage `json:"zeroChargeReceipt,omitempty"`
	WalletDebitCommand  json.RawMessage `json:"walletDebitCommand,omitempty"`
	WalletOperation     json.RawMessage `json:"walletOperation,omitempty"`
	WalletActionReceipt json.RawMessage `json:"walletActionReceipt,omitempty"`
	// ApplicationSource is the resolved immutable source (default OPL App Runtime
	// Release or built Agent CapabilityVersion) frozen before Reserve. It is the
	// single durable fact both branches replay from, so a default-App order never
	// invents a CapabilityVersion.
	ApplicationSource     json.RawMessage `json:"applicationSource,omitempty"`
	RuntimeBinding        json.RawMessage `json:"runtimeBinding,omitempty"`
	RuntimeReservation    json.RawMessage `json:"runtimeReservation,omitempty"`
	RuntimeCommand        json.RawMessage `json:"runtimeCommand,omitempty"`
	RuntimeReadback       json.RawMessage `json:"runtimeReadback,omitempty"`
	RuntimeDeployAccepted bool            `json:"runtimeDeployAccepted,omitempty"`
	// ManagedKeyBinding is the opaque Gateway/Fabric binding the launch issued for a
	// runtime whose revision declares the installation Gateway credential. It is the
	// exact binding id the first model configuration names as its RebindSecret
	// predecessor, so the replacement path has a real predecessor from the start.
	ManagedKeyBinding json.RawMessage `json:"managedKeyBinding,omitempty"`

	// The model-configuration update records the version it applied and the owner
	// identities it established, so a later read or a recovery names the same
	// configuration, Gateway binding and Serve operation.
	ConfigurationID      string `json:"configurationId,omitempty"`
	ConfigurationVersion int64  `json:"configurationVersion,omitempty"`
	KeyBindingID         string `json:"keyBindingId,omitempty"`
	SecretBindingID      string `json:"secretBindingId,omitempty"`
	ServeOperationID     string `json:"serveOperationId,omitempty"`
	RevokedKeyBindingID  string `json:"revokedKeyBindingId,omitempty"`

	// Renewal failure bounded refund records the terminal Fabric rejection and
	// the single bounded Gateway refund outcome so retries never double-refund.
	RenewalRejectionReference string          `json:"renewalRejectionReference,omitempty"`
	RefundCommand             json.RawMessage `json:"refundCommand,omitempty"`
	WalletRefund              json.RawMessage `json:"walletRefund,omitempty"`
	RefundReceiptID           string          `json:"refundReceiptId,omitempty"`

	// Auto-renewal and Workspace revival state checkpoints.
	AutoQuote         json.RawMessage `json:"autoQuote,omitempty"`
	ResumeOperationID string          `json:"resumeOperationId,omitempty"`
	ResumeConfirmed   bool            `json:"resumeConfirmed,omitempty"`
	ManagedKeyResumed bool            `json:"managedKeyResumed,omitempty"`
}

func decodeOrder(op ownerstore.Operation) (acceptedOrder, orderResult, error) {
	var a acceptedOrder
	var r orderResult
	if json.Unmarshal(op.AcceptedInput, &a) != nil || json.Unmarshal(op.Result, &r) != nil {
		return a, r, status.Error(codes.DataLoss, "stored Workspace order is invalid")
	}
	return a, r, nil
}

func (s *Service) CreateWorkspace(ctx context.Context, r *api.CreateWorkspaceRpcRequest) (*api.Operation, error) {
	c, b := r.GetContext(), r.GetBody()
	tid := c.GetScope().GetTenant().GetTenantId()
	if tid == "" || b == nil || strings.TrimSpace(b.Name) == "" || len(b.Name) > 128 || b.QuoteId == "" || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, name, quote and idempotency key are required")
	}
	if b.RenewalMode != api.CreateWorkspaceRequestRenewalModeEnum_CREATE_WORKSPACE_REQUEST_RENEWAL_MODE_ENUM_MANUAL || b.GetAutomaticRenewalConsent() {
		return nil, status.Error(codes.FailedPrecondition, "first deployment currently supports manual renewal only")
	}
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE, workspaceResource(""), tid); err != nil {
		return nil, err
	}
	normalized, err := proto.MarshalOptions{Deterministic: true}.Marshal(b)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Workspace input")
	}
	idem := ownerstore.IdempotencyInput{ID: id("idem_"), TenantScope: tid, ActorScope: c.ActorId, OperationName: "createWorkspace", IdempotencyKey: c.IdempotencyKey, RequestSHA256: ownerstore.HashRequestBody(normalized), ResponseStatus: 202}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.ActorId+"/createWorkspace/"+c.IdempotencyKey); err != nil {
		return nil, dbError(err)
	}
	replay, found, err := s.Store.LookupIdempotency(ctx, tx, idem)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, status.Error(codes.AlreadyExists, "idempotency key has different input")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if found {
		tx.Rollback()
		op, err := s.Store.ReadOperation(ctx, replay.OperationID)
		if err != nil {
			return nil, dbError(err)
		}
		return operation(op)
	}
	readCall := proto.Clone(c).(*api.CallContext)
	readCall.AuthorizationContextId = ""
	quote, err := s.Catalog.ReadQuoteResourcePlan(ctx, &api.QuoteResourcePlanRequest{Context: readCall, QuoteId: b.QuoteId})
	if err != nil {
		return nil, err
	}
	q := quote.GetQuote()
	if q.GetId() != b.QuoteId || q.GetPurpose() != api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY || q.GetStatus() != api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED || q.GetExpiresAt() == nil || !q.GetExpiresAt().AsTime().After(time.Now()) || quote.ResourcePlan == nil {
		return nil, status.Error(codes.FailedPrecondition, "an unexpired deploy quote with a frozen resource plan is required")
	}
	var instanceReference string
	if quote.GetResourcePlan().GetBillingMode() == serverlessCeiling {
		instanceReference = s.ServerlessInstanceAuthorizationReference
		if instanceReference == "" {
			return nil, status.Error(codes.FailedPrecondition, "serverless Instance authorization reference is unavailable")
		}
		if _, _, _, err := serverlessTerms(quote); err != nil {
			return nil, err
		}
	}
	// A deploy quote freezes exactly one application source. The default OPL App
	// names a Runtime Release, a built Agent names a CapabilityVersion; a quote that
	// names neither (or both) is refused instead of treated as a resource-only order.
	selection, selectionErr := acceptedSelection(q)
	if selectionErr != nil {
		return nil, status.Error(codes.FailedPrecondition, "a deploy quote must name exactly one application source")
	}
	if err := contracts.ValidateWorkspaceApplicationSelection(selection); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "a deploy quote must name exactly one application source")
	}
	// Revalidate after the command lock and the quote read. A request queued
	// behind another transaction must not commit using a pre-lock permission.
	decisionRequest := &api.AuthorizationRequest{Scope: c.Scope, ActorId: c.ActorId, SessionId: c.SessionId, AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE, Resource: workspaceResource(""), RequestId: c.RequestId}
	decision, err := s.Identity.AuthorizeAction(ctx, decisionRequest)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(decisionRequest, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace authorization required")
	}
	if err := s.requirePurchaseEligibility(ctx, c); err != nil {
		return nil, err
	}
	wid, oid := id("workspace_"), id("op_")
	var retentionArchiveCtxID, retentionArchiveAcceptedAt string
	if quote.GetResourcePlan().GetBillingMode() == serverlessCeiling {
		retentionArchiveCtxID, retentionArchiveAcceptedAt, err = s.deriveRetentionArchive(ctx, c, decision, wid)
		if err != nil {
			return nil, err
		}
	}
	material, _ := json.Marshal(struct {
		Request json.RawMessage `json:"request"`
		Quote   json.RawMessage `json:"quote"`
	}{wire(b), wire(quote)})
	accepted := acceptedOrder{Request: wire(b), Quote: wire(quote), InstanceAuthorizationReference: instanceReference, AuthorizationContextID: decision.GetAuthorizationContextId(), RetentionArchiveAuthorizationContextID: retentionArchiveCtxID, RetentionArchiveAcceptedAt: retentionArchiveAcceptedAt, InputDigest: "sha256:" + ownerstore.HashRequestBody(material)}
	raw, _ := json.Marshal(accepted)
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: oid, TenantID: tid, ActorID: c.ActorId, Kind: "create_workspace", ResourceID: wid, Stage: "quote_binding", RequestID: c.RequestId, AcceptedInput: raw})
	if err != nil {
		return nil, dbError(err)
	}
	// PostgreSQL now() is transaction-start time, which precedes the fresh
	// post-lock decision. Record the actual acceptance instant for grant proof.
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 RETURNING created_at,updated_at`, oid).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return nil, dbError(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.workspaces(id,tenant_id,name,status,compute_plan_id,storage_plan_id,active_operation_id,created_by,version,billing_mode) VALUES($1,$2,$3,'provisioning',$4,$5,$6,$7,1,NULLIF($8,''))`, wid, tid, b.Name, q.ComputePlanId, q.StoragePlanId, oid, c.ActorId, quote.GetResourcePlan().GetBillingMode()); err != nil {
		return nil, dbError(err)
	}
	idem.ResourceID = wid
	idem.OperationID = oid
	acceptedOperation, err := operation(op)
	if err != nil {
		return nil, err
	}
	idem.ResponseBody = wire(acceptedOperation)
	if err = s.Store.RecordIdempotency(ctx, tx, idem); err != nil {
		return nil, dbError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	s.notifyOperationEnqueued(ctx, oid)
	// The durable order precedes every cross-owner side effect. A lost response
	// leaves the original operation recoverable, never a second quote or order.
	_ = s.Resume(ctx, oid)
	op, err = s.Store.ReadOperation(ctx, oid)
	if err != nil {
		return nil, dbError(err)
	}
	return operation(op)
}

// operation projects one owner-local create_workspace row as the typed Operation
// the caller polls. Stage, status and observation are resolved through the
// contract's own vocabulary, so an unknown stored value is an error instead of a
// silent zero enum that a public contract cannot spell.
func operation(o ownerstore.Operation) (*api.Operation, error) {
	stage, ok := api.OperationStageEnum_value["OPERATION_STAGE_ENUM_"+strings.ToUpper(o.Stage)]
	if !ok || stage == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace operation stage is invalid")
	}
	state, ok := api.OperationStatusEnum_value["OPERATION_STATUS_ENUM_"+strings.ToUpper(o.Status)]
	if !ok || state == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace operation status is invalid")
	}
	out := &api.Operation{OperationId: o.ID, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE, Kind: api.OperationKindEnum(api.OperationKindEnum_value["OPERATION_KIND_ENUM_"+strings.ToUpper(o.Kind)]), ResourceId: o.ResourceID, Status: api.OperationStatusEnum(state), Stage: api.OperationStageEnum(stage), RequestId: o.RequestID, CreatedAt: timestamppb.New(o.CreatedAt), UpdatedAt: timestamppb.New(o.UpdatedAt)}
	if o.Observation != "" {
		observation, ok := api.OperationObservationResultEnum_value["OPERATION_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(o.Observation)]
		if !ok || observation == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace operation observation is invalid")
		}
		v := api.OperationObservationResultEnum(observation)
		out.ObservationResult = &v
	}
	if !o.Terminal() {
		out.PollAfterSeconds = proto.Int32(5)
	}
	return out, nil
}
func (s *Service) ReadOwnerCommit(ctx context.Context, r *api.ReadOwnerCommitRequest) (*api.OwnerCommitEvidence, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || (peer != owneridentity.Tenant.Service() && peer != owneridentity.Ledger.Service()) {
		return nil, status.Error(codes.Unauthenticated, "CloudIdentity peer required")
	}
	op, err := s.Store.ReadOperation(ctx, r.GetOperationId())
	if err != nil {
		return nil, dbError(err)
	}
	if r.Owner != api.OwnerEnum_OWNER_ENUM_WORKSPACE || op.ResourceID != r.ResourceId {
		return nil, status.Error(codes.FailedPrecondition, "Workspace commit identity mismatch")
	}
	if op.Kind == "delete_workspace" {
		// A deletion is its own accepted commit: the confirmation input, the
		// original launch/charge it froze and the delete action it accepted.
		return deletionEvidence(op)
	}
	if op.Kind == renewalKind {
		// A renewal is its own accepted commit: the offer it accepted and the
		// renewal action it committed.
		return renewalEvidence(op)
	}
	if op.Kind == revivalKind {
		return revivalEvidence(op)
	}
	if op.Kind == resizeKind {
		return resizeEvidence(op)
	}
	if op.Kind == applyScheduledPlanChangeKind {
		return scheduledPlanChangeEvidence(op)
	}
	if _, ok := serverlessOperations[op.Kind]; ok {
		return serverlessEvidence(op)
	}
	if op.Kind != "create_workspace" {
		return nil, status.Error(codes.FailedPrecondition, "Workspace commit identity mismatch")
	}
	return evidence(op)
}
func evidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	if op.Kind == renewalKind {
		// A renewal is its own accepted obligation, so the funding evidence it
		// records names the renewal action and not the launch.
		return renewalEvidence(op)
	}
	if op.Kind == revivalKind {
		return revivalEvidence(op)
	}
	if _, ok := serverlessOperations[op.Kind]; ok {
		return serverlessEvidence(op)
	}
	a, _, err := decodeOrder(op)
	if err != nil {
		return nil, err
	}
	q := &api.QuoteAcceptance{}
	if protojson.Unmarshal(a.Quote, q) != nil {
		return nil, status.Error(codes.DataLoss, "stored quote is invalid")
	}
	// The accepted order names exactly one frozen application source, so its commit
	// carries exactly that source as the continuation resource: the CapabilityVersion
	// of a built Agent or the Runtime Release of the default OPL App. Naming the
	// other kind would widen the grant to a version this order never accepted.
	source := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION}
	if q.GetQuote().GetRuntimeVersionId() != "" {
		source.Id = proto.String(q.GetQuote().GetRuntimeVersionId())
	} else {
		source.Id = proto.String(q.GetQuote().GetCapabilityVersionId())
	}
	return &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: op.ID, ResourceId: op.ResourceID, AcceptedInputDigest: a.InputDigest, CommittedVersion: 1, AcceptedAt: timestamppb.New(op.CreatedAt), AuthorizationContextId: a.AuthorizationContextID, ActorId: op.ActorID, Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}}, AcceptedAction: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE, AuthorizationResource: workspaceResource(""), ContinuationResources: []*api.AuthorizationResource{workspaceResource(op.ResourceID), source}}, nil
}
