package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"time"

	contracts "opl-cloud/packages/contracts/go"
)

var ErrIdempotencyConflict = errors.New("idempotency key already used with different payload")
var ErrReceiptNotFound = errors.New("receipt not found")
var ErrInvalidReceiptInput = errors.New("invalid receipt input")
var ErrInvalidReceiptQuery = errors.New("invalid receipt query")
var ErrInvalidReceiptRetentionInput = errors.New("invalid receipt retention input")
var ErrReceiptRetentionShortening = errors.New("receipt retention cannot be shortened")
var ErrReceiptRetentionActive = errors.New("receipt retention is active")
var ErrReceiptLegalHold = errors.New("receipt is under legal hold")
var ErrInvalidReconciliationInput = errors.New("invalid reconciliation input")

const historicalArtifactReceiptType = "artifact.manifest.v1"
const historicalReviewReceiptType = "review.result.v1"

type ReceiptInput struct {
	Type                string         `json:"type"`
	Status              string         `json:"status"`
	Surface             string         `json:"surface"`
	AccountID           string         `json:"accountId,omitempty"`
	OrganizationID      string         `json:"organizationId"`
	WorkspaceID         string         `json:"workspaceId"`
	ProjectID           string         `json:"projectId"`
	TaskID              string         `json:"taskId"`
	RequestID           string         `json:"requestId"`
	ApprovalID          string         `json:"approvalId"`
	JobID               string         `json:"jobId"`
	ArtifactID          string         `json:"artifactId"`
	ReviewID            string         `json:"reviewId"`
	ContinuationID      string         `json:"continuationId"`
	Actor               map[string]any `json:"actor"`
	Plan                map[string]any `json:"plan"`
	Execution           map[string]any `json:"execution"`
	Environment         map[string]any `json:"environment"`
	InputRefs           map[string]any `json:"inputRefs"`
	OutputRefs          map[string]any `json:"outputRefs"`
	ReviewerChecks      map[string]any `json:"reviewerChecks"`
	Cost                map[string]any `json:"cost"`
	Owner               map[string]any `json:"owner"`
	Continuation        map[string]any `json:"continuation"`
	SupersedesReceiptID string         `json:"supersedesReceiptId"`
	IdempotencyKey      string         `json:"-"`
}

type ReceiptRetention struct {
	RetainUntil      time.Time                 `json:"retainUntil,omitempty"`
	LegalHold        bool                      `json:"legalHold"`
	PrivacyRedaction *PrivacyRedactionEvidence `json:"privacyRedaction,omitempty"`
}

func (retention ReceiptRetention) MarshalJSON() ([]byte, error) {
	type retentionJSON struct {
		RetainUntil      *time.Time                `json:"retainUntil,omitempty"`
		LegalHold        bool                      `json:"legalHold"`
		PrivacyRedaction *PrivacyRedactionEvidence `json:"privacyRedaction,omitempty"`
	}
	var retainUntil *time.Time
	if !retention.RetainUntil.IsZero() {
		value := retention.RetainUntil
		retainUntil = &value
	}
	return json.Marshal(retentionJSON{RetainUntil: retainUntil, LegalHold: retention.LegalHold, PrivacyRedaction: retention.PrivacyRedaction})
}

type PrivacyRedactionEvidence struct {
	AppliedAt time.Time `json:"appliedAt"`
	Reason    string    `json:"reason"`
	Eligible  bool      `json:"eligible"`
}

type ReceiptRetentionInput struct {
	ReceiptID      string    `json:"-"`
	RetainUntil    time.Time `json:"retainUntil,omitempty"`
	LegalHold      bool      `json:"legalHold"`
	IdempotencyKey string    `json:"-"`
}

type ReceiptPrivacyDeleteInput struct {
	ReceiptID      string `json:"-"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"-"`
}

type ReceiptRetentionResult struct {
	ReceiptID string           `json:"receiptId"`
	Retention ReceiptRetention `json:"retention"`
	Replayed  bool             `json:"replayed"`
}

