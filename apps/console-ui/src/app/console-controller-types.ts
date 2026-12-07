import type {
  AdminOperationDTO,
  AdminTenantPageDTO,
  AdminWalletAdjustmentOperationDTO,
  AdminWalletAdjustmentRequest,
  AdminWalletOperationDTO,
  AdminWalletOperationPageDTO,
  AnnouncementDraftRequest,
  AnnouncementPageDTO,
  AuthSession,
  BillingReceipt,
  BillingReceiptPage,
  GatewayAccountUsageSummaryDTO,
  GatewayBalanceHistoryPageDTO,
  GatewayEndpointDTO,
  GatewayKeyPageDTO,
  GatewayKeySummaryDTO,
  GatewayKeyUsagePageDTO,
  GatewayUsagePeriod,
  GatewayUsageSummaryDTO,
  GatewayWallet,
  OperatorAccountPageDTO,
  OperatorAccountDTO,
  OperatorAccountSegment,
  OperatorAccountSegmentFilter,
  EnrollableAccountSegment,
  OperatorProvisionAccountCommandDTO,
  OperatorSeedLinkRelayEntitlementsCommandDTO,
  OperatorSoftwarePackageCatalogDTO,
  ProvisionAccountRequest,
  OperatorAnnouncementPageDTO,
  OperatorHealthDTO,
  OperatorOverviewDTO,
  OperatorWorkspaceDTO,
  OperatorWorkspacePageDTO,
  SourceEnvelope,
  WorkspaceDTO,
  WorkspaceDeletionDTO,
  WorkspaceModelConfigurationDTO,
  WorkspaceModelSelectionDTO,
  WorkspaceOwnerOperationDTO,
  WorkspaceListData,
  WorkspaceSettlementTrend,
} from "../api/dtos.ts";
import type { TenantTransactionPage, TenantTransactionTrend } from "../api/workspace-transactions-api.ts";

export interface RemoteState<T> {
  value: T | null;
  loading: boolean;
  error: string;
}

export interface WorkspaceSourceProjectionLease {
  isCurrent: () => boolean;
  commit: () => boolean;
}

export interface ConsoleSources {
  operatorOverview: RemoteState<SourceEnvelope<OperatorOverviewDTO>>;
  operatorHealth: RemoteState<SourceEnvelope<OperatorHealthDTO>>;
}

export interface GatewayAccountReadController {
  wallet: RemoteState<SourceEnvelope<GatewayWallet>>;
  accountUsage: RemoteState<SourceEnvelope<GatewayAccountUsageSummaryDTO>>;
  balanceHistory: RemoteState<SourceEnvelope<GatewayBalanceHistoryPageDTO>>;
  endpoint: RemoteState<SourceEnvelope<GatewayEndpointDTO>>;
  balanceHistoryPage: number;
  refresh: () => Promise<void>;
  changeBalancePage: (page: number) => Promise<void>;
}

export type CustomerWorkspaceAccessState = "unknown" | "allowed" | "not_enabled" | "forbidden";

export interface CustomerWorkspaceReadController {
  access: CustomerWorkspaceAccessState;
  workspaces: RemoteState<SourceEnvelope<WorkspaceListData>>;
  detail: RemoteState<SourceEnvelope<WorkspaceDTO | null>>;
  page: number;
  pages: number;
  activeWorkspace: WorkspaceDTO | null;
  refresh: () => Promise<SourceEnvelope<WorkspaceDTO | null> | null>;
  changePage: (page: number) => Promise<void>;
}

export type WorkspaceModelsIssue = "" | "unavailable" | "unconfirmed" | "closeout_unconfirmed" | "failed";

export interface WorkspaceModelsController {
  configuration: RemoteState<SourceEnvelope<WorkspaceModelConfigurationDTO>>;
  operation: RemoteState<WorkspaceOwnerOperationDTO>;
  busy: boolean;
  issue: WorkspaceModelsIssue;
  updateError: string;
  refresh: () => Promise<void>;
  refreshOperation: () => Promise<void>;
  update: (selections: WorkspaceModelSelectionDTO[]) => Promise<boolean>;
}

export interface OperatorResourceReadController {
  workspaces: RemoteState<SourceEnvelope<OperatorWorkspacePageDTO>>;
  detail: RemoteState<SourceEnvelope<OperatorWorkspaceDTO>>;
  page: number;
  pages: number;
  selectedWorkspaceId: string;
  load: () => Promise<void>;
  changePage: (page: number) => Promise<void>;
  selectWorkspace: (workspaceId: string) => Promise<void>;
  refresh: () => Promise<void>;
  refreshWorkspace: (workspaceId: string) => Promise<void>;
  reset: () => void;
}

