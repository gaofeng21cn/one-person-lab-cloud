import type {
  AccountClassificationCommandDTO,
  AuthSession,
  BatchAccountClassificationCommandDTO,
  EnrollGatewayAccountCommandDTO,
  OperatorAccountCloudAdoption,
  OperatorAccountCommandDTO,
  OperatorAccountDTO,
  OperatorAccountSegment,
  OperatorAccountSegmentFilter,
  OperatorLinkRelayEntitlementCommandDTO,
  OperatorPackageEntitlementCommandDTO,
  OperatorPlatformAdminCommandDTO,
  OperatorProvisionAccountCommandDTO,
  OperatorSeedLinkRelayEntitlementsCommandDTO,
  OperatorServiceEntitlementCommandDTO,
  OperatorWorkspacePurchaseEligibilityCommandDTO,
  ProvisionAccountRequest
} from "../api/dtos.ts";

export interface ProvisionAccountIntent {
  input: ProvisionAccountRequest;
  idempotencyKey: string;
}

export interface OperatorAccountIdentity {
  accountId: string;
  consoleUserId: string;
  sub2apiUserId: string;
  email: string;
}

function normalizedEmail(value: string) {
  return value.trim().toLowerCase();
}

export function isOperatorPlatformAdmin(account: Pick<OperatorAccountDTO, "accountId" | "role" | "platformAdminEnabled">) {
  return Boolean(account.platformAdminEnabled) || account.role === "admin" || account.accountId === "acct-admin";
}

export function isOperatorBootstrapAdmin(account: Pick<OperatorAccountDTO, "accountId" | "isBootstrapAdmin">) {
  if (typeof account.isBootstrapAdmin === "boolean") return account.isBootstrapAdmin;
  return account.accountId === "acct-admin";
}

export const packageEntitlementIdPattern = /^[a-z0-9][a-z0-9._-]{0,63}$/;

export function hasActivePackageEntitlement(
  account: Pick<OperatorAccountDTO, "packageEntitlements">,
  packageId: string,
  nowMs: number = Date.now()
) {
  const normalized = packageId.trim();
  if (!normalized || !account.packageEntitlements?.length) return false;
  return account.packageEntitlements.some((entry) => {
    if (entry.packageId !== normalized || !entry.enabled) return false;
    if (!entry.expiresAt) return true;
    const expiresMs = Date.parse(entry.expiresAt);
    return Number.isFinite(expiresMs) && expiresMs > nowMs;
  });
}

export function activePackageEntitlementIds(
  account: Pick<OperatorAccountDTO, "packageEntitlements">,
  nowMs: number = Date.now()
) {
  if (!account.packageEntitlements?.length) return [];
  const ids: string[] = [];
  for (const entry of account.packageEntitlements) {
    if (!entry.enabled) continue;
    if (entry.expiresAt) {
      const expiresMs = Date.parse(entry.expiresAt);
      if (!Number.isFinite(expiresMs) || expiresMs <= nowMs) continue;
    }
    if (!ids.includes(entry.packageId)) ids.push(entry.packageId);
  }
  return ids;
}

export const HIGH_TEST_BALANCE_USD_MICROS = 1_000_000_000n;

export const operatorSegmentFilterOptions: ReadonlyArray<{ id: OperatorAccountSegmentFilter; label: string }> = [
  { id: "external_commercial", label: "OPL Cloud 客户" },
  { id: "internal_staff", label: "内部用户" },
  { id: "other", label: "其他" },
  { id: "all", label: "全部 Gateway 用户" }
];

export function parseOperatorSegmentFilter(value: string | null | undefined): OperatorAccountSegmentFilter {
  switch (value) {
    case "external_commercial":
    case "internal_staff":
    case "other":
    case "unclassified":
    case "internal_and_test":
    case "sandbox_test":
    case "all":
      return value;
    default:
      return "external_commercial";
  }
}

export function segmentLabel(segment?: OperatorAccountSegment | string): string {
  switch (segment) {
    case "external_commercial":
      return "OPL Cloud 客户";
    case "internal_staff":
      return "内部用户";
    case "other":
      return "其他";
    case "sandbox_test":
      return "其他 · 测试";
    case "unclassified":
    default:
      return "其他 · 未归类";
  }
}

export function segmentTone(segment?: OperatorAccountSegment | string): "info" | "secondary" | "warning" | "success" {
  switch (segment) {
    case "external_commercial":
      return "info";
    case "internal_staff":
    case "other":
      return "secondary";
    case "sandbox_test":
    case "unclassified":
    default:
      return "warning";
  }
}

export function cloudAdoptionLabel(adoption?: OperatorAccountCloudAdoption | string): string {
  return adoption === "cloud_activated" ? "已绑定 Cloud 账户" : "纯 Gateway 主体";
}