type Receipt struct {
	ReceiptInput
	ReceiptID string           `json:"receiptId"`
	CreatedAt time.Time        `json:"createdAt"`
	Retention ReceiptRetention `json:"retention"`
	Replayed  bool             `json:"replayed"`
}

const (
	DefaultReceiptPageSize = 50
	MaxReceiptPageSize     = 100
)

type ReceiptQuery struct {
	AccountID            string
	OrganizationID       string
	WorkspaceID          string
	RequestID            string
	ProjectID            string
	TaskID               string
	JobID                string
	Type                 string
	TypePrefix           string
	IncludeType          string
	IncludeExecutionKind string
	Status               string
	Cursor               string
	Limit                int
}

type ReceiptPage struct {
	Lookup     *contracts.ReceiptLookupScope `json:"lookup,omitempty"`
	Receipts   []Receipt                     `json:"receipts"`
	NextCursor string                        `json:"nextCursor"`
	HasMore    bool                          `json:"hasMore"`
}

type receiptCursor struct {
	CreatedAt time.Time `json:"createdAt"`
	ReceiptID string    `json:"receiptId"`
}

func normalizeReceiptQuery(query ReceiptQuery) (ReceiptQuery, receiptCursor, error) {
	if query.Limit == 0 {
		query.Limit = DefaultReceiptPageSize
	}
	if query.Limit < 1 || query.Limit > MaxReceiptPageSize {
		return ReceiptQuery{}, receiptCursor{}, ErrInvalidReceiptQuery
	}
	if query.Type != "" && query.TypePrefix != "" {
		return ReceiptQuery{}, receiptCursor{}, ErrInvalidReceiptQuery
	}
	if query.RequestID != "" && query.AccountID == "" {
		return ReceiptQuery{}, receiptCursor{}, ErrInvalidReceiptQuery
	}
	if (query.IncludeExecutionKind != "" && query.IncludeType == "") ||
		(query.IncludeType != "" && query.Type == "" && query.TypePrefix == "") {
		return ReceiptQuery{}, receiptCursor{}, ErrInvalidReceiptQuery
	}
	if query.Cursor == "" {
		return query, receiptCursor{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(query.Cursor)
	if err != nil {
		return ReceiptQuery{}, receiptCursor{}, ErrInvalidReceiptQuery
	}
	var cursor receiptCursor
	if err := json.Unmarshal(payload, &cursor); err != nil || cursor.CreatedAt.IsZero() || cursor.ReceiptID == "" {
		return ReceiptQuery{}, receiptCursor{}, ErrInvalidReceiptQuery
	}
	return query, cursor, nil
}

func receiptLookupScope(query ReceiptQuery) *contracts.ReceiptLookupScope {
	if query.RequestID == "" && query.IncludeType == "" {
		return nil
	}
	return &contracts.ReceiptLookupScope{
		AccountID: query.AccountID, WorkspaceID: query.WorkspaceID, RequestID: query.RequestID,
		Type: query.Type, TypePrefix: query.TypePrefix,
		IncludeType: query.IncludeType, IncludeExecutionKind: query.IncludeExecutionKind,
	}
}

func encodeReceiptCursor(receipt Receipt) string {
	payload, _ := json.Marshal(receiptCursor{CreatedAt: receipt.CreatedAt, ReceiptID: receipt.ReceiptID})
	return base64.RawURLEncoding.EncodeToString(payload)
}

func isOpaqueReference(value string) bool {
	if value == "" || len(value) > 255 {
		return false
	}
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("._:-", r)) {
			return false
		}
	}
	return true
}

func evidenceID(prefix, idempotencyKey string) string {
	digest := sha256.Sum256([]byte(idempotencyKey))
	return prefix + "-" + hex.EncodeToString(digest[:8])
}