export type AuthStatus = "public" | "checking" | "ready" | "error" | "logout_pending" | "logout_unconfirmed";
export type BillingView = "terms" | "receipts" | "ledger";
export type WorkspaceLaunchStep = "configure" | "confirm";
export type GlobalSlide = "account" | "";

export interface ConsoleTransientState {
  session: AuthSession | null;
  authStatus: AuthStatus;
  authError: string;
  toast: { text: string; tone: "good" | "danger" };
  globalSlide: GlobalSlide;
}

export interface WorkspaceLaunchController {
  launchName: string;
  setLaunchName: (value: string) => void;
  launchStep: WorkspaceLaunchStep;
  setLaunchStep: (value: WorkspaceLaunchStep) => void;
  walletUsdMicros: string | null;
  customerOwned: boolean;
  launchSessionAvailable: boolean;
  busy: boolean;
  prepareNewWorkspaceLaunch: () => void;
}

export interface WorkspaceDeleteController {
  busy: boolean;
  issue: "" | "unavailable" | "unconfirmed";
  loading: boolean;
  operation: WorkspaceDeletionDTO | null;
  refresh: () => Promise<void>;
  deleteCurrentWorkspace: () => Promise<void>;
}

export interface GatewayUsageController {
  keys: RemoteState<SourceEnvelope<GatewayKeyPageDTO>>;
  usage: RemoteState<SourceEnvelope<GatewayKeyUsagePageDTO>>;
  summary: RemoteState<SourceEnvelope<GatewayUsageSummaryDTO>>;
  selection: {
    mode: "all" | "key";
    key: GatewayKeySummaryDTO | null;
    status: "idle" | "ready" | "confirming" | "unavailable" | "missing" | "reauthentication_required";
  };
  keySearch: string;
  selectedKeyId: string;
  period: GatewayUsagePeriod;
  page: number;
  usageArchiveEnabled: boolean;
  archivedMonths: string[];
  exporting: boolean;
  refresh: () => Promise<void>;
  exportUsage: () => Promise<void>;
  selectKey: (keyId: string) => Promise<void>;
  selectPeriod: (period: GatewayUsagePeriod) => Promise<void>;
  changePage: (page: number) => Promise<void>;
  searchKeys: (search: string) => Promise<void>;
  changeKeyPage: (page: number) => Promise<void>;
  retryKeys: () => Promise<void>;
  cancelKeyQuery: () => void;
  retrySummary: () => Promise<void>;
  retryUsage: () => Promise<void>;
}

export interface BillingController {
  view: BillingView;
  setView: (view: BillingView) => void;
  receipts: RemoteState<SourceEnvelope<BillingReceiptPage>>;
  receiptsNoLegacyAccount: boolean;
  // The personal history of a retired account is not served any more, so the
  // page says that instead of rendering an empty bill collection.
  historicalBillingRetired: boolean;
  trend: RemoteState<SourceEnvelope<WorkspaceSettlementTrend>>;
  trendNoLegacyAccount: boolean;
  hasLegacyArchive?: boolean;
  tenantTransactions?: RemoteState<TenantTransactionPage>;
  tenantTransactionsPermissionDenied?: boolean;
  tenantTransactionsHasMore?: boolean;
  loadMoreTenantTransactions?: () => Promise<void>;
  resetTenantTransactions?: () => Promise<void>;
  tenantTrend?: RemoteState<TenantTransactionTrend>;
  tenantTrendPermissionDenied?: boolean;
  detail: RemoteState<SourceEnvelope<BillingReceipt>>;
  selectedReceiptId: string;
  pageNumber: number;
  canNext: boolean;
  canPrevious: boolean;
  refresh: () => Promise<void>;
  openReceipt: (receiptId: string) => Promise<void>;
  closeReceipt: () => void;
  nextPage: () => Promise<void>;
  previousPage: () => Promise<void>;
}

export type BatchAccountCapabilityKey =
  | "workspace_purchase"
  | "link_relay"
  | (string & {});

