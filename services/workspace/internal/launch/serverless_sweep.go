package launch

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const coldExpiryKind = "expire_workspace_archive"

// Sweep records at most one retention operation per due Workspace. Identity
// requires an interactive action for the archive receipt and destructive
// cleanup. Without such an authorization the worker retains the archive or
// hot volume and exposes the pending operation for explicit continuation.
func (s *Service) processServerlessRetention(ctx context.Context, now time.Time) (bool, error) {
	rows, err := s.Store.DB().QueryContext(ctx, `
		SELECT w.id,w.tenant_id,w.created_by,w.status
		FROM workspace.workspaces w JOIN workspace.subscriptions s ON s.workspace_id=w.id
		WHERE w.billing_mode='SERVERLESS_CEILING' AND w.suspend_reason=''
		AND ((w.status='stopped_hot' AND w.hot_retention_until<=$1)
		  OR (w.status='active' AND s.current_period_end<=$1)
		  OR (w.status='archived_cold' AND w.cold_retention_until<=$1))
		AND NOT EXISTS (SELECT 1 FROM workspace.operations o WHERE o.resource_id=w.id
		  AND o.kind IN ('archive_workspace','expire_workspace_archive')
		  AND o.status IN ('accepted','running','awaiting_confirmation','needs_attention'))
		ORDER BY w.updated_at,w.id LIMIT $2`, now, lifecycleSweepLimit)
	if err != nil {
		return false, dbError(err)
	}
	type dueWorkspace struct{ id, tenant, actor, state string }
	var due []dueWorkspace
	for rows.Next() {
		var item dueWorkspace
		if err = rows.Scan(&item.id, &item.tenant, &item.actor, &item.state); err != nil {
			rows.Close()
			return false, dbError(err)
		}
		due = append(due, item)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, dbError(err)
	}
	var failures []error
	for _, item := range due {
		if err = s.enqueueServerlessRetention(ctx, now, item.id, item.tenant, item.actor, item.state); err != nil {
			failures = append(failures, err)
		}
	}
	return len(due) > 0, errors.Join(failures...)
}

func (s *Service) enqueueServerlessRetention(ctx context.Context, now time.Time, wid, tenant, actor, state string) error {
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	var due bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(CASE w.status
		WHEN 'stopped_hot' THEN w.hot_retention_until<=$3
		WHEN 'active' THEN s.current_period_end<=$3
		WHEN 'archived_cold' THEN w.cold_retention_until<=$3 END,false)
		FROM workspace.workspaces w JOIN workspace.subscriptions s ON s.workspace_id=w.id
		WHERE w.id=$1 AND w.status=$2 AND w.billing_mode='SERVERLESS_CEILING' AND w.suspend_reason=''
		FOR UPDATE OF w,s`, wid, state, now).Scan(&due)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !due) {
		return nil
	}
	if err != nil {
		return dbError(err)
	}
	if err = refuseServerlessConflict(ctx, tx, wid, true); status.Code(err) == codes.Aborted {
		return nil
	} else if err != nil {
		return err
	}
	var pending bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workspace.operations WHERE resource_id=$1
		AND kind IN ('archive_workspace','expire_workspace_archive')
		AND status IN ('accepted','running','awaiting_confirmation','needs_attention'))`, wid).Scan(&pending); err != nil {
		return dbError(err)
	}
	if pending {
		return nil
	}
	kind := archiveWorkspaceKind
	order := acceptedOrder{}
	if state == "archived_cold" {
		kind = coldExpiryKind
		order.Serverless = &serverlessOrder{State: state}
	} else {
		order.Serverless, _, err = s.lockServerlessOrder(ctx, tx, tenant, wid, kind)
		if status.Code(err) == codes.FailedPrecondition || status.Code(err) == codes.Aborted {
			return nil
		}
		if err != nil {
			return err
		}
		order.RetentionSweep = true
		var sweepActor, archiveAuthCtxID, archiveAcceptedAt string
		err = tx.QueryRowContext(ctx, `SELECT actor_id,
			accepted_input->>'retentionArchiveAuthorizationContextId',
			accepted_input->>'retentionArchiveAcceptedAt'
			FROM workspace.operations
			WHERE resource_id=$1 AND status='succeeded'
			AND kind IN ('create_workspace','stop_workspace','start_workspace','restore_workspace')
			AND COALESCE(accepted_input->>'retentionArchiveAuthorizationContextId','')<>''
			AND COALESCE(accepted_input->>'retentionArchiveAcceptedAt','')<>''
			ORDER BY created_at DESC,id DESC LIMIT 1`, wid).
			Scan(&sweepActor, &archiveAuthCtxID, &archiveAcceptedAt)
		if err == nil {
			actor = sweepActor
			order.AuthorizationContextID = archiveAuthCtxID
			order.RetentionArchiveAcceptedAt = archiveAcceptedAt
		} else if !errors.Is(err, sql.ErrNoRows) {
			return dbError(err)
		}
	}
	op, err := s.createServerlessOperation(ctx, tx, tenant, actor, "retention:"+wid, wid, kind, order)
	if err != nil {
		return err
	}
	if kind == coldExpiryKind {
		if _, err = tx.ExecContext(ctx, `UPDATE workspace.operations SET status='needs_attention',
			observation_result='unknown',error_code='OWNER_CAPABILITY_UNAVAILABLE' WHERE id=$1`, op.ID); err != nil {
			return dbError(err)
		}
	}
	return dbErrorIfPresent(tx.Commit())
}