func validateReceiptInput(input ReceiptInput) error {
	// Typed owner evidence has exactly one writer: its authenticated domain Inbox
	// or coordination path. The generic HTTP writer must never mint these types.
	if input.Type == StopRefundReceiptType || input.Type == ArchiveConfirmedReceiptType || input.Type == LocalNoChargeReceiptType || input.Type == WalletActionReceiptType || input.Type == ProviderActionReceiptType || input.Type == GatewayWalletAdjustmentReceiptType || input.Type == PlanChangeReceiptType || input.Type == PlanChangeRefundReceiptType || input.Type == "package.uploaded.v1" || input.Type == "build.artifact_confirmed.v1" || input.Type == "build.failed.v1" || input.Type == "capability.version_registered.v1" || input.Type == "serve.agent_readiness_observed.v1" || input.Type == "catalog.policy_changed.v1" || input.Type == "serve.access_observed.v1" || input.Type == "fabric.resources_observed.v1" || input.Type == "wallet.operation_observed.v1" {
		return ErrInvalidReceiptInput
	}
	if input.Type == "" || input.Status == "" || input.Surface == "" || input.IdempotencyKey == "" || input.WorkspaceID == "" && input.Type != "gateway.wallet_adjustment.v1" {
		return ErrInvalidReceiptInput
	}
	if input.Type == historicalArtifactReceiptType || input.Type == historicalReviewReceiptType {
		return ErrInvalidReceiptInput
	}
	if (input.ContinuationID != "" || len(input.Continuation) > 0) &&
		(input.OrganizationID == "" || input.WorkspaceID == "" || input.ProjectID == "" || input.TaskID == "" || input.JobID == "") {
		return ErrInvalidReceiptInput
	}
	allowedStatus := map[string]bool{"planned": true, "approved": true, "running": true, "completed": true, "failed": true, "timed_out": true, "cancelled": true, "review_required": true, "review_blocked": true}
	billingCostValid := true
	if strings.HasPrefix(input.Type, "billing.") && strings.HasSuffix(input.Type, ".v1") {
		switch input.Type {
		case "billing.resource_purchased.v1", "billing.resource_renewed.v1", "billing.resource_expired.v1", "billing.resource_refunded.v1", "billing.charge_review_required.v1":
			billingCostValid = false
		case string(contracts.ReceiptTypeWorkspaceClosed):
			billingCostValid = validWorkspaceLaunchCloseoutReceipt(input)
		case "billing.reconciliation.v1":
			billingCostValid = validBillingCost(input.Cost)
		case "billing.workspace_purchased.v1", "billing.workspace_renewed.v1", "billing.workspace_expired.v1", "billing.workspace_refunded.v1":
			billingCostValid = input.Status == "completed" && validWorkspaceBillingCost(input.Cost, input.Type) && input.Cost["resourceId"] == input.WorkspaceID
		default:
			billingCostValid = false
		}
	}
	rotationEvidenceValid := input.Type != "workspace.gateway_key_rotated.v1" || validWorkspaceGatewayKeyRotationReceipt(input)
	walletAdjustmentValid := input.Type != "gateway.wallet_adjustment.v1" || validWalletAdjustmentReceipt(input)
	launchEvidenceValid := input.Type != "billing.workspace_purchased.v1" && input.Type != "workspace.created" || validWorkspaceLaunchReceipt(input)
	deletionEvidenceValid := input.Type != "workspace.deleted.v1" || validWorkspaceDeletionReceipt(input)
	if !allowedStatus[input.Status] || containsForbiddenReceiptKey(input) || !billingCostValid || !rotationEvidenceValid || !walletAdjustmentValid || !launchEvidenceValid || !deletionEvidenceValid {
		return ErrInvalidReceiptInput
	}
	return nil
}

func validWorkspaceLaunchReceipt(input ReceiptInput) bool {
	if !validCanonicalWorkspaceResourceReceiptIdentity(input) || input.IdempotencyKey != input.RequestID+":purchase-receipt" || input.SupersedesReceiptID != "" ||
		len(input.Actor) != 0 || len(input.Plan) != 0 || len(input.Environment) != 0 || len(input.InputRefs) != 0 || len(input.OutputRefs) != 0 ||
		len(input.ReviewerChecks) != 0 || len(input.Continuation) != 0 {
		return false
	}
	if input.Type == "workspace.created" {
		return len(input.Cost) == 0
	}
	return input.Type == "billing.workspace_purchased.v1"
}