export interface OperatorAccountController {
  accounts: RemoteState<SourceEnvelope<OperatorAccountPageDTO>>;
  softwarePackages: RemoteState<SourceEnvelope<OperatorSoftwarePackageCatalogDTO>>;
  page: number;
  pages: number;
  searchQuery: string;
  segment: OperatorAccountSegmentFilter;
  provisionOperation: OperatorProvisionAccountCommandDTO | null;
  /** The owner's own Operation for the open command, when the owner answered it. */
  provisionStep: AdminOperationDTO | null;
  /** Whether the owner answered the operation read for the open command. */
  provisionStepReadable: boolean;
  provisionBusy: boolean;
  relaySeedBusy: boolean;
  batchBusy: boolean;
  busyAccountIds: string[];
  refresh: () => Promise<void>;
  changePage: (page: number) => Promise<void>;
  changeSegment: (segment: OperatorAccountSegmentFilter) => Promise<void>;
  searchAccounts: (query: string) => Promise<void>;
  setProvisionOperation: (operation: OperatorProvisionAccountCommandDTO | null) => void;
  provision: (input: ProvisionAccountRequest) => Promise<{
    operation: OperatorProvisionAccountCommandDTO;
    account: OperatorAccountDTO | null;
  } | null>;
  refreshProvisionStep: () => Promise<void>;
  disable: (accountId: string) => Promise<void>;
  setWorkspacePurchaseEligibility: (accountId: string, enabled: boolean) => Promise<void>;
  setServiceEntitlement: (accountId: string, serviceId: string, enabled: boolean, role?: string) => Promise<void>;
  setPlatformAdmin: (accountId: string, enabled: boolean) => Promise<void>;
  setLinkRelayEntitlement: (accountId: string, enabled: boolean) => Promise<void>;
  seedActiveLinkRelayEntitlements: () => Promise<OperatorSeedLinkRelayEntitlementsCommandDTO | null>;
  setPackageEntitlement: (accountId: string, packageId: string, enabled: boolean) => Promise<boolean>;
  setAccountClassification: (
    accountId: string,
    input: { segment: OperatorAccountSegment; billingGroup?: string; notes?: string; reason?: string }
  ) => Promise<boolean>;
  batchSetAccountClassifications: (
    actorIds: string[],
    input: { segment: OperatorAccountSegment; billingGroup?: string; reason?: string }
  ) => Promise<boolean>;
  batchSetAccountCapability: (
    accountIds: string[],
    capability: BatchAccountCapabilityKey,
    enabled: boolean
  ) => Promise<boolean>;
  enrollGatewayAccount: (
    accountId: string,
    input: { segment: EnrollableAccountSegment; name?: string; billingGroup?: string; notes?: string; reason?: string }
  ) => Promise<boolean>;
  suspendTenantLifecycle: (tenantId: string, accountId: string, reason: string) => Promise<boolean>;
  reenableTenantLifecycle: (tenantId: string, accountId: string, reason: string) => Promise<boolean>;
}

export interface OperatorAnnouncementController {
  announcements: RemoteState<SourceEnvelope<OperatorAnnouncementPageDTO>>;
  createBusy: boolean;
  busyAnnouncementIds: string[];
  refresh: () => Promise<void>;
  create: (input: AnnouncementDraftRequest) => Promise<boolean>;
  publish: (announcementId: string) => Promise<void>;
  withdraw: (announcementId: string) => Promise<void>;
}

export interface CustomerAnnouncementController {
  announcements: RemoteState<SourceEnvelope<AnnouncementPageDTO>>;
  busyAnnouncementId: string;
  refresh: () => Promise<void>;
  markRead: (announcementId: string) => Promise<void>;
}

// The administrator's tenant lifecycle. The Tenant owner owns the Tenant's
// status, so the Console reads that status and offers only the command the
// owner accepts for it.
export interface TenantLifecycleController {
  tenants: RemoteState<SourceEnvelope<AdminTenantPageDTO>>;
  busy: boolean;
  busyTenantIds: string[];
  refresh: () => Promise<void>;
  loadMore: () => Promise<void>;
  suspend: (tenantId: string) => Promise<void>;
  reenable: (tenantId: string) => Promise<void>;
}

// The administrator's balance change. The Gateway owner owns the money and the
// Tenant whose balance changes, so the Console addresses the owner's own
// command with a Tenant id and shows the owner's own Operation and wallet
// operation rows back.
export interface AdminWalletController {
  tenantId: string;
  records: RemoteState<SourceEnvelope<AdminWalletOperationPageDTO>>;
  operation: AdminWalletAdjustmentOperationDTO | null;
  record: AdminWalletOperationDTO | null;
  busy: boolean;
  busyTenantIds: string[];
  submit: (tenantId: string, input: AdminWalletAdjustmentRequest) => Promise<AdminWalletAdjustmentOperationDTO | null>;
  load: (tenantId: string) => Promise<void>;
  refresh: () => Promise<void>;
  reverify: () => Promise<void>;
  reset: () => void;
}
