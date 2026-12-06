import { toAuthSession } from "./auth-api.ts";
import { deleteJson, getJson, postJson, type ApiError } from "./console-api.ts";
import type {
  AuthSession,
  OpenAPIPasskeyCredential,
  OpenAPIPasskeyListResponse,
  OpenAPIPasskeyOptionsResponse,
  OpenAPISession
} from "./dtos.ts";

export interface PasskeyCapabilities {
  supported: boolean;
  secureContext: boolean;
  conditionalGet: boolean;
  platformAuthenticator: boolean;
}

export type PasskeyAuthResult =
  | { status: "session"; session: AuthSession }
  | { status: "cancelled" };

type WebAuthnClientCapabilities = {
  conditionalGet?: boolean;
  passkeyPlatformAuthenticator?: boolean;
  userVerifyingPlatformAuthenticator?: boolean;
};

type PublicKeyCredentialExt = {
  getClientCapabilities?: () => Promise<WebAuthnClientCapabilities>;
  parseRequestOptionsFromJSON?: (options: Record<string, unknown>) => PublicKeyCredentialRequestOptions;
  parseCreationOptionsFromJSON?: (options: Record<string, unknown>) => PublicKeyCredentialCreationOptions;
  signalUnknownCredential?: (options: { rpId: string; credentialId: string }) => Promise<void>;
  signalAllAcceptedCredentials?: (options: {
    rpId: string;
    userId: string;
    allAcceptedCredentialIds: string[];
  }) => Promise<void>;
  isConditionalMediationAvailable?: () => Promise<boolean>;
  isUserVerifyingPlatformAuthenticatorAvailable?: () => Promise<boolean>;
};

type EncodedPublicKeyCredential = Record<string, unknown> & { id?: string };

type PublicKeyCredentialWithToJSON = Credential & {
  toJSON?: () => EncodedPublicKeyCredential;
};

let polyfillPromise: Promise<void> | null = null;

async function ensurePasskeyPolyfills(): Promise<void> {
  if (typeof window === "undefined" || typeof PublicKeyCredential === "undefined") return;
  if (!polyfillPromise) {
    polyfillPromise = import("webauthn-polyfills").then(() => undefined).catch(() => undefined);
  }
  await polyfillPromise;
}

function publicKeyCredentialConstructor(): PublicKeyCredentialExt | null {
  if (typeof PublicKeyCredential === "undefined") return null;
  return PublicKeyCredential as unknown as PublicKeyCredentialExt;
}

function isApiStatus(error: unknown, expected: number): boolean {
  return Boolean(error && typeof error === "object" && (error as ApiError).status === expected);
}

function parseServerRpId(options: OpenAPIPasskeyOptionsResponse, parsed?: { rpId?: string; rp?: { id?: string } }): string {
  const fromParsed = parsed?.rpId || parsed?.rp?.id || "";
  if (fromParsed) return fromParsed;
  const fromPublicKey = (options.publicKey as { rpId?: unknown; rp?: { id?: unknown } } | undefined)?.rpId
    || (options.publicKey as { rp?: { id?: unknown } } | undefined)?.rp?.id;
  if (typeof fromPublicKey === "string" && fromPublicKey) return fromPublicKey;
  return options.rpId || "";
}

async function notifyUnknownCredential(rpId: string, credentialId?: string): Promise<void> {
  const pkc = publicKeyCredentialConstructor();
  if (!rpId || !credentialId || typeof pkc?.signalUnknownCredential !== "function") return;
  try {
    await pkc.signalUnknownCredential({ rpId, credentialId });
  } catch {
    // WebAuthn Signal API synchronization is best-effort only.
  }
}

export async function getPasskeyCapabilities(): Promise<PasskeyCapabilities> {
  if (typeof window === "undefined") {
    return { supported: false, secureContext: false, conditionalGet: false, platformAuthenticator: false };
  }
  const secureContext = Boolean(window.isSecureContext);
  if (!secureContext || typeof navigator === "undefined" || !navigator.credentials || typeof PublicKeyCredential === "undefined") {
    return { supported: false, secureContext, conditionalGet: false, platformAuthenticator: false };
  }
  await ensurePasskeyPolyfills();
  const pkc = publicKeyCredentialConstructor();
  if (!pkc) {
    return { supported: false, secureContext, conditionalGet: false, platformAuthenticator: false };
  }
  if (typeof pkc.getClientCapabilities === "function") {
    try {
      const caps = await pkc.getClientCapabilities();
      return {
        supported: true,
        secureContext,
        conditionalGet: Boolean(caps?.conditionalGet),
        platformAuthenticator: Boolean(caps?.passkeyPlatformAuthenticator ?? caps?.userVerifyingPlatformAuthenticator)
      };
    } catch {
      // Fall through to older feature checks when getClientCapabilities throws.
    }
  }
  const [conditionalGet, platformAuthenticator] = await Promise.all([
    typeof pkc.isConditionalMediationAvailable === "function"
      ? pkc.isConditionalMediationAvailable().catch(() => false)
      : Promise.resolve(false),
    typeof pkc.isUserVerifyingPlatformAuthenticatorAvailable === "function"
      ? pkc.isUserVerifyingPlatformAuthenticatorAvailable().catch(() => false)
      : Promise.resolve(false)
  ]);
  return { supported: true, secureContext, conditionalGet, platformAuthenticator };
}

export function listPasskeys(signal?: AbortSignal): Promise<OpenAPIPasskeyListResponse> {
  return getJson<OpenAPIPasskeyListResponse>("/api/v2/auth/passkeys", { signal });
}