// validWorkspaceDeletionStageEvidenceSummary validates the versioned evidence
// summary a deletion receipt carries. Ledger checks the structure and the stage
// completeness; it never re-judges the provider facts themselves.
func validWorkspaceDeletionStageEvidenceSummary(evidence any, version any) bool {
	if evidence == nil {
		// A receipt retained from before the evidence contract carries no summary. Its
		// absence is explicit and is never back-filled.
		return version == nil
	}
	versionNumber, ok := integerValue(version)
	if !ok || versionNumber != 1 {
		return false
	}
	digests, ok := contracts.WorkspaceDeleteStageEvidenceDigestList(evidence)
	if !ok {
		return false
	}
	return contracts.ValidWorkspaceDeleteStageEvidenceDigests(digests)
}

func validWorkspaceDeletionReceipt(input ReceiptInput) bool {
	if !validCanonicalWorkspaceResourceReceiptIdentity(input) || input.IdempotencyKey != input.RequestID+":deletion-receipt" || len(input.InputRefs) != 1 || !validWorkspaceDeletionOutputShape(input) || len(input.Cost) != 0 || input.SupersedesReceiptID != "" ||
		len(input.Actor) != 0 || len(input.Plan) != 0 || len(input.Environment) != 0 || len(input.ReviewerChecks) != 0 || len(input.Continuation) != 0 {
		return false
	}
	launchReceiptID, launchReceiptOK := input.InputRefs["launchReceiptId"].(string)
	if !launchReceiptOK || !isOpaqueReference(launchReceiptID) {
		return false
	}
	for _, field := range []string{"runtimeStatus", "gatewaySecretStatus", "attachmentStatus", "storageStatus", "computeStatus", "workspaceStatus"} {
		if input.OutputRefs[field] != "absent" {
			return false
		}
	}
	for _, value := range []map[string]any{input.Actor, input.Plan, input.Execution, input.Environment, input.InputRefs, input.OutputRefs, input.ReviewerChecks, input.Cost, input.Owner, input.Continuation} {
		if containsWorkspaceDeletionFinancialField(value) {
			return false
		}
	}
	// The stage evidence summary is the deletion's own confirmation record. Ledger
	// checks its shape and stage completeness so a partial or mislabelled summary
	// cannot be recorded as a completed deletion.
	if !validWorkspaceDeletionStageEvidenceSummary(input.Execution["stageEvidence"], input.Execution["stageEvidenceSchemaVersion"]) {
		return false
	}
	return true
}

func validCanonicalWorkspaceResourceReceiptIdentity(input ReceiptInput) bool {
	if input.Status != "completed" || input.Surface != "control_plane" || !isOpaqueReference(input.AccountID) || !isOpaqueReference(input.WorkspaceID) || !isOpaqueReference(input.RequestID) ||
		input.OrganizationID != "" || input.ProjectID != "" || input.TaskID != "" || input.ApprovalID != "" || input.JobID != "" || input.ArtifactID != "" || input.ReviewID != "" || input.ContinuationID != "" ||
		len(input.Owner) != 3 {
		return false
	}
	ownerAccountID, accountOK := input.Owner["accountId"].(string)
	ownerWorkspaceID, workspaceOK := input.Owner["workspaceId"].(string)
	ownerUserID, userOK := input.Owner["ownerUserId"].(string)
	if !accountOK || ownerAccountID != input.AccountID || !workspaceOK || ownerWorkspaceID != input.WorkspaceID || !userOK || !isOpaqueReference(ownerUserID) {
		return false
	}
	operationID, operationOK := input.Execution["operationId"].(string)
	resourceType, resourceTypeOK := input.Execution["resourceType"].(string)
	resourceID, resourceOK := input.Execution["resourceId"].(string)
	if !operationOK || operationID != input.RequestID || !resourceTypeOK || resourceType != "workspace" || !resourceOK || resourceID != input.WorkspaceID {
		return false
	}
	identityFields := len(input.Execution)
	if _, exists := input.Execution["applicationRetirement"]; exists {
		if input.Type != "workspace.deleted.v1" || !validWorkspaceApplicationRetirementReceipt(input) {
			return false
		}
		identityFields--
	}
	// The versioned stage evidence summary is an optional part of the same receipt
	// contract, so it does not count as an identity field. Its own validator decides
	// whether it is well formed.
	evidence, hasEvidence := input.Execution["stageEvidence"]
	version, hasVersion := input.Execution["stageEvidenceSchemaVersion"]
	if hasEvidence || hasVersion {
		if input.Type != "workspace.deleted.v1" || !validWorkspaceDeletionStageEvidenceSummary(evidence, version) {
			return false
		}
		identityFields -= 2
	}
	if mode, exists := input.Execution["provisioningMode"]; exists {
		if mode != string(contracts.WorkspaceProvisioningResourceOnly) || identityFields != 7 {
			return false
		}
		for _, field := range []string{"computeAllocationId", "storageId", "attachmentId"} {
			value, ok := input.Execution[field].(string)
			if !ok || !isOpaqueReference(value) {
				return false
			}
		}
		return true
	}
	if identityFields != 11 {
		return false
	}
	for _, field := range []string{"computeAllocationId", "storageId", "attachmentId", "runtimeId", "workspaceKeyFingerprint", "runtimeServiceName", "gatewaySecretRef"} {
		value, ok := input.Execution[field].(string)
		if !ok || !isOpaqueReference(value) {
			return false
		}
	}
	keyID, keyOK := integerValue(input.Execution["workspaceApiKeyId"])
	return keyOK && keyID > 0
}

