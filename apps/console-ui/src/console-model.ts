import type { ConsoleNavigationId, CustomerConsoleRoute } from "./app/console-router.ts";

type ConsoleMenuItem = {
  id: ConsoleNavigationId;
  label: string;
  mobileLabel?: string;
  path: string;
  icon: string;
};

export type ConsoleNavigationItem = ConsoleMenuItem;

type CustomerApiRouteKind = Extract<CustomerConsoleRoute, { navigationId: "customer.api" }>["kind"];
type ApiMenuItem = {
  kind: CustomerApiRouteKind;
  label: string;
  path: string;
};

export const customerMenu = Object.freeze([
  { id: "customer.overview", label: "概览", path: "/console/overview", icon: "LayoutDashboard" },
  { id: "customer.agents", label: "智能体", path: "/console/agents", icon: "Bot" },
  { id: "customer.workspaces", label: "工作空间", path: "/console/workspaces", icon: "Database" },
  { id: "customer.api", label: "OPL Gateway", mobileLabel: "Gateway", path: "/console/api", icon: "Server" },
  { id: "customer.billing", label: "费用", path: "/console/billing", icon: "ReceiptText" }
] as const satisfies readonly ConsoleMenuItem[]);

export const apiMenu = Object.freeze([
  { kind: "customer.api.overview", label: "概览与接入", path: "/console/api" },
  { kind: "customer.api.keys", label: "API 密钥", path: "/console/api/keys" },
  { kind: "customer.api.usage", label: "调用明细", path: "/console/api/usage" }
] as const satisfies readonly ApiMenuItem[]);

export const adminMenu = Object.freeze([
  { id: "admin.overview", label: "运维概览", path: "/admin/overview", icon: "ShieldCheck" },
  { id: "admin.accounts", label: "用户与权限", mobileLabel: "用户", path: "/admin/accounts", icon: "UsersRound" },
  { id: "admin.resources", label: "资源状态", path: "/admin/resources", icon: "HardDrive" },
  { id: "admin.receipts", label: "流水与回执", mobileLabel: "流水", path: "/admin/receipts", icon: "ReceiptText" },
  { id: "admin.system", label: "系统状态", path: "/admin/system", icon: "Activity" }
] as const satisfies readonly ConsoleMenuItem[]);

export function parseUsdMicros(value: unknown): bigint | null {
  if (typeof value === "bigint") return value;
  if (typeof value === "string" && /^-?(0|[1-9][0-9]*)$/.test(value)) {
    return BigInt(value);
  }
  if (typeof value === "number" && Number.isSafeInteger(value)) {
    return BigInt(value);
  }
  return null;
}

export function formatUsdMicros(value: unknown): string {
  const micros = parseUsdMicros(value);
  if (micros === null) return "-";
  const negative = micros < 0n;
  const absolute = negative ? -micros : micros;
  const roundedCents = (absolute + 5_000n) / 10_000n;
  const dollars = new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 }).format(roundedCents / 100n);
  const cents = String(roundedCents % 100n).padStart(2, "0");
  return `${negative ? "-" : ""}$${dollars}.${cents}`;
}

export function formatCount(value: unknown): string {
  return typeof value === "number" && Number.isSafeInteger(value)
    ? new Intl.NumberFormat("zh-CN").format(value)
    : "-";
}

export function hasSufficientWorkspaceLaunchBalance(balanceUsdMicros: string, quoteUsdMicros: number): boolean {
  return /^\d+$/.test(balanceUsdMicros)
    && Number.isSafeInteger(quoteUsdMicros)
    && quoteUsdMicros >= 0
    && BigInt(balanceUsdMicros) >= BigInt(quoteUsdMicros);
}

export function formatDate(value: unknown, includeTime = false): string {
  if (!value) return "-";
  const date = new Date(String(value));
  if (Number.isNaN(date.getTime())) return "-";
  return new Intl.DateTimeFormat("zh-CN", includeTime
    ? { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }
    : { year: "numeric", month: "2-digit", day: "2-digit" }).format(date);
}

export function isoToLocalDateTimeInput(iso?: string): string {
  const raw = iso?.trim();
  if (!raw) return "";
  const date = new Date(raw);
  if (Number.isNaN(date.getTime())) return raw.slice(0, 16);
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function localDateTimeInputToIso(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return "";
  const localMatch = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(trimmed);
  if (localMatch) {
    const [, year, month, day, hour, minute, second = "0"] = localMatch;
    return new Date(Number(year), Number(month) - 1, Number(day), Number(hour), Number(minute), Number(second)).toISOString();
  }
  const date = new Date(trimmed);
  return Number.isNaN(date.getTime()) ? trimmed : date.toISOString();
}

export function safeSameOriginReturnTo(raw: string | null | undefined, origin: string): string {
  if (!raw || typeof raw !== "string" || !origin) return "";
  if (!raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return "";
  if (/[\u0000-\u001f\u007f]/.test(raw)) return "";
  try {
    const parsed = new URL(raw, origin);
    if (parsed.origin !== origin || !parsed.pathname.startsWith("/") || parsed.pathname.startsWith("//")) {
      return "";
    }
    return `${parsed.pathname}${parsed.search}${parsed.hash}`;
  } catch {
    return "";
  }
}
