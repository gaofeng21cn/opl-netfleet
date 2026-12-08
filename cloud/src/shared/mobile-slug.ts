export function formatMobileProfileTitle(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return "OPL NetFleet";
  if (/netfleet/i.test(trimmed)) return trimmed;
  return `NetFleet · ${trimmed}`;
}

export function formatMobileProfileSlug(id: string): string {
  const clean = id
    .trim()
    .replace(/[^A-Za-z0-9_-]+/g, "-")
    .replace(/^-+|-+$/g, "");
  if (!clean) return "OPL-NetFleet";
  if (/^(?:opl-)?netfleet(?:[-_]|$)/i.test(clean)) {
    return clean
      .replace(/^opl[-_]netfleet/i, "OPL-NetFleet")
      .replace(/^netfleet/i, "NetFleet");
  }
  const stripped = clean.replace(/[-_]mobile$/i, "");
  return stripped ? `NetFleet-${stripped}` : "NetFleet-Mobile";
}