func containsWorkspaceDeletionFinancialField(value any) bool {
	normalized, err := normalizedJSONValue(value)
	if err != nil {
		return true
	}
	return containsWorkspaceDeletionFinancialJSONField(normalized)
}

func containsWorkspaceDeletionFinancialJSONField(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			normalizedKey := strings.ToLower(key)
			for _, prefix := range []string{"cost", "refund", "debit", "wallet", "supersedes"} {
				if strings.HasPrefix(normalizedKey, prefix) {
					return true
				}
			}
			if containsWorkspaceDeletionFinancialJSONField(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsWorkspaceDeletionFinancialJSONField(child) {
				return true
			}
		}
	}
	return false
}

func validWalletAdjustmentReceipt(input ReceiptInput) bool {
	if input.Status != "completed" || input.Surface != "control_plane" || input.AccountID == "" || input.WorkspaceID != "" ||
		input.OrganizationID != "" || input.ProjectID != "" || input.TaskID != "" || input.ApprovalID != "" || input.JobID != "" ||
		input.ArtifactID != "" || input.ReviewID != "" || input.ContinuationID != "" || input.SupersedesReceiptID != "" || input.RequestID == "" ||
		len(input.Actor) != 1 || len(input.Execution) != 3 || len(input.Owner) != 1 || len(input.Plan) != 0 || len(input.Environment) != 0 ||
		len(input.OutputRefs) != 0 || len(input.ReviewerChecks) != 0 || len(input.Cost) != 0 || len(input.Continuation) != 0 {
		return false
	}
	operationID, operationOK := input.Execution["operationId"].(string)
	kind, kindOK := input.Execution["kind"].(string)
	amount, amountOK := integerValue(input.Execution["amountUsdMicros"])
	actor, actorOK := input.Actor["userId"].(string)
	owner, ownerOK := input.Owner["accountId"].(string)
	historyRef, historyOK := input.InputRefs["balanceHistoryRef"].(string)
	if !operationOK || !isOpaqueReference(operationID) || input.RequestID != operationID || !kindOK || amount <= 0 || !amountOK ||
		!actorOK || !isOpaqueReference(actor) || !ownerOK || owner != input.AccountID || !historyOK || !isOpaqueReference(historyRef) {
		return false
	}
	related, hasRelated := input.InputRefs["relatedOperationId"].(string)
	switch kind {
	case "recharge", "debit":
		return len(input.InputRefs) == 1 && !hasRelated
	case "business_refund":
		return len(input.InputRefs) == 2 && hasRelated && isOpaqueReference(related)
	default:
		return false
	}
}

