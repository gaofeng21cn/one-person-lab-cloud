export interface SortableRuntimeVersion {
  id: string;
  name: string;
  versionLabel: string;
  status: string;
  defaultForNewBuilds?: boolean;
  createdAt?: string;
}

const SEMVER_LABEL_RE = /^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:[-+].*)?$/;

function parseVersionTuple(label: string): { epoch: number; major: number; minor: number; patch: number } | null {
  const match = SEMVER_LABEL_RE.exec(label.trim());
  if (!match) return null;
  const major = Number(match[1]);
  const minor = Number(match[2]);
  const patch = Number(match[3]);
  return { epoch: major < 20 ? 1 : 0, major, minor, patch };
}

// Orders Epoch-1 SemVer releases (major < 20) ahead of historical CalVer labels
// (major >= 20), matching services/runtime-control's officialapp.CompareVersionLabels.
export function compareRuntimeVersionLabels(a: string, b: string): number {
  const pa = parseVersionTuple(a);
  const pb = parseVersionTuple(b);
  if (pa && pb) {
    if (pa.epoch !== pb.epoch) return pa.epoch - pb.epoch;
    if (pa.major !== pb.major) return pa.major - pb.major;
    if (pa.minor !== pb.minor) return pa.minor - pb.minor;
    if (pa.patch !== pb.patch) return pa.patch - pb.patch;
    return 0;
  }
  if (pa !== null) return 1;
  if (pb !== null) return -1;
  return a.localeCompare(b);
}

const STATUS_RANK: Record<string, number> = {
  approved: 0,
  deprecated: 1,
  revoked: 2
};

export function sortRuntimeVersions<T extends SortableRuntimeVersion>(versions: readonly T[]): T[] {
  return [...versions].sort((a, b) => {
    const defaultDiff = Number(b.defaultForNewBuilds === true) - Number(a.defaultForNewBuilds === true);
    if (defaultDiff !== 0) return defaultDiff;
    const statusDiff = (STATUS_RANK[a.status] ?? 3) - (STATUS_RANK[b.status] ?? 3);
    if (statusDiff !== 0) return statusDiff;
    const versionDiff = compareRuntimeVersionLabels(b.versionLabel, a.versionLabel);
    if (versionDiff !== 0) return versionDiff;
    const createdA = a.createdAt ? Date.parse(a.createdAt) || 0 : 0;
    const createdB = b.createdAt ? Date.parse(b.createdAt) || 0 : 0;
    if (createdB !== createdA) return createdB - createdA;
    return a.id.localeCompare(b.id);
  });
}

export function formatRuntimeVersionOptionLabel(
  item: { name: string; versionLabel?: string; defaultForNewBuilds?: boolean },
  includeName = false
): string {
  const versionText = item.versionLabel || item.name;
  const base = includeName ? `${item.name} · ${versionText}` : versionText;
  return item.defaultForNewBuilds === true ? `${base}（默认最新）` : base;
}
