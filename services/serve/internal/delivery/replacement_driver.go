package delivery

import (
	"context"
	"encoding/json"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

const defaultReplacementSweepInterval = 2 * time.Second

// SweepPendingReplacements advances accepted version-switch and rollback
// operations using their committed owner evidence and AcceptedOperationGrant,
// so a replacement converges to readiness or failure recovery even if the
// browser tab that submitted the command closes.
func (s *Service) SweepPendingReplacements(ctx context.Context) error {
	_, err := s.sweepPendingReplacements(ctx)
	return err
}

func (s *Service) sweepPendingReplacements(ctx context.Context) (bool, error) {
	worked := false
	if s == nil || s.DB == nil || s.Runtime == nil || s.Resources == nil || s.References == nil || s.Identity == nil {
		return worked, nil
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, kind, resource_id, COALESCE(request_id,''), accepted_input
		FROM serve.operations
		WHERE kind IN ('update_workspace', 'rollback_workspace')
		  AND status IN ('accepted', 'running', 'awaiting_confirmation')
		ORDER BY updated_at ASC, id ASC
		LIMIT 20`)
	if err != nil {
		return worked, err
	}
	type pendingRow struct {
		operationID string
		kind        string
		resourceID  string
		requestID   string
		acceptedRaw []byte
	}
	var pending []pendingRow
	for rows.Next() {
		var row pendingRow
		if scanErr := rows.Scan(&row.operationID, &row.kind, &row.resourceID, &row.requestID, &row.acceptedRaw); scanErr != nil {
			_ = rows.Close()
			return worked, scanErr
		}
		pending = append(pending, row)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return worked, closeErr
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return worked, rowsErr
	}

	peerCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Serve.Service())
	for _, row := range pending {
		var input replacementInput
		if json.Unmarshal(row.acceptedRaw, &input) != nil || input.AcceptanceVersion != 1 {
			continue
		}
		request := &api.RuntimeReservationCommand{}
		scope := &api.AuthorizationScope{}
		if protojson.Unmarshal(input.Request, request) != nil || protojson.Unmarshal(input.Scope, scope) != nil {
			continue
		}
		if request.GetDeploymentId() != row.resourceID || request.GetWorkspaceId() == "" || input.Actor == "" {
			continue
		}
		reqID := row.requestID
		if reqID == "" {
			reqID = "sweep:" + row.operationID
		}
		selection := request.GetApplicationSelection()
		capabilityVersionID := selection.GetCapabilityVersionId()
		if capabilityVersionID == "" {
			capabilityVersionID = request.GetCapabilityVersionId()
		}
		plan := replacementPlan{
			operationID:         row.operationID,
			deploymentID:        row.resourceID,
			kind:                row.kind,
			call:                &api.CallContext{ActorId: input.Actor, Scope: scope, RequestId: reqID},
			workspaceID:         request.GetWorkspaceId(),
			expectedCurrent:     input.ExpectedCurrent,
			capabilityVersionID: capabilityVersionID,
			runtimeVersionID:    selection.GetRuntimeVersionId(),
		}
		if restoreAcceptedReplacement(input, &plan) != nil {
			continue
		}
		worked = true
		// Leave room for TKE lifecycle readback after the Pod termination grace period.
		stepCtx, cancel := context.WithTimeout(peerCtx, 60*time.Second)
		_, _ = s.runReplacement(stepCtx, plan)
		cancel()
	}
	return worked, nil
}

// RunReplacementDriver periodically drives pending Serve application
// replacements until the server shuts down.
func (s *Service) RunReplacementDriver(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = defaultReplacementSweepInterval
	}
	runDeliveryPoll(ctx, interval, s.sweepPendingReplacements)
}
