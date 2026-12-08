export function parseSemverTuple(raw: unknown): [number, number, number] | null {
  if (typeof raw !== "string" || !raw) return null;
  const cleaned = raw.trim().replace(/^v/, "").split(/[-+]/, 1)[0] ?? "";
  const parts = cleaned.split(".");
  if (parts.length !== 3) return null;
  const nums = parts.map((p) => Number(p));
  if (nums.some((n) => !Number.isInteger(n) || n < 0)) return null;
  return [nums[0]!, nums[1]!, nums[2]!];
}

export function isNewerSoftwareVersion(
  current: unknown,
  candidate: unknown,
): boolean {
  const cand = parseSemverTuple(candidate);
  if (!cand) return false;
  const cur = parseSemverTuple(current);
  if (!cur) return true;
  for (let i = 0; i < 3; i += 1) {
    if (cand[i]! > cur[i]!) return true;
    if (cand[i]! < cur[i]!) return false;
  }
  return false;
}

export function hasSoftwareUpdate(
  current?: string,
  available?: string,
): boolean {
  const cur = parseSemverTuple(current);
  const avail = parseSemverTuple(available);
  if (!cur || !avail) return false;
  for (let i = 0; i < 3; i += 1) {
    if (avail[i]! > cur[i]!) return true;
    if (avail[i]! < cur[i]!) return false;
  }
  return false;
}