func validWorkspaceGatewayKeyRotationReceipt(input ReceiptInput) bool {
	if input.Status != "completed" || input.Surface != "control_plane" || input.AccountID == "" || len(input.Execution) != 3 || len(input.OutputRefs) != 1 || len(input.Owner) != 1 {
		return false
	}
	operationID, operationOK := input.Execution["operationId"].(string)
	oldKeyID, oldOK := integerValue(input.Execution["oldKeyId"])
	newKeyID, newOK := integerValue(input.Execution["newKeyId"])
	fingerprint, fingerprintOK := input.OutputRefs["secretFingerprint"].(string)
	ownerID, ownerOK := input.Owner["userId"].(string)
	return operationOK && strings.TrimSpace(operationID) != "" && oldOK && newOK && oldKeyID > 0 && newKeyID > 0 && oldKeyID != newKeyID &&
		fingerprintOK && strings.TrimSpace(fingerprint) != "" && ownerOK && strings.TrimSpace(ownerID) != ""
}

func containsForbiddenReceiptKey(value any) bool {
	normalized, err := normalizedJSONValue(value)
	return err != nil || containsForbiddenJSONKey(normalized)
}

func containsForbiddenJSONKey(value any) bool {
	forbidden := map[string]bool{
		"apikey": true, "admintoken": true, "rawsub2apiresponse": true, "rawproviderresponse": true,
		"rawcredential": true, "credential": true, "password": true, "token": true, "secret": true,
		"signedurl": true, "presignedurl": true, "objectkey": true, "kubeconfig": true,
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if forbidden[strings.ToLower(key)] || containsForbiddenJSONKey(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsForbiddenJSONKey(child) {
				return true
			}
		}
	}
	return false
}

func normalizedJSONValue(value any) (any, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var normalized any
	err = decoder.Decode(&normalized)
	return normalized, err
}

func validBillingCost(cost map[string]any) bool {
	for _, key := range []string{"pricingVersion", "sub2apiRedeemCode", "resourceType", "resourceId"} {
		value, ok := cost[key].(string)
		if !ok || !isOpaqueReference(value) {
			return false
		}
	}
	for _, key := range []string{"periodStart", "paidThrough"} {
		value, ok := cost[key].(string)
		if !ok {
			return false
		}
		if _, err := time.Parse(time.RFC3339, value); err != nil {
			return false
		}
	}
	for _, key := range []string{"monthlyPriceCnyCents", "chargeUsdMicros"} {
		value, ok := integerValue(cost[key])
		if !ok || value < 0 {
			return false
		}
	}
	userID, ok := integerValue(cost["sub2apiUserId"])
	return ok && userID > 0
}

