import { useId, type ReactNode } from "react";

function SvgIcon({
  children,
  className,
  size = 16,
}: {
  children: ReactNode;
  className?: string;
  size?: number;
}) {
  return (
    <svg
      className={className ? `icon ${className}` : "icon"}
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.55}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {children}
    </svg>
  );
}

export function BrandMark() {
  const uid = useId().replace(/:/g, "");
  const tileGrad = `nf-tile-${uid}`;
  const arcTeal = `nf-teal-${uid}`;
  const arcBlue = `nf-blue-${uid}`;
  const hubGrad = `nf-hub-${uid}`;

  return (
    <svg
      className="brand-mark"
      width={28}
      height={28}
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={tileGrad} x1="8" y1="6" x2="56" y2="58" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#F8FBFF" />
          <stop offset="1" stopColor="#E6EFFB" />
        </linearGradient>
        <linearGradient id={arcTeal} x1="34" y1="12" x2="52" y2="30" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#3EE3C0" />
          <stop offset="1" stopColor="#14B89A" />
        </linearGradient>
        <linearGradient id={arcBlue} x1="14" y1="36" x2="50" y2="52" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#006FFF" />
          <stop offset="1" stopColor="#36B2FF" />
        </linearGradient>
        <linearGradient id={hubGrad} x1="24" y1="26" x2="40" y2="38" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#1F7CFF" />
          <stop offset="1" stopColor="#0055D4" />
        </linearGradient>
      </defs>
      <rect x="3" y="3" width="58" height="58" rx="14" fill={`url(#${tileGrad})`} stroke="#CBD9EC" strokeWidth="1.5" />
      <path d="M13.5 30A18.8 18.8 0 0 1 28 13.6" stroke="#223D7E" strokeWidth="4.6" strokeLinecap="round" />
      <path d="M36 13.6A18.8 18.8 0 0 1 50.5 28.5" stroke={`url(#${arcTeal})`} strokeWidth="4.6" strokeLinecap="round" />
      <path d="M49.6 38.6A18.8 18.8 0 0 1 13.8 36.8" stroke={`url(#${arcBlue})`} strokeWidth="4.6" strokeLinecap="round" />
      <path d="M32 21v6.2M26.5 35.6l-4.2 3M37.5 35.6l4.2 3" stroke="#1DC9A4" strokeWidth="2.4" strokeLinecap="round" />
      <circle cx="32" cy="19.4" r="2.5" fill="#2AD6B2" />
      <circle cx="21" cy="39.6" r="2.5" fill="#2AD6B2" />
      <circle cx="43" cy="39.6" r="2.5" fill="#2AD6B2" />
      <rect x="24.2" y="27.6" width="15.6" height="8.8" rx="4.4" fill={`url(#${hubGrad})`} />
      <path d="M32 29.7v4.6M29.7 32h4.6" stroke="#FFFFFF" strokeWidth="1.9" strokeLinecap="round" />
      <circle cx="49.2" cy="33.4" r="4.8" fill="#FFFFFF" stroke="#F59E0B" strokeWidth="3.2" />
    </svg>
  );
}

export const IconOverview = () => (
  <SvgIcon>
    <rect x="2.2" y="2.2" width="4.8" height="4.8" rx="1" />
    <rect x="9" y="2.2" width="4.8" height="4.8" rx="1" />
    <rect x="2.2" y="9" width="4.8" height="4.8" rx="1" />
    <rect x="9" y="9" width="4.8" height="4.8" rx="1" />
  </SvgIcon>
);

export const IconSites = () => (
  <SvgIcon>
    <rect x="2.2" y="2.8" width="11.6" height="4.2" rx="1" />
    <rect x="2.2" y="9" width="11.6" height="4.2" rx="1" />
    <circle cx="4.8" cy="4.9" r="0.6" fill="currentColor" stroke="none" />
    <circle cx="4.8" cy="11.1" r="0.6" fill="currentColor" stroke="none" />
  </SvgIcon>
);

export const IconSubscriptions = () => (
  <SvgIcon>
    <path d="M2.5 5.2L8 2.3l5.5 2.9v5.6L8 13.7l-5.5-2.9V5.2z" />
    <path d="M2.5 5.2L8 8.1l5.5-2.9M8 8.1v5.6" />
  </SvgIcon>
);

export const IconMobile = () => (
  <SvgIcon>
    <rect x="4.2" y="1.8" width="7.6" height="12.4" rx="1.5" />
    <path d="M7.1 11.8h1.8" />
  </SvgIcon>
);

export const IconPolicy = () => (
  <SvgIcon>
    <path d="M3 4.2h10M3 8h10M3 11.8h10" />
    <circle cx="5.5" cy="4.2" r="1.4" fill="currentColor" stroke="none" />
    <circle cx="10.5" cy="8" r="1.4" fill="currentColor" stroke="none" />
    <circle cx="6.8" cy="11.8" r="1.4" fill="currentColor" stroke="none" />
  </SvgIcon>
);

