package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
)

var featureUsageLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

type telemetryKey struct {
	bucketDate string
	featureKey string
	actorID    string
}

type featureTelemetryRecorder struct {
	mu       sync.Mutex
	counts   map[telemetryKey]int64
	lastUsed map[telemetryKey]time.Time
}

func (s *Server) recordFeatureUsage(call *api.CallContext, feature string) {
	s.recordFeatureActor(call.GetActorId(), feature)
}

func (s *Server) recordFeatureActor(actorID, feature string) {
	if s.tenant == nil {
		return
	}
	if actorID == "" {
		actorID = "_anonymous"
	}
	now := time.Now()
	key := telemetryKey{now.In(featureUsageLocation).Format("2006-01-02"), feature, actorID}
	recorder := &s.featureTelemetry
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.counts == nil {
		recorder.counts = make(map[telemetryKey]int64)
		recorder.lastUsed = make(map[telemetryKey]time.Time)
	}
	recorder.counts[key]++
	if now.After(recorder.lastUsed[key]) {
		recorder.lastUsed[key] = now
	}
}

// RunFeatureTelemetry drains the server's counters until the serving context ends.
func (s *Server) RunFeatureTelemetry(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.FlushTelemetry(ctx)
		}
	}
}

// FlushTelemetry sends one best-effort snapshot without holding the request lock.
func (s *Server) FlushTelemetry(ctx context.Context) {
	recorder := &s.featureTelemetry
	recorder.mu.Lock()
	counts, lastUsed := recorder.counts, recorder.lastUsed
	recorder.counts, recorder.lastUsed = nil, nil
	recorder.mu.Unlock()

	type batchKey struct{ date, actor string }
	batches := make(map[batchKey]*api.RecordFeatureUsageBatchRpcRequest)
	for key, count := range counts {
		group := batchKey{key.bucketDate, key.actorID}
		batch := batches[group]
		if batch == nil {
			batch = &api.RecordFeatureUsageBatchRpcRequest{BucketDate: key.bucketDate, Context: &api.CallContext{ActorId: key.actorID}}
			batches[group] = batch
		}
		batch.Events = append(batch.Events, &api.FeatureUsageEvent{FeatureKey: key.featureKey, EventCount: count, LastUsedAt: timestamppb.New(lastUsed[key])})
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for _, batch := range batches {
		if ctx.Err() != nil {
			log.Print("feature telemetry flush deadline reached")
			break
		}
		batch.Context.DeadlineAt = timestamppb.New(deadline)
		if _, err := s.tenant.RecordFeatureUsageBatch(ctx, batch); err != nil {
			log.Printf("feature telemetry flush: %s", status.Code(err))
		}
	}
}

func (s *Server) registerFeatureRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/runtime/features", s.runtimeFeatures)
	platform := api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM
	s.publisherRoute(mux, "GET /api/v2/operator/features", owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORFEATURES, platform, "", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			query, err := personalGatewayQuery(r, "windowDays")
			if err != nil {
				return nil, err
			}
			switch query.Get("windowDays") {
			case "", "30", "90", "180":
			default:
				return nil, status.Error(codes.InvalidArgument, "windowDays must be 30, 90 or 180")
			}
			return s.tenant.ListOperatorFeatures(r.Context(), &api.ListOperatorFeaturesRpcRequest{Context: call})
		})
	s.publisherRoute(mux, "PUT /api/v2/operator/features/{featureKey}", owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORFEATURE, platform, "featureKey",
		func() proto.Message { return &api.OperatorFeatureUpsertRequest{} },
		func(r *http.Request, call *api.CallContext, input proto.Message) (proto.Message, error) {
			body := input.(*api.OperatorFeatureUpsertRequest)
			if r.URL.RawQuery != "" || body.Enabled == nil {
				return nil, status.Error(codes.InvalidArgument, "enabled is required and query parameters are not accepted")
			}
			resp, err := s.tenant.UpsertOperatorFeature(r.Context(), &api.UpsertOperatorFeatureRpcRequest{Context: call, FeatureKey: r.PathValue("featureKey"), Body: body})
			if err == nil {
				s.invalidateRuntimeFeaturesCache()
			}
			return resp, err
		})
	mux.HandleFunc("DELETE /api/v2/operator/features/{featureKey}", s.deleteFeatureOverride)
}

func (s *Server) runtimeFeatures(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	if s.tenant == nil {
		writeOwnerCallFailure(w, r, status.Error(codes.Unavailable, "tenant owner is not configured"))
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	result, err := s.tenant.GetRuntimeFeatures(ctx, &api.GetRuntimeFeaturesRpcRequest{Context: clients.CallContext(ctx)})
	writeFeatureResponse(w, r, result, err)
}

func (s *Server) deleteFeatureOverride(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller = platformCaller(caller)
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	call := clients.CallContext(ctx)
	if !requirePublisherWriteGuards(w, r, caller, call) {
		return
	}
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	key := r.PathValue("featureKey")
	resource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, Id: proto.String(key)}
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATORFEATUREOVERRIDE, resource, call.GetRequestId()); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	reason, ok := decodeOptionalOperatorReason(w, r, "")
	if !ok {
		return
	}
	if s.tenant == nil {
		writeOwnerCallFailure(w, r, status.Error(codes.Unavailable, "tenant owner is not configured"))
		return
	}
	result, err := s.tenant.DeleteOperatorFeatureOverride(ctx, &api.DeleteOperatorFeatureOverrideRpcRequest{Context: call, FeatureKey: key, Reason: proto.String(reason)})
	if err == nil {
		s.invalidateRuntimeFeaturesCache()
	}
	writeFeatureResponse(w, r, result, err)
}

func writeFeatureResponse(w http.ResponseWriter, r *http.Request, result proto.Message, err error) {
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	raw, err := publicjson.Marshal(result)
	if err != nil {
		writePublisherError(w, r, http.StatusBadGateway, "invalid_owner_response", "owner returned an invalid response")
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(raw))
}