func validWorkspaceBillingCost(cost map[string]any, receiptType string) bool {
	wantFields := map[string]int{
		"billing.workspace_purchased.v1": 11,
		"billing.workspace_renewed.v1":   11,
		"billing.workspace_expired.v1":   9,
		"billing.workspace_refunded.v1":  13,
	}[receiptType]
	if receiptType == "billing.workspace_purchased.v1" || receiptType == "billing.workspace_renewed.v1" {
		if balance, present := cost["postChargeBalanceUsdMicros"]; present {
			postCharge, ok := integerValue(balance)
			if !ok || postCharge < 0 {
				return false
			}
			wantFields++
		}
	}
	if len(cost) != wantFields || cost["currency"] != "USD" || cost["billingUnit"] != "calendar_month" || cost["resourceType"] != "workspace" {
		return false
	}
	for _, key := range []string{"priceVersion", "resourceId"} {
		value, ok := cost[key].(string)
		if !ok || !isOpaqueReference(value) {
			return false
		}
	}
	periodStartText, periodOK := cost["periodStart"].(string)
	paidThroughText, paidOK := cost["paidThrough"].(string)
	periodStart, periodErr := time.Parse(time.RFC3339, periodStartText)
	paidThrough, paidErr := time.Parse(time.RFC3339, paidThroughText)
	if !periodOK || !paidOK || periodErr != nil || paidErr != nil || !paidThrough.After(periodStart) {
		return false
	}
	total, totalOK := integerValue(cost["totalUsdMicros"])
	components, componentsOK := cost["components"].(map[string]any)
	if !totalOK || total <= 0 || !componentsOK || len(components) != 2 {
		return false
	}
	compute, computeOK := components["compute"].(map[string]any)
	storage, storageOK := components["storage"].(map[string]any)
	if !computeOK || !storageOK || len(compute) != 3 || len(storage) != 4 || compute["resourceType"] != "compute" || storage["resourceType"] != "storage" {
		return false
	}
	for _, component := range []map[string]any{compute, storage} {
		resourceID, ok := component["resourceId"].(string)
		if !ok || !isOpaqueReference(resourceID) {
			return false
		}
	}
	computeCost, computeCostOK := integerValue(compute["chargeUsdMicros"])
	storageCost, storageCostOK := integerValue(storage["chargeUsdMicros"])
	storageGB, storageGBOK := integerValue(storage["sizeGb"])
	if !computeCostOK || !storageCostOK || !storageGBOK || computeCost <= 0 || storageCost <= 0 || storageGB <= 0 || computeCost > math.MaxInt64-storageCost || computeCost+storageCost != total {
		return false
	}
	if receiptType == "billing.workspace_expired.v1" {
		return true
	}
	userID, userOK := integerValue(cost["sub2apiUserId"])
	redeemCode, redeemOK := cost["sub2apiRedeemCode"].(string)
	if !userOK || userID <= 0 || !redeemOK || !isOpaqueReference(redeemCode) {
		return false
	}
	if receiptType == "billing.workspace_purchased.v1" || receiptType == "billing.workspace_renewed.v1" {
		return true
	}
	refund, refundOK := integerValue(cost["refundUsdMicros"])
	refundCode, refundCodeOK := cost["sub2apiRefundCode"].(string)
	return refundOK && refund == total && refundCodeOK && isOpaqueReference(refundCode)
}

func integerValue(value any) (int64, bool) {
	if number, ok := value.(json.Number); ok {
		parsed, err := number.Int64()
		return parsed, err == nil
	}
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return 0, false
	}
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return reflected.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if reflected.Uint() > uint64(1<<63-1) {
			return 0, false
		}
		return int64(reflected.Uint()), true
	case reflect.Float32, reflect.Float64:
		value := reflected.Float()
		maxExactInteger := float64((1 << 53) - 1)
		if reflected.Kind() == reflect.Float32 {
			maxExactInteger = (1 << 24) - 1
		}
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || math.Abs(value) > maxExactInteger {
			return 0, false
		}
		return int64(value), true
	default:
		return 0, false
	}
}

var reconciliationExceptionCodes = map[string]bool{
	"billing_operation_invalid":           true,
	"sub2api_balance_history_unavailable": true,
	"sub2api_charge_missing":              true,
	"sub2api_charge_mismatch":             true,
	"sub2api_refund_missing":              true,
	"sub2api_refund_mismatch":             true,
	"billing_refund_source_invalid":       true,
	"billing_refund_limit_exceeded":       true,
	"billing_transaction_duplicate":       true,
	"fabric_operations_unavailable":       true,
	"fabric_operation_missing":            true,
	"fabric_operation_mismatch":           true,
	"ledger_receipts_unavailable":         true,
	"ledger_receipt_missing":              true,
	"ledger_receipt_mismatch":             true,
}

func validateReconciliationInput(input ReconciliationInput) error {
	if strings.TrimSpace(input.IdempotencyKey) == "" || validateReconciliationReport(input.Report) != nil {
		return ErrInvalidReconciliationInput
	}
	return nil
}