export const IconSidebar = () => (
  <SvgIcon>
    <rect x="2" y="2.6" width="12" height="10.8" rx="1.4" />
    <path d="M6 2.6v10.8" />
  </SvgIcon>
);

export const IconSliders = () => (
  <SvgIcon>
    <path d="M2.5 4.8h11M2.5 11.2h11" />
    <circle cx="6" cy="4.8" r="1.5" fill="var(--bg-surface)" />
    <circle cx="10.2" cy="11.2" r="1.5" fill="var(--bg-surface)" />
  </SvgIcon>
);

export const IconShield = () => (
  <SvgIcon>
    <path d="M8 1.9l5.2 2v3.9c0 3.2-2.2 5.4-5.2 6.3-3-0.9-5.2-3.1-5.2-6.3V3.9L8 1.9z" />
  </SvgIcon>
);

export const IconSearch = () => (
  <SvgIcon>
    <circle cx="7" cy="7" r="4.5" />
    <path d="M10.5 10.5L13.8 13.8" />
  </SvgIcon>
);

export const IconSun = () => (
  <SvgIcon>
    <circle cx="8" cy="8" r="2.8" />
    <path d="M8 2v1.3M8 12.7V14M2 8h1.3M12.7 8H14M3.8 3.8l.9.9M11.3 11.3l.9.9M12.2 3.8l-.9.9M4.7 11.3l-.9.9" />
  </SvgIcon>
);

export const IconMoon = () => (
  <SvgIcon>
    <path d="M12.8 9.8A5 5 0 016.2 3.2a5.2 5.2 0 106.6 6.6z" />
  </SvgIcon>
);

export const IconMonitor = () => (
  <SvgIcon>
    <rect x="2" y="2.6" width="12" height="8.4" rx="1.2" />
    <path d="M5.5 13.4h5M8 11v2.4" />
  </SvgIcon>
);

export const IconRefresh = ({ spinning }: { spinning?: boolean }) => (
  <SvgIcon className={spinning ? "spin" : undefined}>
    <path d="M13.3 7.5A5.4 5.4 0 004 4.2L2.6 5.6M2.7 2.8v2.8h2.8M2.7 8.5A5.4 5.4 0 0012 11.8l1.4-1.4M13.3 13.2v-2.8h-2.8" />
  </SvgIcon>
);

export const IconSignOut = () => (
  <SvgIcon>
    <path d="M6.2 2.5H3.5a1 1 0 00-1 1v9a1 1 0 001 1h2.7M10.5 11l3-3-3-3M13.5 8H6" />
  </SvgIcon>
);

export const IconPlus = () => (
  <SvgIcon>
    <path d="M8 3.2v9.6M3.2 8h9.6" />
  </SvgIcon>
);

export const IconKey = () => (
  <SvgIcon>
    <circle cx="5.5" cy="9.5" r="2.8" />
    <path d="M7.6 7.5l5.4-5.4M11 4.1l2 2M12.6 2.5l1.5 1.5" />
  </SvgIcon>
);

export const IconTrash = () => (
  <SvgIcon>
    <path d="M3 4.5h10M6 4.5V3h4v1.5M4.5 4.5l.6 8.5a1 1 0 001 .9h3.8a1 1 0 001-.9l.6-8.5" />
  </SvgIcon>
);

export const IconCopy = () => (
  <SvgIcon>
    <rect x="5.5" y="5.5" width="7.8" height="7.8" rx="1.2" />
    <path d="M10.5 5.5V3.7a1 1 0 00-1-1H3.7a1 1 0 00-1 1v5.8a1 1 0 001 1h1.8" />
  </SvgIcon>
);

export const IconCheck = () => (
  <SvgIcon>
    <path d="M3.2 8.4l3 3 6.6-6.8" />
  </SvgIcon>
);

export const IconAlert = () => (
  <SvgIcon>
    <path d="M8 2.4L14 13H2L8 2.4z" />
    <path d="M8 6.4v3.2" />
    <circle cx="8" cy="11.3" r="0.6" fill="currentColor" stroke="none" />
  </SvgIcon>
);

export const IconMenu = () => (
  <SvgIcon>
    <path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11" />
  </SvgIcon>
);

export const IconClose = () => (
  <SvgIcon>
    <path d="M3.8 3.8l8.4 8.4M12.2 3.8l-8.4 8.4" />
  </SvgIcon>
);

export const IconChevronRight = () => (
  <SvgIcon size={14}>
    <path d="M6 3.5L10.5 8 6 12.5" />
  </SvgIcon>
);

export const IconChevronDown = () => (
  <SvgIcon size={13}>
    <path d="M4 6.2L8 10.2l4-4" />
  </SvgIcon>
);

export const IconEdit = () => (
  <SvgIcon>
    <path d="M9.8 3.2l3 3-7.3 7.3H2.5v-3l7.3-7.3z" />
  </SvgIcon>
);