export function heuristicClassificationSuggestion(
  account: Pick<OperatorAccountDTO, "email" | "wallet" | "segment">
): { segment: "internal_staff" | "other"; badge: string } | null {
  if (account.segment && account.segment !== "unclassified") return null;
  const email = account.email.trim().toLowerCase();
  const domain = email.split("@")[1] || "";
  if (domain.includes("onepersonlab") || domain.includes("opl.") || domain === "fenggaolab.org") {
    return { segment: "internal_staff", badge: "建议：内部用户（内部邮箱域名）" };
  }
  if (email.includes("+test") || email.startsWith("test") || email.startsWith("qa") || email.startsWith("sandbox")) {
    return { segment: "other", badge: "建议：归入其他（测试命名）" };
  }
  if (account.wallet.available && /^\d+$/.test(account.wallet.data.usdMicros)) {
    if (BigInt(account.wallet.data.usdMicros) >= HIGH_TEST_BALANCE_USD_MICROS) {
      return { segment: "other", badge: "建议：归入其他（高余额 ≥ $1,000）" };
    }
  }
  return null;
}

export function expectedWorkspacePurchaseEligibility(input: ProvisionAccountRequest) {
  if (input.segment) return input.segment === "external_commercial";
  return (input.admission ?? "full_cloud_customer") === "full_cloud_customer";
}

function normalizeProvisionInput(input: ProvisionAccountRequest): ProvisionAccountRequest {
  return {
    email: normalizedEmail(input.email),
    password: input.password,
    ...(input.name?.trim() ? { name: input.name.trim() } : {}),
    admission: input.admission ?? "full_cloud_customer",
    ...(input.segment ? { segment: input.segment } : {})
  };
}

export function sameProvisionInput(left: ProvisionAccountRequest, right: ProvisionAccountRequest) {
  return normalizedEmail(left.email) === normalizedEmail(right.email)
    && left.password === right.password
    && (left.name?.trim() || "") === (right.name?.trim() || "")
    && (left.admission ?? "full_cloud_customer") === (right.admission ?? "full_cloud_customer")
    && (left.segment ?? "") === (right.segment ?? "");
}

export function resolveProvisionAccountIntent(
  current: ProvisionAccountIntent | null,
  input: ProvisionAccountRequest,
  createKey: () => string
): ProvisionAccountIntent {
  const normalized = normalizeProvisionInput(input);
  if (current && sameProvisionInput(current.input, normalized)) return current;
  return { input: normalized, idempotencyKey: createKey() };
}

export function accountIdentity(account: OperatorAccountDTO): OperatorAccountIdentity {
  return {
    accountId: account.accountId,
    consoleUserId: account.consoleUserId,
    sub2apiUserId: account.sub2apiUserId,
    email: normalizedEmail(account.email)
  };
}

export function sameAccountIdentity(expected: OperatorAccountIdentity, account: OperatorAccountDTO) {
  const actual = accountIdentity(account);
  return actual.accountId === expected.accountId
    && actual.consoleUserId === expected.consoleUserId
    && actual.sub2apiUserId === expected.sub2apiUserId
    && actual.email === expected.email;
}

export function accountCommandSucceeded(command: OperatorAccountCommandDTO, accountId: string) {
  return command.accountId === accountId
    && command.status === "succeeded"
    && Boolean(command.operationId.trim());
}

export function provisionCommandSucceeded(
  command: OperatorProvisionAccountCommandDTO,
  input: ProvisionAccountRequest
) {
  return provisionCommandAccepted(command)
    && command.status === "succeeded"
    && command.workspacePurchaseEnabled === expectedWorkspacePurchaseEligibility(input);
}

// The owner's own outcome for one account-opening command.
//
// The owner accepts the command and answers with its own receipt. A receipt
// that is not yet succeeded is an open command, not a completed account: the
// Console reports the receipt and never an account the owner has not opened.
export type ProvisionAccountOutcome = "succeeded" | "pending" | "awaiting_confirmation" | "failed";

export function provisionAccountOutcome(command: OperatorProvisionAccountCommandDTO): ProvisionAccountOutcome {
  if (command.status === "succeeded") return "succeeded";
  if (command.status === "awaiting_confirmation") return "awaiting_confirmation";
  if (command.status === "failed") return "failed";
  return "pending";
}

// The receipt names the command the owner accepted: the operation it writes
// and the account the command is about. A receipt without them is not an
// answer.
export function provisionCommandAccepted(command: OperatorProvisionAccountCommandDTO): boolean {
  return Boolean(command?.operationId?.trim()) && Boolean(command?.accountId?.trim());
}

// The owner's own account list identifies an account by its Gateway subject,
// while the owner names the account it opened with its own account id. The
// email is the one fact both carry, and the Gateway directory holds one
// account per email, so the readback matches on it instead of on an id the
// owner never published.
export function provisionOwnerReadbackMatches(
  account: OperatorAccountDTO,
  command: OperatorProvisionAccountCommandDTO,
  input: ProvisionAccountRequest
) {
  const email = normalizedEmail(input.email);
  return normalizedEmail(account.email) === email
    && account.status === "active"
    && account.workspacePurchaseEnabled === command.workspacePurchaseEnabled
    && account.gatewayIdentity.available
    && normalizedEmail(account.gatewayIdentity.data.email) === email
    && account.gatewayIdentity.data.status === "active";
}

