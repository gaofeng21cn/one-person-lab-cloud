import { formatUsdMicros } from "../console-model.ts";
import { getJson, postJson, putJson, type ApiError } from "./console-api.ts";
import type { ComputePlanDTO, StoragePlanDTO } from "./dtos.ts";
import { listAvailableComputePlans, listAvailableStoragePlans } from "./workspaces-api.ts";

export interface AdminWebuiVersion {
  id: string;
  name: string;
  versionLabel: string;
  artifactDigest?: string;
  status: string;
  createdAt?: string;
}

export interface AdminBuildPolicy {
  id: string;
  runtimeVersionId: string;
  policyVersion: string;
  defaultWebuiVersionId?: string;
  effectiveAt?: string;
  createdAt?: string;
}

export interface AdminPricePolicy {
  id: string;
  versionLabel: string;
  computePlanId: string;
  storagePlanId: string;
  computeMonthlyUSDMicros: string;
  storageMonthlyUSDMicros: string;
  productMonthlyUSDMicros: string;
  currency: string;
  periodMonths: number;
  dailyUSDMicros?: string;
  allowedPeriodDays?: number[];
  planChangePolicyVersion?: string;
  validFrom: string;
  validUntil?: string;
  createdAt: string;
}

export interface AdminRefundPolicy {
  id: string;
  versionLabel: string;
  algorithm: string;
  retentionPolicyVersionId: string;
  customerTerms: string;
  validFrom: string;
  validUntil?: string;
  createdAt: string;
}

export interface AdminRetentionPolicy {
  id: string;
  versionLabel: string;
  workspaceDataDisposition?: string;
  hotRetentionHours?: number;
  coldRetentionDays?: number;
  tenantRestoreDays?: number;
  customerTerms: string;
  createdAt: string;
}

export interface AdminCatalogSnapshot {
  computePlans: ComputePlanDTO[];
  storagePlans: StoragePlanDTO[];
  pricePolicies: AdminPricePolicy[];
  refundPolicies: AdminRefundPolicy[];
  retentionPolicies: AdminRetentionPolicy[];
  webuiVersions: AdminWebuiVersion[];
  buildPolicy: AdminBuildPolicy | null;
}

export interface CreateAdminComputePlanInput {
  name: string;
  tierCode?: string;
  vcpus: number;
  memoryMiB: number;
  fabricTargetId?: string;
  providerProfileId: string;
  providerSkuId: string;
  providerCapabilityVersion: string;
  validFrom: string;
}

export interface CreateAdminStoragePlanInput {
  name: string;
  capacityGiB: number;
  shrinkSupported: boolean;
  fabricTargetId?: string;
  providerProfileId: string;
  providerSkuId: string;
  validFrom: string;
}

export interface CreateAdminPricePolicyInput {
  versionLabel: string;
  computePlanId: string;
  storagePlanId: string;
  computeMonthlyUSDMicros: string;
  storageMonthlyUSDMicros: string;
  productMonthlyUSDMicros: string;
  periodMonths: number;
  dailyUSDMicros: string;
  allowedPeriodDays: number[];
  validFrom: string;
}

export interface CreateAdminRefundPolicyInput {
  versionLabel: string;
  algorithm: "workspace-serverless-stop-refund-v1" | "workspace-delete-refund-v1";
  retentionPolicyVersionId: string;
  customerTerms: string;
  validFrom: string;
}

interface CursorPage<T> {
  items?: T[];
  nextCursor?: string;
}

async function listPricePolicies(signal: AbortSignal): Promise<AdminPricePolicy[]> {
  const items: AdminPricePolicy[] = [];
  let cursor = "";
  for (;;) {
    const query = cursor ? `?limit=100&cursor=${encodeURIComponent(cursor)}` : "?limit=100";
    const page = await getJson<CursorPage<AdminPricePolicy>>(`/api/v2/admin/catalog/price-policies${query}`, { signal });
    items.push(...(page.items ?? []));
    cursor = page.nextCursor || "";
    if (!cursor) return items;
  }
}

async function listRefundPolicies(signal: AbortSignal): Promise<AdminRefundPolicy[]> {
  const items: AdminRefundPolicy[] = [];
  let cursor = "";
  for (;;) {
    const query = cursor ? `?limit=100&cursor=${encodeURIComponent(cursor)}` : "?limit=100";
    const page = await getJson<CursorPage<AdminRefundPolicy>>(`/api/v2/admin/catalog/refund-policies${query}`, { signal });
    items.push(...(page.items ?? []));
    cursor = page.nextCursor || "";
    if (!cursor) return items;
  }
}

async function listRetentionPolicies(signal: AbortSignal): Promise<AdminRetentionPolicy[]> {
  const items: AdminRetentionPolicy[] = [];
  let cursor = "";
  for (;;) {
    const query = cursor ? `?limit=100&cursor=${encodeURIComponent(cursor)}` : "?limit=100";
    const page = await getJson<CursorPage<AdminRetentionPolicy>>(`/api/v2/admin/catalog/retention-policies${query}`, { signal });
    items.push(...(page.items ?? []));
    cursor = page.nextCursor || "";
    if (!cursor) return items;
  }
}