func validateReconciliationReport(report map[string]any) error {
	normalizedValue, err := normalizedJSONValue(report)
	if err != nil {
		return ErrInvalidReconciliationInput
	}
	normalized, ok := normalizedValue.(map[string]any)
	if !ok || containsForbiddenJSONKey(normalized) {
		return ErrInvalidReconciliationInput
	}
	id, idOK := normalized["id"].(string)
	status, statusOK := normalized["status"].(string)
	counts, countsOK := report["counts"].(map[string]any)
	exceptions, exceptionsOK := normalized["exceptions"].([]any)
	if !idOK || strings.TrimSpace(id) == "" || !statusOK || (status != "ok" && status != "mismatch") || !countsOK || !exceptionsOK {
		return ErrInvalidReconciliationInput
	}
	checked, checkedOK := integerValue(counts["billingOperations"])
	matched, matchedOK := integerValue(counts["matched"])
	pending := int64(0)
	if value, present := counts["pending"]; present {
		var valid bool
		pending, valid = integerValue(value)
		if !valid || pending < 0 {
			return ErrInvalidReconciliationInput
		}
	}
	exceptionCount, exceptionCountOK := integerValue(counts["exceptions"])
	if !checkedOK || !matchedOK || !exceptionCountOK || checked < 0 || matched < 0 || exceptionCount < 0 || matched > checked || pending > checked-matched || exceptionCount != int64(len(exceptions)) {
		return ErrInvalidReconciliationInput
	}
	for _, value := range counts {
		count, ok := integerValue(value)
		if !ok || count < 0 {
			return ErrInvalidReconciliationInput
		}
	}
	exceptionResources := map[string]bool{}
	for _, value := range exceptions {
		exception, ok := value.(map[string]any)
		if !ok {
			return ErrInvalidReconciliationInput
		}
		resourceType, resourceTypeOK := exception["resourceType"].(string)
		resourceID, resourceIDOK := exception["resourceId"].(string)
		code, codeOK := exception["code"].(string)
		if !resourceTypeOK || (resourceType != "compute" && resourceType != "storage" && resourceType != "workspace") || !resourceIDOK || !isOpaqueReference(resourceID) || !codeOK || !reconciliationExceptionCodes[code] {
			return ErrInvalidReconciliationInput
		}
		identity := resourceType + "\x00" + resourceID
		if operationID, present := exception["operationId"]; present {
			operation, operationOK := operationID.(string)
			account, accountOK := exception["accountId"].(string)
			workspace, workspaceOK := exception["workspaceId"].(string)
			kind, kindOK := exception["kind"].(string)
			if !operationOK || !isOpaqueReference(operation) || !accountOK || !isOpaqueReference(account) ||
				!workspaceOK || (workspace != "" && !isOpaqueReference(workspace)) ||
				(resourceType == "workspace" && workspace != "" && workspace != resourceID) ||
				!kindOK || (kind != "purchase" && kind != "renewal" && kind != "refund") {
				return ErrInvalidReconciliationInput
			}
			identity = account + "\x00" + operation + "\x00" + kind
		} else {
			for _, field := range []string{"accountId", "workspaceId", "kind"} {
				if _, present := exception[field]; present {
					return ErrInvalidReconciliationInput
				}
			}
		}
		exceptionResources[identity] = true
	}
	if checked-matched-pending != int64(len(exceptionResources)) || (status == "ok" && len(exceptions) != 0) || (status == "mismatch" && len(exceptions) == 0) {
		return ErrInvalidReconciliationInput
	}
	return nil
}

func validateReconciliationResult(result ReconciliationResult) error {
	if validateReconciliationReport(result.Report) != nil {
		return ErrInvalidReconciliationInput
	}
	id, _ := result.Report["id"].(string)
	status, _ := result.Report["status"].(string)
	if result.ID != id || result.Status != status || result.BlockNewWorkspaces != (status == "mismatch") || result.Reason != "operator_reconciliation" {
		return ErrInvalidReconciliationInput
	}
	return nil
}

type ReconciliationInput struct {
	Report         map[string]any `json:"report"`
	IdempotencyKey string         `json:"-"`
}

type ReconciliationResult struct {
	ID                 string         `json:"id"`
	Status             string         `json:"status"`
	Report             map[string]any `json:"report"`
	BlockNewWorkspaces bool           `json:"blockNewWorkspaces"`
	Reason             string         `json:"reason"`
	CreatedAt          time.Time      `json:"createdAt"`
	Replayed           bool           `json:"replayed"`
}