export async function authenticateWithPasskey({
  conditional = false,
  rememberMe = true,
  signal
}: {
  conditional?: boolean;
  rememberMe?: boolean;
  signal?: AbortSignal;
} = {}): Promise<PasskeyAuthResult> {
  const caps = await getPasskeyCapabilities();
  if (!caps.supported) {
    if (conditional) return { status: "cancelled" };
    throw new Error("当前浏览器环境不支持通行密钥（需要 HTTPS 且支持 WebAuthn）。");
  }
  if (conditional && !caps.conditionalGet) {
    return { status: "cancelled" };
  }

  const pkc = publicKeyCredentialConstructor();
  if (!pkc || typeof pkc.parseRequestOptionsFromJSON !== "function") {
    if (conditional) return { status: "cancelled" };
    throw new Error("当前浏览器不支持标准 WebAuthn JSON 凭证解析。");
  }

  const options = await postJson<OpenAPIPasskeyOptionsResponse>(
    "/api/v2/auth/passkeys/login/options",
    {},
    "",
    "",
    10_000,
    signal
  );
  const publicKey = pkc.parseRequestOptionsFromJSON(options.publicKey);
  const rpId = parseServerRpId(options, publicKey);

  let credential: Credential | null;
  try {
    credential = await navigator.credentials.get({
      publicKey,
      signal,
      ...(conditional ? { mediation: "conditional" } : {})
    });
  } catch (error) {
    if (error instanceof DOMException && (error.name === "NotAllowedError" || error.name === "AbortError")) {
      return { status: "cancelled" };
    }
    throw error;
  }
  if (!credential) return { status: "cancelled" };

  const withJson = credential as PublicKeyCredentialWithToJSON;
  const encoded = typeof withJson.toJSON === "function" ? withJson.toJSON() : null;
  if (!encoded) {
    throw new Error("浏览器未能序列化通行密钥签名结果。");
  }

  try {
    const session = await postJson<OpenAPISession>(
      "/api/v2/auth/passkeys/login/verify",
      { credential: encoded, rememberMe },
      "",
      "",
      10_000,
      signal
    );
    return { status: "session", session: toAuthSession(session) };
  } catch (error) {
    if (isApiStatus(error, 404)) {
      await notifyUnknownCredential(rpId, typeof encoded.id === "string" ? encoded.id : undefined);
      throw new Error("该通行密钥已不存在或已被移除，请改用邮箱密码登录后重新添加。");
    }
    if (isApiStatus(error, 401)) {
      throw new Error("通行密钥验证未通过或挑战已过期，请重试或改用邮箱密码登录。");
    }
    if (isApiStatus(error, 503)) {
      throw new Error("当前实例暂未启用通行密钥或身份服务暂不可用。");
    }
    throw error;
  }
}

export async function registerPasskey(
  csrfToken: string,
  label?: string
): Promise<OpenAPIPasskeyCredential | null> {
  const caps = await getPasskeyCapabilities();
  if (!caps.supported) {
    throw new Error("当前浏览器不支持或未处于 HTTPS 环境，无法创建通行密钥。");
  }
  const pkc = publicKeyCredentialConstructor();
  if (!pkc || typeof pkc.parseCreationOptionsFromJSON !== "function") {
    throw new Error("当前浏览器不支持标准 WebAuthn 通行密钥注册。");
  }

  const trimmedLabel = label?.trim() || "";
  const options = await postJson<OpenAPIPasskeyOptionsResponse>(
    "/api/v2/auth/passkeys/register/options",
    trimmedLabel ? { label: trimmedLabel } : {},
    csrfToken
  );
  const publicKey = pkc.parseCreationOptionsFromJSON(options.publicKey);
  const rpId = parseServerRpId(options, publicKey);

  let credential: Credential | null;
  try {
    credential = await navigator.credentials.create({ publicKey });
  } catch (error) {
    if (error instanceof DOMException) {
      if (error.name === "InvalidStateError") {
        throw new Error("当前设备或钥匙串中已为该账号创建过相同的通行密钥。");
      }
      if (error.name === "SecurityError") {
        throw new Error("当前域名或安全上下文与站点配置不一致，请确认使用 HTTPS 访问。");
      }
      if (error.name === "NotAllowedError" || error.name === "AbortError") {
        return null;
      }
    }
    throw error;
  }
  if (!credential) return null;

  const withJson = credential as PublicKeyCredentialWithToJSON;
  const encoded = typeof withJson.toJSON === "function" ? withJson.toJSON() : null;
  if (!encoded) {
    throw new Error("浏览器未能序列化新创建的通行密钥凭证。");
  }

  try {
    return await postJson<OpenAPIPasskeyCredential>(
      "/api/v2/auth/passkeys/register/verify",
      {
        credential: encoded,
        ...(trimmedLabel ? { label: trimmedLabel } : {})
      },
      csrfToken
    );
  } catch (error) {
    await notifyUnknownCredential(rpId, typeof encoded.id === "string" ? encoded.id : undefined);
    throw error;
  }
}

export async function deletePasskey(
  passkeyId: string,
  csrfToken: string,
  syncContext?: {
    rpId?: string;
    userHandle?: string;
    remainingCredentialIds?: string[];
  }
): Promise<void> {
  await deleteJson<void>(`/api/v2/auth/passkeys/${encodeURIComponent(passkeyId)}`, csrfToken);
  await ensurePasskeyPolyfills();
  const pkc = publicKeyCredentialConstructor();
  if (
    syncContext?.rpId &&
    syncContext?.userHandle &&
    typeof pkc?.signalAllAcceptedCredentials === "function"
  ) {
    try {
      await pkc.signalAllAcceptedCredentials({
        rpId: syncContext.rpId,
        userId: syncContext.userHandle,
        allAcceptedCredentialIds: syncContext.remainingCredentialIds ?? []
      });
    } catch {
      // Best-effort Signal API synchronization only.
    }
  }
}
