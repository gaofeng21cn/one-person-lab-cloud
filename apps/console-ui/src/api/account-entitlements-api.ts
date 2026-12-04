import { deleteJson, getJson, postJson } from "./console-api.ts";
import { decodeDto } from "./dtos.ts";

export interface CallerLinkRelayEntitlementDTO {
  available: boolean;
  enabled?: boolean;
  isBootstrapAdmin?: boolean;
  isPlatformAdmin?: boolean;
  updatedAt?: string;
  reasonCode?: string;
}

export interface CallerServiceEntitlementItemDTO {
  serviceId: string;
  displayName?: string;
  description?: string;
  homepageUrl?: string;
  iconKey?: string;
  showInConsole?: boolean;
  allowDcr?: boolean;
  sortOrder?: number;
  admissionMode: string;
  enabled: boolean;
  effectiveEnabled: boolean;
  role: string;
  origin: string;
  limits?: Record<string, unknown>;
  expiresAt?: string;
}

export interface CallerSoftwarePackageItemDTO {
  packageId: string;
  enabled: boolean;
  reason?: string;
  catalogAvailable: boolean;
  displayName?: string;
  summary?: string;
  version?: string;
  sha256?: string;
  sizeBytes?: number;
  filename?: string;
  expiresAt?: string;
  updatedAt?: string;
}

export interface AccountEntitlementsDTO {
  actorId: string;
  hasWorkspaceTenant: boolean;
  linkRelay: CallerLinkRelayEntitlementDTO;
  services: {
    available: boolean;
    reasonCode?: string;
    items: CallerServiceEntitlementItemDTO[];
  };
  softwarePackages: {
    available: boolean;
    reasonCode?: string;
    catalogConfigured: boolean;
    items: CallerSoftwarePackageItemDTO[];
  };
}

export interface AgentCredentialMetadataDTO {
  id: string;
  label: string;
  tenantId?: string;
  audience: string;
  issuedAt: string;
  expiresAt: string;
  revokedAt?: string;
}

export interface IssuedAgentCredentialDTO extends AgentCredentialMetadataDTO {
  credential: string;
}

export async function getAccountEntitlements(signal?: AbortSignal): Promise<AccountEntitlementsDTO> {
  const raw = decodeDto<AccountEntitlementsDTO>(await getJson<unknown>("/api/v2/account/entitlements", { signal }));
  if (!raw || typeof raw.actorId !== "string" || !raw.actorId
    || typeof raw.hasWorkspaceTenant !== "boolean"
    || !raw.linkRelay || typeof raw.linkRelay.available !== "boolean"
    || !raw.services || typeof raw.services.available !== "boolean" || !Array.isArray(raw.services.items)
    || !raw.softwarePackages || typeof raw.softwarePackages.available !== "boolean" || !Array.isArray(raw.softwarePackages.items)) {
    throw new Error("invalid_account_entitlements");
  }
  return raw;
}

export async function listAgentCredentials(signal?: AbortSignal): Promise<{ items: AgentCredentialMetadataDTO[] }> {
  const raw = decodeDto<{ items: AgentCredentialMetadataDTO[] }>(await getJson<unknown>("/api/v2/auth/agent-credentials", { signal }));
  if (!raw || !Array.isArray(raw.items)) {
    throw new Error("invalid_agent_credentials");
  }
  return raw;
}

export async function issueAgentCredential(label: string, csrfToken: string, idempotencyKey: string): Promise<IssuedAgentCredentialDTO> {
  const trimmed = label.trim();
  if (!trimmed) throw new Error("invalid_agent_credential_label");
  const raw = decodeDto<IssuedAgentCredentialDTO>(await postJson<unknown>("/api/v2/auth/agent-credentials", { label: trimmed }, csrfToken, idempotencyKey));
  if (!raw || !raw.id || !raw.credential) {
    throw new Error("invalid_agent_credential_issue");
  }
  return raw;
}

export async function revokeAgentCredential(credentialId: string, csrfToken: string, idempotencyKey: string): Promise<void> {
  await deleteJson<unknown>(`/api/v2/auth/agent-credentials/${encodeURIComponent(credentialId)}`, csrfToken, idempotencyKey);
}
