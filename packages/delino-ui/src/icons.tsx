// SPDX-License-Identifier: Apache-2.0
import type { SVGProps } from "react";

export type IconProps = Omit<
  SVGProps<SVGSVGElement>,
  "children" | "viewBox" | "width" | "height"
> & {
  /** Rendered width and height in pixels. Defaults to `18`. */
  size?: number;
};

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

function StrokeIcon({
  size = 18,
  className,
  strokeWidth = 1.7,
  children,
  ...props
}: IconProps & { children: React.ReactNode }) {
  return (
    <svg
      viewBox="0 0 20 20"
      width={size}
      height={size}
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={joinClassName("dui-icon", className)}
      {...props}
    >
      {children}
    </svg>
  );
}

/** Monochrome line icon: home / dashboard. */
export function HomeIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M3 9.5 10 3l7 6.5" />
      <path d="M5 8.5V17h10V8.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: credit card / billing. */
export function BillingIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="2.5" y="4.5" width="15" height="11" rx="2" />
      <path d="M2.5 8.5h15M6 12h3" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: 2x2 overview grid. */
export function OverviewIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="3" y="3" width="6" height="6" rx="1.2" />
      <rect x="11" y="3" width="6" height="6" rx="1.2" />
      <rect x="3" y="11" width="6" height="6" rx="1.2" />
      <rect x="11" y="11" width="6" height="6" rx="1.2" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: usage / bar chart. */
export function UsageIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M4 15.5V9.5M10 15.5V4.5M16 15.5V12" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: organization hierarchy. */
export function OrganizationsIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="7" y="3" width="6" height="4" rx="1" />
      <rect x="2.5" y="13" width="5" height="4" rx="1" />
      <rect x="12.5" y="13" width="5" height="4" rx="1" />
      <path d="M10 7v3M5 13v-2a1 1 0 0 1 1-1h8a1 1 0 0 1 1 1v2" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: personal organization / single user. */
export function OrgPersonalIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <circle cx="10" cy="7" r="3" />
      <path d="M4.5 16.5c0-2.7 2.5-4.5 5.5-4.5s5.5 1.8 5.5 4.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: team organization / building. */
export function OrgTeamIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="3" y="3.5" width="14" height="13" rx="2" />
      <path d="M7 8h1.2M11.8 8H13M7 11.5h1.2M11.8 11.5H13M8.8 16.5V14h2.4v2.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: members / people group. */
export function MembersIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <circle cx="7.5" cy="7" r="2.75" />
      <path d="M2.5 16c0-2.5 2.2-4 5-4s5 1.5 5 4" />
      <circle cx="14" cy="7.5" r="2" />
      <path d="M14 11.8c1.9.2 3.5 1.4 3.5 3.7" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: receipt / invoices. */
export function InvoicesIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M5 3h10v14l-2.5-1.5L10 17l-2.5-1.5L5 17V3z" />
      <path d="M7.5 7.5h5M7.5 11h5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: user profile. */
export function ProfileIcon(props: IconProps) {
  return <OrgPersonalIcon {...props} />;
}

/** Monochrome line icon: shield with check / security & permissions. */
export function SecurityIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M10 2.5 16 5v4.5c0 3.7-2.5 6.8-6 8-3.5-1.2-6-4.3-6-8V5l6-2.5z" />
      <path d="m7.5 10 1.8 1.8 3.4-3.6" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: shield with exclamation / alert. */
export function ShieldAlertIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M10 2.5 16 5v4.5c0 3.7-2.5 6.8-6 8-3.5-1.2-6-4.3-6-8V5l6-2.5z" />
      <path d="M10 7.2v3.6M10 13.5h.01" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: monitor / browser sessions. */
export function SessionsIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="3" y="4" width="14" height="9.5" rx="1.5" />
      <path d="M2 16h16" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: chain link / connections & integrations. */
export function ConnectionsIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M8.5 11.5 11.5 8.5" />
      <path d="M7.5 8.5 6 10a2.8 2.8 0 0 0 4 4l1.5-1.5" />
      <path d="M12.5 11.5 14 10a2.8 2.8 0 0 0-4-4L8.5 7.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: sliders / preferences. */
export function PreferencesIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M3 6h14M3 10h14M3 14h14" />
      <circle cx="7" cy="6" r="1.5" fill="currentColor" />
      <circle cx="13" cy="10" r="1.5" fill="currentColor" />
      <circle cx="8" cy="14" r="1.5" fill="currentColor" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: warning triangle / danger zone. */
export function DangerIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M10 3.2 17 16H3L10 3.2z" />
      <path d="M10 8v3.5M10 14h.01" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: gear / settings. */
export function SettingsIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <circle cx="10" cy="10" r="2.5" />
      <path d="M10 3.2v1.6M10 15.2v1.6M3.2 10h1.6M15.2 10h1.6M5.2 5.2l1.1 1.1M13.7 13.7l1.1 1.1M14.8 5.2l-1.1 1.1M6.3 13.7l-1.1 1.1" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: 3D cube / sandboxes & environments. */