export const IconTable = () => (
  <SvgIcon size={14}>
    <rect x="2.2" y="2.8" width="11.6" height="10.4" rx="1" />
    <path d="M2.2 6.5h11.6M6.5 6.5v6.7" />
  </SvgIcon>
);

export const IconGrid = () => (
  <SvgIcon size={14}>
    <rect x="2.2" y="2.2" width="5" height="5" rx="1" />
    <rect x="8.8" y="2.2" width="5" height="5" rx="1" />
    <rect x="2.2" y="8.8" width="5" height="5" rx="1" />
    <rect x="8.8" y="8.8" width="5" height="5" rx="1" />
  </SvgIcon>
);

export const IconEye = ({ open }: { open: boolean }) => (
  <SvgIcon>
    <path d="M1.8 8s2.4-4 6.2-4 6.2 4 6.2 4-2.4 4-6.2 4-6.2-4-6.2-4z" />
    <circle cx="8" cy="8" r="1.7" />
    {!open && <path d="M2.6 13.4L13.4 2.6" />}
  </SvgIcon>
);

export const IconGlobe = () => (
  <SvgIcon size={14}>
    <circle cx="8" cy="8" r="5.6" />
    <path d="M2.6 8h10.8M8 2.4c1.6 1.5 2.4 3.4 2.4 5.6S9.6 12.1 8 13.6C6.4 12.1 5.6 10.2 5.6 8S6.4 3.9 8 2.4z" />
  </SvgIcon>
);

export const IconPin = ({ pinned }: { pinned?: boolean }) => (
  <SvgIcon size={13} className={pinned ? "pin-icon is-pinned" : "pin-icon"}>
    <path
      d="M9.8 2.6l3.6 3.6-1.3 1.3-1.1-.3-2.5 2.5.4 1.8-1.1 1.1-2.4-2.4-2.7 2.7-.6-.6 2.7-2.7-2.4-2.4 1.1-1.1 1.8.4 2.5-2.5-.3-1.1 1.3-1.3z"
      fill={pinned ? "currentColor" : "none"}
    />
  </SvgIcon>
);

export function ServiceRuleGlyph({
  egressId,
  name,
}: {
  egressId: string;
  name?: string;
}) {
  const id = egressId.toLowerCase();
  if (id === "overseas") {
    return (
      <span className="rule-glyph" aria-hidden="true">
        <IconGlobe />
      </span>
    );
  }
  if (id === "gemini") {
    return (
      <span className="rule-glyph" aria-hidden="true">
        <svg className="icon" width={13} height={13} viewBox="0 0 16 16" fill="currentColor">
          <path d="M8 1.5c.4 3.4 3.1 6.1 6.5 6.5-3.4.4-6.1 3.1-6.5 6.5-.4-3.4-3.1-6.1-6.5-6.5 3.4-.4 6.1-3.1 6.5-6.5z" />
        </svg>
      </span>
    );
  }
  if (id === "openai") {
    return (
      <span className="rule-glyph" aria-hidden="true">
        <svg className="icon" width={13} height={13} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.45">
          <circle cx="8" cy="8" r="2.2" />
          <path d="M8 2.2v2.1M8 11.7v2.1M2.9 5.1l1.8 1.1M11.3 9.8l1.8 1.1M13.1 5.1l-1.8 1.1M4.7 9.8l-1.8 1.1" strokeLinecap="round" />
          <circle cx="8" cy="8" r="5.6" strokeDasharray="3.2 2.2" />
        </svg>
      </span>
    );
  }
  if (id === "claude") {
    return (
      <span className="rule-glyph" aria-hidden="true">
        <svg className="icon" width={13} height={13} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round">
          <path d="M8 2.2v11.6M2.2 8h11.6M3.9 3.9l8.2 8.2M12.1 3.9l-8.2 8.2" />
        </svg>
      </span>
    );
  }
  if (id === "gmail") {
    return (
      <span className="rule-glyph" aria-hidden="true">
        <svg className="icon" width={13} height={13} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
          <rect x="2" y="3.5" width="12" height="9" rx="1.6" />
          <path d="M2.6 4.4L8 8.6l5.4-4.2" />
        </svg>
      </span>
    );
  }
  if (id === "disney" || id === "disney-plus" || id === "netflix" || id === "youtube") {
    return (
      <span className="rule-glyph" aria-hidden="true">
        <svg className="icon" width={13} height={13} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round">
          <rect x="2" y="3" width="12" height="10" rx="1.8" />
          <path d="M6.6 5.7L10.6 8 6.6 10.3V5.7z" fill="currentColor" stroke="none" />
        </svg>
      </span>
    );
  }
  const letter = (name || egressId || "?").trim().slice(0, 1).toUpperCase();
  return (
    <span className="rule-glyph" aria-hidden="true">
      <span className="rule-glyph-monogram">{letter}</span>
    </span>
  );
}
