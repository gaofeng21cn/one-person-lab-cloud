// The Console launches a Workspace from a quote. The Resource Catalog prices the
// quote, the Workspace owner accepts it, and the owner publishes the operation.
// The package-based launch the retired Control Plane offered has no owner
// equivalent: the native create command takes a quote snapshot, never a
// self-reported package. Its model is gone with the Control Plane.

export type AgentLaunchStep = "configure" | "quote" | "operation";

export interface AgentLaunchReadiness {
  sourceReady: boolean;
  hasName: boolean;
  hasCapabilityVersion: boolean;
  hasComputePlan: boolean;
  hasStoragePlan: boolean;
  modelSelectionsReady: boolean;
  walletReadbackReady: boolean;
  walletSufficient: boolean;
  quoteReady: boolean;
  quoteCurrent: boolean;
}

export function canCreateAgentQuote(readiness: AgentLaunchReadiness): boolean {
  return readiness.sourceReady && readiness.hasName && readiness.hasCapabilityVersion
    && readiness.hasComputePlan && readiness.hasStoragePlan && readiness.modelSelectionsReady
    && readiness.walletReadbackReady;
}

export function canCreateAgentWorkspace(readiness: AgentLaunchReadiness, confirmed: boolean): boolean {
  return canCreateAgentQuote(readiness) && readiness.walletSufficient && readiness.quoteReady && readiness.quoteCurrent && confirmed;
}

// A loaded CapabilityVersion list is deliberately not part of the launch
// decision. An empty array is truthy in JS and once read as "this account
// belongs to the Agent/BFF flow", which handed a Workspace identity a page
// built entirely on /api/v2. It is also the wrong signal the other way: the
// default OPL App opens from an approved Runtime Release and carries no
// CapabilityVersion at all. Owner reads stay reported where the customer
// already reads them — the Agent page's loading, error and empty states.
export interface AgentLaunchSurfaceProbe {
  readonly agentCapabilityVersions?: unknown;
  readonly reviewAgentLaunch?: unknown;
}

export function isAgentLaunchSurface(probe: AgentLaunchSurfaceProbe): boolean {
  return typeof probe.reviewAgentLaunch === "function";
}

export function operationPollDelayMs(pollAfterSeconds: number | undefined): number {
  if (!Number.isInteger(pollAfterSeconds) || pollAfterSeconds === undefined || pollAfterSeconds < 1 || pollAfterSeconds > 300) {
    throw new Error("invalid_operation_poll_after_seconds");
  }
  return pollAfterSeconds * 1000;
}