export function SandboxesIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M10 2.5 16.5 6v8L10 17.5 3.5 14V6L10 2.5z" />
      <path d="M10 10v7.5M10 10 16.5 6M10 10 3.5 6" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: camera / snapshots. */
export function SnapshotsIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="3" y="4.5" width="14" height="11" rx="2" />
      <circle cx="10" cy="10" r="2.75" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: stacked server rack / devices & compute. */
export function DevicesIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="3" y="3.5" width="14" height="5" rx="1.2" />
      <rect x="3" y="11.5" width="14" height="5" rx="1.2" />
      <circle cx="6.2" cy="6" r="0.8" fill="currentColor" stroke="none" />
      <circle cx="6.2" cy="14" r="0.8" fill="currentColor" stroke="none" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: key / tokens & API keys. */
export function KeyIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M11.5 8.5 16.5 3.5M14 6l2 2M12.5 7.5l1.5 1.5" />
      <circle cx="7" cy="13" r="3.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: angle brackets / code & API keys. */
export function CodeIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="m7 6-3.5 4L7 14M13 6l3.5 4L13 14M10.8 4.5 9.2 15.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: command prompt / terminal & sessions. */
export function TerminalIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="3" y="4" width="14" height="12" rx="2.5" />
      <path d="m6.5 8.5 2.5 2-2.5 2M10.5 12.5h3" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: graph nodes / workflows. */
export function WorkflowsIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <circle cx="5" cy="5.5" r="2" />
      <circle cx="15" cy="5.5" r="2" />
      <circle cx="10" cy="14.5" r="2" />
      <path d="M7 5.5h6M6.2 7.2 8.8 12.8M13.8 7.2l-2.6 5.6" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: inbox tray. */
export function InboxIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M3.5 11.5 5 4.5h10l1.5 7v4a1.5 1.5 0 0 1-1.5 1.5H5a1.5 1.5 0 0 1-1.5-1.5v-4Z" />
      <path d="M3.5 11.5h4l1 2h3l1-2h4" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: chat bubble. */
export function ChatIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3h7A2.5 2.5 0 0 1 16 5.5v5A2.5 2.5 0 0 1 13.5 13H9l-3.5 3v-3A2.5 2.5 0 0 1 4 10.5v-5z" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: pulse / requests & activity. */
export function ActivityIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M3 10.5h3l2-5 3 9 2-4h4" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: document list / audit & profiles. */
export function AuditIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="4" y="3" width="12" height="14" rx="2" />
      <path d="M7 7.5h6M7 10.5h6M7 13.5h4" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: downward chevron. */
export function ChevronDownIcon(props: IconProps) {
  return (
    <StrokeIcon size={14} {...props}>
      <path d="m5 7.5 5 5 5-5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: forward chevron. */
export function ChevronRightIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="m7.5 4.5 5.5 5.5-5.5 5.5" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: external link arrow. */
export function ExternalLinkIcon(props: IconProps) {
  return (
    <StrokeIcon size={14} {...props}>
      <path d="M6 14 14 6M8 6h6v6" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: plus sign. */
export function PlusIcon(props: IconProps) {
  return (
    <StrokeIcon size={16} {...props}>
      <path d="M10 4v12M4 10h12" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: padlock. */
export function LockIcon(props: IconProps) {
  return (
    <StrokeIcon size={14} {...props}>
      <rect x="4" y="9" width="12" height="8" rx="2" />
      <path d="M6.8 9V6.8a3.2 3.2 0 1 1 6.4 0V9" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: envelope / email. */
export function MailIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <rect x="2.5" y="4.5" width="15" height="11" rx="2.2" />
      <path d="m4 6.5 6 4.2 6-4.2" />
    </StrokeIcon>
  );
}

/** Monochrome icon: horizontal overflow dots. */
export function MoreHorizontalIcon({
  size = 18,
  className,
  ...props
}: IconProps) {
  return (
    <svg
      viewBox="0 0 20 20"
      width={size}
      height={size}
      fill="currentColor"
      aria-hidden="true"
      className={joinClassName("dui-icon", className)}
      {...props}
    >
      <circle cx="5" cy="10" r="1.5" />
      <circle cx="10" cy="10" r="1.5" />
      <circle cx="15" cy="10" r="1.5" />
    </svg>
  );
}

/** Monochrome line icon: magnifying glass / search. */
export function SearchIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <circle cx="9" cy="9" r="5.5" />
      <path d="m13.2 13.2 3.8 3.8" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: refresh arrows. */
export function RefreshIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <path d="M16.5 10a6.5 6.5 0 1 1-1.9-4.6L16.5 7M16.5 3.5V7H13" />
    </StrokeIcon>
  );
}

/** Monochrome line icon: clock / duration & history. */
export function ClockIcon(props: IconProps) {
  return (
    <StrokeIcon {...props}>
      <circle cx="10" cy="10" r="6.8" />
      <path d="M10 6.5V10l2.5 1.8" />
    </StrokeIcon>
  );
}