export function eligibilityCommandSucceeded(
  command: OperatorWorkspacePurchaseEligibilityCommandDTO,
  accountId: string,
  enabled: boolean
) {
  return accountCommandSucceeded(command, accountId)
    && command.workspacePurchaseEnabled === enabled;
}

export function serviceEntitlementCommandSucceeded(
  command: OperatorServiceEntitlementCommandDTO,
  accountId: string,
  serviceId: string,
  enabled: boolean,
  role?: string
) {
  const expectedRole = role?.trim().toLowerCase();
  const actualRole = (command.role || "user").trim().toLowerCase();
  return accountCommandSucceeded(command, accountId)
    && command.serviceId === serviceId
    && command.effectiveEnabled === enabled
    && (!expectedRole || actualRole === expectedRole);
}

export function platformAdminCommandSucceeded(
  command: OperatorPlatformAdminCommandDTO,
  accountId: string,
  enabled: boolean
) {
  return accountCommandSucceeded(command, accountId)
    && command.platformAdminEnabled === enabled;
}

export function linkRelayCommandSucceeded(
  command: OperatorLinkRelayEntitlementCommandDTO,
  accountId: string,
  enabled: boolean
) {
  return accountCommandSucceeded(command, accountId)
    && command.linkRelayEnabled === enabled;
}

export function seedLinkRelayCommandSucceeded(
  command: OperatorSeedLinkRelayEntitlementsCommandDTO
) {
  return command.status === "succeeded"
    && Boolean(command.operationId.trim())
    && Number.isInteger(command.scannedCount) && command.scannedCount >= 0
    && Number.isInteger(command.seededCount) && command.seededCount >= 0
    && Number.isInteger(command.existingCount) && command.existingCount >= 0
    && command.seededCount + command.existingCount <= command.scannedCount;
}

export function packageEntitlementCommandSucceeded(
  command: OperatorPackageEntitlementCommandDTO,
  accountId: string,
  packageId: string,
  enabled: boolean
) {
  return accountCommandSucceeded(command, accountId)
    && command.packageId === packageId
    && command.enabled === enabled;
}

export function classificationCommandSucceeded(
  command: AccountClassificationCommandDTO,
  accountId: string,
  segment: OperatorAccountSegment
) {
  return accountCommandSucceeded(command, accountId) && command.segment === segment;
}

export function batchClassificationCommandSucceeded(
  command: BatchAccountClassificationCommandDTO,
  segment: OperatorAccountSegment
) {
  return command.status === "succeeded"
    && Boolean(command.operationId.trim())
    && command.segment === segment
    && Number.isInteger(command.updatedCount)
    && command.updatedCount >= 1;
}

export function enrollCommandSucceeded(
  command: EnrollGatewayAccountCommandDTO,
  actorId: string
) {
  return command.actorId === actorId
    && command.status === "succeeded"
    && Boolean(command.operationId.trim())
    && Boolean(command.accountId.trim())
    && Boolean(command.tenantId.trim())
    && command.walletBindingActive === true;
}

export function operatorAccountExplicitDisplayName(
  account: Pick<OperatorAccountDTO, "displayName" | "tenantName" | "email" | "gatewayIdentity">
): string {
  const emailLower = (account.email || "").trim().toLowerCase();
  const candidates = [
    account.displayName,
    account.tenantName,
    account.gatewayIdentity?.available ? account.gatewayIdentity.data.displayName : undefined
  ];
  for (const raw of candidates) {
    const trimmed = (raw || "").trim();
    if (trimmed && trimmed.toLowerCase() !== emailLower) {
      return trimmed;
    }
  }
  return "";
}

export function operatorAccountPrimaryName(
  account: Pick<OperatorAccountDTO, "displayName" | "tenantName" | "email" | "gatewayIdentity" | "sub2apiUserId" | "accountId">
): string {
  const explicit = operatorAccountExplicitDisplayName(account);
  if (explicit) return explicit;
  const email = (account.email || "").trim();
  if (email.includes("@")) {
    const localPart = email.split("@")[0]?.trim();
    if (localPart) return localPart;
  }
  return email || account.sub2apiUserId || account.accountId;
}

export function resolveOperatorSubjectDisplay(
  subjectId: string | undefined | null,
  accounts: ReadonlyArray<OperatorAccountDTO>,
  session: AuthSession | null | undefined
): { name: string; detail: string } {
  const id = (subjectId || "").trim();
  if (!id) return { name: "", detail: "" };
  const matched = accounts.find(
    (item) => item.sub2apiUserId === id || item.actorId === id || item.accountId === id || item.tenantId === id
  );
  if (matched) {
    const name = operatorAccountPrimaryName(matched);
    return {
      name,
      detail: `${matched.email}${matched.sub2apiUserId ? ` · #${matched.sub2apiUserId}` : ""}`
    };
  }
  if (session?.user && (session.user.id === id || session.user.accountId === id)) {
    const email = (session.user.email || "").trim();
    const fallback = email.includes("@") ? email.split("@")[0] || email : email;
    const name = session.user.name?.trim() || fallback;
    return {
      name,
      detail: email ? `${email} · #${session.user.id}` : `#${session.user.id}`
    };
  }
  return { name: "", detail: id };
}
