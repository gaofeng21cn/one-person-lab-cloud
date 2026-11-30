import {
  isQualifiedTencentTkeServerlessReceipt,
  type QualificationTier,
  type TencentTkeServerlessQualificationReceipt,
} from "./workspace-qualification-tencent-tke-serverless.ts";

export type PrepaidRetirementObligations = {
  // The owner supplies complete active-obligation counts from provider and
  // subscription readback. null represents missing or incomplete inventory.
  activePrepaidCvmNodePools: number | null;
  activePrepaidCbsObligations: number | null;
  qualificationReceipt?: TencentTkeServerlessQualificationReceipt | null;
  requiredQualificationTiers?: readonly QualificationTier[];
};

export type PrepaidRetirementBlocker =
  | "prepaid_cvm_node_pool_census_unknown"
  | "active_prepaid_cvm_node_pools"
  | "prepaid_cbs_census_unknown"
  | "active_prepaid_cbs_obligations"
  | "serverless_qualification_missing_or_unqualified";

export function evaluatePrepaidRetirementReadiness(obligations: PrepaidRetirementObligations) {
  const blockingReasons: PrepaidRetirementBlocker[] = [];
  const pools = obligations?.activePrepaidCvmNodePools;
  const disks = obligations?.activePrepaidCbsObligations;
  if (typeof pools !== "number" || !Number.isSafeInteger(pools) || pools < 0) {
    blockingReasons.push("prepaid_cvm_node_pool_census_unknown");
  } else if (pools > 0) {
    blockingReasons.push("active_prepaid_cvm_node_pools");
  }
  if (typeof disks !== "number" || !Number.isSafeInteger(disks) || disks < 0) {
    blockingReasons.push("prepaid_cbs_census_unknown");
  } else if (disks > 0) {
    blockingReasons.push("active_prepaid_cbs_obligations");
  }
  const requiredTiers = obligations?.requiredQualificationTiers ?? ["air-2c4g-30g", "pro-8c16g-100g"];
  if (!isQualifiedTencentTkeServerlessReceipt(obligations?.qualificationReceipt, requiredTiers)) {
    blockingReasons.push("serverless_qualification_missing_or_unqualified");
  }
  return { ready: blockingReasons.length === 0, blockingReasons };
}