async function listWebuiVersions(signal: AbortSignal): Promise<AdminWebuiVersion[]> {
  const items: AdminWebuiVersion[] = [];
  let cursor = "";
  for (;;) {
    const page = await getJson<CursorPage<AdminWebuiVersion>>(`/api/v2/catalog/webui-versions?cursor=${encodeURIComponent(cursor)}`, { signal });
    items.push(...(page.items ?? []));
    cursor = page.nextCursor || "";
    if (!cursor) return items;
  }
}

async function readBuildPolicy(signal: AbortSignal): Promise<AdminBuildPolicy | null> {
  try {
    return await getJson<AdminBuildPolicy>("/api/v2/admin/catalog/build-policy", { signal });
  } catch (error) {
    if ((error as ApiError | null)?.status === 404) return null;
    throw error;
  }
}

export async function fetchAdminCatalogSnapshot(signal: AbortSignal): Promise<AdminCatalogSnapshot> {
  const [computePlans, storagePlans, pricePolicies, refundPolicies, retentionPolicies, webuiVersions, buildPolicy] = await Promise.all([
    listAvailableComputePlans(),
    listAvailableStoragePlans(),
    listPricePolicies(signal),
    listRefundPolicies(signal),
    listRetentionPolicies(signal),
    listWebuiVersions(signal),
    readBuildPolicy(signal)
  ]);
  return { computePlans, storagePlans, pricePolicies, refundPolicies, retentionPolicies, webuiVersions, buildPolicy };
}

export async function setAdminDefaultBuildWebui(defaultWebuiVersionId: string, csrfToken: string, signal: AbortSignal): Promise<AdminBuildPolicy> {
  const current = await readBuildPolicy(signal);
  if (!current?.runtimeVersionId || !current?.policyVersion) {
    throw new Error("当前尚未配置默认 Runtime 基座策略，请先在「应用运行基座」设置默认基座。");
  }
  return putJson<AdminBuildPolicy>(
    "/api/v2/admin/catalog/build-policy",
    {
      runtimeVersionId: current.runtimeVersionId,
      expectedPolicyVersionId: current.policyVersion,
      defaultWebuiVersionId
    },
    csrfToken,
    crypto.randomUUID(),
    signal
  );
}

export async function createAdminRefundPolicy(input: CreateAdminRefundPolicyInput, csrfToken: string, signal: AbortSignal): Promise<AdminRefundPolicy> {
  return postJson<AdminRefundPolicy>("/api/v2/admin/catalog/refund-policies", input, csrfToken, crypto.randomUUID(), 10_000, signal);
}

export async function createAdminComputePlan(input: CreateAdminComputePlanInput, csrfToken: string, signal: AbortSignal): Promise<ComputePlanDTO> {
  return postJson<ComputePlanDTO>("/api/v2/admin/catalog/compute-plans", input, csrfToken, crypto.randomUUID(), 10_000, signal);
}

export async function createAdminStoragePlan(input: CreateAdminStoragePlanInput, csrfToken: string, signal: AbortSignal): Promise<StoragePlanDTO> {
  return postJson<StoragePlanDTO>("/api/v2/admin/catalog/storage-plans", input, csrfToken, crypto.randomUUID(), 10_000, signal);
}

export async function createAdminPricePolicy(input: CreateAdminPricePolicyInput, csrfToken: string, signal: AbortSignal): Promise<AdminPricePolicy> {
  return postJson<AdminPricePolicy>(
    "/api/v2/admin/catalog/price-policies",
    {
      ...input,
      renewalPolicy: {
        version: "serverless-ceiling-policy/v1",
        trigger: "manual_or_explicitly_consented_automatic",
        effectiveStart: "previous_paid_through",
        months: 0,
        usesAcceptedPriceSnapshot: true
      },
      planChangePolicyVersion: "workspace-plan-change-v1"
    },
    csrfToken,
    crypto.randomUUID(),
    10_000,
    signal
  );
}

export async function retireAdminComputePlan(planId: string, reason: string, csrfToken: string, signal: AbortSignal): Promise<ComputePlanDTO> {
  return putJson<ComputePlanDTO>(
    `/api/v2/admin/catalog/compute-plans/${encodeURIComponent(planId)}/availability`,
    { availability: "retired", reason },
    csrfToken,
    crypto.randomUUID(),
    signal
  );
}

export async function retireAdminStoragePlan(planId: string, reason: string, csrfToken: string, signal: AbortSignal): Promise<StoragePlanDTO> {
  return putJson<StoragePlanDTO>(
    `/api/v2/admin/catalog/storage-plans/${encodeURIComponent(planId)}/availability`,
    { availability: "retired", reason },
    csrfToken,
    crypto.randomUUID(),
    signal
  );
}

export function formatAdminPolicyPrice(policy: AdminPricePolicy): string {
  if (policy.dailyUSDMicros) {
    return `${formatUsdMicros(policy.dailyUSDMicros)}/天`;
  }
  const total = BigInt(policy.computeMonthlyUSDMicros || "0")
    + BigInt(policy.storageMonthlyUSDMicros || "0")
    + BigInt(policy.productMonthlyUSDMicros || "0");
  return `${formatUsdMicros(total.toString())}/月`;
}
