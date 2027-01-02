// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import type { Client } from "@connectrpc/connect";
import {
  OrganizationInvitationSchema,
  OrganizationKind,
  OrganizationRole,
  type OrganizationService,
  ProductRole,
  type Organization,
  type OrganizationInvitation,
  type OrganizationMember,
} from "@delino/accounts-protos/v1/organization_pb";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  useMutationState,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Avatar, AvatarSize } from "delino-ui/avatar";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { DataTableRegion } from "delino-ui/data-table";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { Skeleton } from "delino-ui/skeleton";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { access, organizationPath, products } from "./catalog.ts";
import {
  QueuedChangeCancelled,
  UnchangedDirectory,
  useDirectoryMutation,
} from "./changes.ts";
import { useI18n, useLatestTranslate } from "./i18n.ts";
import {
  ACCOUNTS_BILLING_URL,
  ExternalArrowIcon,
  formatDateTime,
  LockIcon,
  orgRoleKey,
  userInitials,
} from "./Shell.tsx";
import {
  checkInvitationEmail,
  trimInvitationEmail,
} from "./shared/invitation-email.ts";
import {
  MAX_ORGANIZATION_NAME_CODE_POINTS,
  OrganizationNameError,
  organizationNameError,
  trimOrganizationName,
} from "./shared/organization-name.ts";
import { useExpiryClock } from "./shared/use-expiry-clock.ts";
import { matchesMedia, useMediaQuery } from "./shared/use-media-query.ts";

enum ConfirmKind {
  Transfer = "transfer",
  Remove = "remove",
  Leave = "leave",
  Delete = "delete",
}

type PendingConfirmation =
  | { kind: ConfirmKind.Transfer; member: OrganizationMember }
  | { kind: ConfirmKind.Remove; member: OrganizationMember }
  | { kind: ConfirmKind.Leave; member: OrganizationMember }
  | { kind: ConfirmKind.Delete };

enum SettingsChangeKind {
  Invite = "invite",
  Rename = "rename",
  RevokeInvitation = "revokeInvitation",
  MemberRole = "memberRole",
  ProductAccess = "productAccess",
  Confirmation = "confirmation",
}

type SettingsChange =
  | {
      kind: SettingsChangeKind.RevokeInvitation;
      revokeInvitationId: string;
    }
  | {
      kind:
        | SettingsChangeKind.Invite
        | SettingsChangeKind.Rename
        | SettingsChangeKind.MemberRole
        | SettingsChangeKind.ProductAccess
        | SettingsChangeKind.Confirmation;
      run: () => Promise<unknown>;
    };

// The submitted invitation address that the field still shows, and the reason
// the form rejected it. The message stays until the address changes, including
// across a retry of the same address.
type InviteEmailFailure = {
  value: string;
  reason: "required" | "invalid" | "alreadyMember";
};

function revokeInvitationId(variables: unknown) {
  const action = variables as SettingsChange | undefined;
  if (action?.kind !== SettingsChangeKind.RevokeInvitation) return undefined;
  return action.revokeInvitationId;
}

// Whether the action that a pending confirmation offers is still available
// from the current roster and the viewer's current membership. The roster and
// the membership refresh while a confirmation is open, and another client can
// remove the target or change the viewer's role in between.
function confirmationAvailable(
  confirmation: PendingConfirmation,
  roster: OrganizationMember[],
  membership: OrganizationMember,
  isTeam: boolean,
) {
  const isOwner = membership.role === OrganizationRole.OWNER;
  const isAdmin = membership.role === OrganizationRole.ADMIN;
  if (confirmation.kind === ConfirmKind.Delete) return isOwner && isTeam;
  const target = roster.find(
    (item) => item.membershipId === confirmation.member.membershipId,
  );
  if (!target || target.role === OrganizationRole.OWNER) return false;
  if (confirmation.kind === ConfirmKind.Transfer) return isOwner;
  const isSelf = target.membershipId === membership.membershipId;
  if (confirmation.kind === ConfirmKind.Leave) return isSelf && isTeam;
  return (
    isTeam &&
    !isSelf &&
    (isOwner || (isAdmin && target.role === OrganizationRole.MEMBER))
  );
}

enum ClipboardStatus {
  Copied = "copied",
  Failed = "failed",
}

// Whether the element is an active focus target. A dialog that has closed
// removes data-open from its content, but a browser or test DOM can report
// its closing button as active until focus moves out.
function holdsFocus(element: Element | null): boolean {
  if (element === null || element === document.body || !element.isConnected) {
    return false;
  }
  const popup = element.closest('[role="dialog"], [role="alertdialog"]');
  return popup === null || popup.hasAttribute("data-open");
}

// The first focusable control of a remaining member row, starting at the row
// that takes the removed or changed row's place.
function nextMemberControl(
  list: HTMLUListElement | null,
  index: number,
): HTMLElement | null {
  if (list === null || !list.isConnected) return null;
  const rows = Array.from(list.children).filter(
    (child) => child.tagName === "LI",
  ) as HTMLElement[];
  for (let rowIndex = Math.max(0, index); rowIndex < rows.length; rowIndex++) {
    const controls = rows[rowIndex]!.querySelectorAll<HTMLElement>(
      "button, a[href], input, select, textarea, [tabindex]",
    );
    for (const control of controls) {
      if (
        control.tabIndex >= 0 &&
        !control.matches(":disabled") &&
        control.getAttribute("aria-hidden") !== "true" &&
        control.closest("[inert]") === null
      ) {
        return control;
      }
    }
  }
  return null;
}

function QueuedChangeBanner({ onCancel }: { onCancel: () => void }) {
  const { t } = useI18n();
  return (
    <Banner
      variant={BannerVariant.Warning}
      role="status"
      actions={
        <Button
          variant={ButtonVariant.Secondary}
          size={ButtonSize.Small}
          onClick={onCancel}
        >
          {t("cancel")}
        </Button>
      }
    >
      {t("changeQueuedOffline")}
    </Banner>
  );
}

function InvitationLink({
  invitation,
  focusRequest,
  isRevoking,
  isRevocationPending,
  revokeDisabled,
  onRevoke,
}: {
  invitation: OrganizationInvitation;
  focusRequest: { invitationId: string } | null;
  isRevoking: boolean;
  isRevocationPending: () => boolean;
  revokeDisabled: boolean;
  onRevoke: () => void;
}) {
  const { t, lang } = useI18n();
  const link = useRef<HTMLInputElement>(null);
  const [clipboardStatus, setClipboardStatus] = useState<ClipboardStatus>();
  const url = `${window.location.origin}/invite/${invitation.invitationId}`;
  const expireMs = invitation.expireTime
    ? timestampMs(invitation.expireTime)
    : undefined;
  const expiryFloor =
    expireMs !== undefined && Number.isFinite(expireMs) && expireMs > 0
      ? expireMs
      : null;
  const now = useExpiryClock(expiryFloor === null ? [] : [expiryFloor]);
  const expired = expiryFloor !== null && expiryFloor <= now;
  const expiry = formatDateTime(invitation.expireTime, lang);

  useEffect(() => {
    if (!focusRequest) return;
    link.current?.focus();
  }, [focusRequest]);

  useEffect(() => {
    if (clipboardStatus !== ClipboardStatus.Copied) return;
    const timeout = window.setTimeout(
      () => setClipboardStatus(undefined),
      2000,
    );
    return () => window.clearTimeout(timeout);
  }, [clipboardStatus]);

  async function copy() {
    if (
      expired ||
      isRevocationPending() ||
      (expiryFloor !== null && expiryFloor <= Date.now())
    ) {
      return;
    }
    try {
      await navigator.clipboard.writeText(url);
      // The invitation can expire, start revoking or disappear while the copy
      // completes.
      if (
        !link.current ||
        isRevocationPending() ||
        (expiryFloor !== null && expiryFloor <= Date.now())
      ) {
        return;
      }
      setClipboardStatus(ClipboardStatus.Copied);
      toast({ title: t("inviteLinkCopied") });
    } catch {
      if (
        link.current &&
        !isRevocationPending() &&
        (expiryFloor === null || expiryFloor > Date.now())
      ) {
        setClipboardStatus(ClipboardStatus.Failed);
      }
    }
  }

  return (
    <section className="console-invite-callout" aria-label={invitation.email}>
      <div className="console-invite-callout-header">
        <span className="console-invite-callout-title">{invitation.email}</span>
        {expiry ? (
          <span className="console-invite-callout-expiry">
            ·{" "}
            {t(expired ? "inviteLinkExpired" : "inviteLinkExpires", {
              date: expiry,
            })}
          </span>
        ) : null}
      </div>
      <div className="console-invite-callout-row">
        {!expired ? (
          <>
            <input
              ref={link}
              readOnly
              disabled={isRevoking}
              aria-label={t("inviteLink")}
              className="dui-text-field-input console-invite-url-input"
              value={isRevoking ? "" : url}
              onFocus={(event) => event.currentTarget.select()}
              onCopy={(event) => {
                if (isRevocationPending()) event.preventDefault();
              }}
            />
            <Button
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              className="console-copy-button"
              disabled={isRevoking}
              onClick={() => void copy()}
            >
              {!isRevoking && clipboardStatus === ClipboardStatus.Copied
                ? t("copied")
                : t("copyLink")}
            </Button>
          </>
        ) : null}
        <Button
          variant={ButtonVariant.Secondary}
          size={ButtonSize.Small}
          disabled={revokeDisabled || isRevoking}
          onClick={() => {
            if (!isRevocationPending()) onRevoke();
          }}
        >
          {t("revoke")}
        </Button>
      </div>
      {!expired && !isRevoking && clipboardStatus === ClipboardStatus.Failed ? (
        <Banner variant={BannerVariant.Danger} role="alert">
          {t("copyLinkFailed")}
        </Banner>
      ) : null}
    </section>
  );
}

function SettingsSkeleton() {
  const { t } = useI18n();
  return (
    <div
      className="console-settings-stack"
      role="status"
      aria-busy="true"
      aria-label={t("loading")}
    >
      <Skeleton height="32px" width="200px" />
      <Skeleton height="128px" />
      <Skeleton height="220px" />
    </div>
  );
}

function productRoleVariant(role: ProductRole): BadgeVariant {
  if (role === ProductRole.ADMIN) return BadgeVariant.AccentSubtle;
  return BadgeVariant.Neutral;
}

const PERMISSION_CARDS_MEDIA = "(max-width: 760px)";

type PermissionControlFocus = {
  memberId: string;
  productPath: string;
  viewportTop: number;
};

function permissionControlFor(element: Element | null) {
  return element instanceof HTMLElement
    ? element.closest<HTMLElement>(
        "[data-permission-member][data-permission-product]",
      )
    : null;
}

function revealPermissionControl(combobox: HTMLElement, region: HTMLElement) {
  const view = region.getBoundingClientRect();
  const item = combobox.getBoundingClientRect();
  // Reveal the whole control in the horizontal matrix scroller without
  // changing the page's vertical anchor. The browser scrolls a focused control
  // into view only when it is fully outside the scroller, so a partially
  // clipped control remains cut off during keyboard navigation.
  const horizontalDelta = Math.min(
    item.left - view.left,
    Math.max(0, item.right - view.right),
  );
  if (horizontalDelta !== 0) region.scrollLeft += horizontalDelta;
}

export function Settings({
  api,
  org,
  page,
  onCreateOrganization,
}: {
  api: Client<typeof OrganizationService>;
  org: Organization;
  page: string;
  onCreateOrganization?: () => void;
}) {
  const { t, plural, lang } = useI18n();
  const latestT = useLatestTranslate();
  const permissionControlFocus = useRef<PermissionControlFocus | null>(null);
  const compactTableLayout = useRef<boolean | null>(null);
  function rememberPermissionControl(wrapper: HTMLElement) {
    const memberId = wrapper.dataset.permissionMember;
    const productPath = wrapper.dataset.permissionProduct;
    const combobox = wrapper.querySelector<HTMLElement>('[role="combobox"]');
    if (!memberId || !productPath || !combobox) return;
    const region = combobox.closest<HTMLElement>(".console-permissions-region");
    if (region) revealPermissionControl(combobox, region);
    permissionControlFocus.current = {
      memberId,
      productPath,
      viewportTop: combobox.getBoundingClientRect().top,
    };
  }
  const isCompactTable = useMediaQuery(PERMISSION_CARDS_MEDIA, () => {
    const active = document.activeElement;
    if (!(active instanceof HTMLElement)) {
      permissionControlFocus.current = null;
      return;
    }
    const control = permissionControlFor(active);
    const memberId = control?.dataset.permissionMember;
    const productPath = control?.dataset.permissionProduct;
    if (!control || !memberId || !productPath) {
      permissionControlFocus.current = null;
      return;
    }
    const remembered = permissionControlFocus.current;
    if (
      remembered?.memberId !== memberId ||
      remembered.productPath !== productPath
    ) {
      permissionControlFocus.current = {
        memberId,
        productPath,
        viewportTop: active.getBoundingClientRect().top,
      };
    }
  });
  const previousCompactTable = useRef(isCompactTable);
  useLayoutEffect(() => {
    compactTableLayout.current = isCompactTable;
    if (previousCompactTable.current === isCompactTable) return;
    previousCompactTable.current = isCompactTable;
    const target = permissionControlFocus.current;
    permissionControlFocus.current = null;
    if (!target) return;
    for (const control of document.querySelectorAll<HTMLElement>(
      "[data-permission-member][data-permission-product]",
    )) {
      if (
        control.dataset.permissionMember !== target.memberId ||
        control.dataset.permissionProduct !== target.productPath
      ) {
        continue;
      }
      const combobox = control.querySelector<HTMLElement>('[role="combobox"]');
      if (!combobox) return;
      combobox.focus({ preventScroll: true });
      const region = combobox.closest<HTMLElement>(
        ".console-permissions-region",
      );
      if (region) {
        // Reveal the restored selector in the horizontal matrix scroller
        // without changing the page's vertical anchor.
        revealPermissionControl(combobox, region);
      }
      const delta = combobox.getBoundingClientRect().top - target.viewportTop;
      if (delta !== 0) window.scrollBy(0, delta);
      permissionControlFocus.current = {
        memberId: target.memberId,
        productPath: target.productPath,
        viewportTop: combobox.getBoundingClientRect().top,
      };
      return;
    }
  }, [isCompactTable]);
  useEffect(() => {
    const rememberViewportTop = () => {
      if (matchesMedia(PERMISSION_CARDS_MEDIA) !== compactTableLayout.current) {
        return;
      }
      const stored = permissionControlFocus.current;
      const active = document.activeElement;
      if (!stored || !(active instanceof HTMLElement)) return;
      const control = permissionControlFor(active);
      if (
        !control ||
        control.dataset.permissionMember !== stored.memberId ||
        control.dataset.permissionProduct !== stored.productPath
      ) {
        return;
      }
      stored.viewportTop = active.getBoundingClientRect().top;
    };
    window.addEventListener("scroll", rememberViewportTop, { passive: true });
    window.addEventListener("resize", rememberViewportTop);
    return () => {
      window.removeEventListener("scroll", rememberViewportTop);
      window.removeEventListener("resize", rememberViewportTop);
    };
  }, []);
  const { organizationId, membership } = org;
  const isTeam = org.kind === OrganizationKind.TEAM;
  const isOwner = membership?.role === OrganizationRole.OWNER;
  const isAdmin = membership?.role === OrganizationRole.ADMIN;
  const isPermissions = page === "permissions";
  const canInvite = isTeam && (isOwner || isAdmin);
  const [inviteEmail, setInviteEmail] = useState("");
  // Workaround: after a rejected submit, the UI SDK Field keeps showing the
  // browser's message until its form is reset, so emptying the field after a
  // success would show "required". Changing this key remounts the invitation
  // email field only. Remove when the UI SDK clears the state for a value that
  // the app sets.
  const [inviteFieldKey, setInviteFieldKey] = useState(0);
  const [inviteEmailFailure, setInviteEmailFailure] =
    useState<InviteEmailFailure | null>(null);
  // The invitation that a successful submit added. It identifies the link to
  // focus and the address to announce when the result appears.
  const [newInvitation, setNewInvitation] = useState<{
    invitationId: string;
    email: string;
  } | null>(null);
  // The edited name and the directory name the edit started from. A draft
  // that restores the name it started from is not a pending rename, so the
  // field follows a later directory rename and Save cannot revert it.
  const [orgNameDraft, setOrgNameDraft] = useState<{
    value: string;
    baseName: string;
  } | null>(null);
  const orgNameRestored =
    orgNameDraft !== null &&
    orgNameDraft.baseName !== org.name &&
    trimOrganizationName(orgNameDraft.value) === orgNameDraft.baseName;
  const orgName =
    orgNameDraft === null || orgNameRestored ? org.name : orgNameDraft.value;
  const orgNameTrimmed = trimOrganizationName(orgName);
  const orgNameChanged =
    orgNameDraft !== null && !orgNameRestored && orgNameTrimmed !== org.name;
  const orgNameError = organizationNameError(orgName);
  const [confirmation, setConfirmation] = useState<PendingConfirmation | null>(
    null,
  );
  // Set when the confirmed request failed. The dialog stays open over the page
  // banner, so it shows its own error and the person can retry or cancel.
  const [confirmationFailed, setConfirmationFailed] = useState(false);
  // Set when a refresh made the open confirmation unavailable and closed it.
  const [confirmationClosed, setConfirmationClosed] = useState(false);
  // True from the click on the confirm action until its result is applied. The
  // action's own success refreshes the roster and the membership, and that
  // refresh is not an outside change to the confirmation.
  const [confirmationExecuting, setConfirmationExecuting] = useState(false);
  const membersHeading = useRef<HTMLHeadingElement>(null);
  const rosterHeading = useRef<HTMLHeadingElement>(null);
  const memberListRef = useRef<HTMLUListElement>(null);
  const focusMembersHeadingAfterRetry = useRef(false);
  // The control that opened the open confirmation and its member row index,
  // saved so a successful action can restore focus when it removes the row
  // or the control itself.
  const confirmationOrigin = useRef<{
    trigger: HTMLElement;
    index: number | null;
  } | null>(null);
  const pendingConfirmationFocus = useRef<{
    trigger: HTMLElement;
    index: number | null;
  } | null>(null);
  const membersAccessLostKey = useMemo(
    () => [
      "directory",
      membership?.userId,
      organizationId,
      membership?.membershipId,
      "members-access-lost",
    ],
    [membership?.membershipId, membership?.userId, organizationId],
  );
  const cache = useQueryClient();

  const needsRoster = page === "members" || isPermissions;
  const members = useQuery({
    queryKey: [
      "directory",
      membership?.userId,
      organizationId,
      "members",
      needsRoster ? membership?.membershipId : null,
    ],
    // Members and Permissions share the roster during a direct switch. Drop
    // it once neither page observes it, and still refresh on invalidation,
    // window focus or reconnect.
    gcTime: 0,
    staleTime: 10_000,
    refetchOnWindowFocus: "always",
    refetchOnReconnect: "always",
    enabled: needsRoster,
    queryFn: async ({ signal }) => {
      const result: OrganizationMember[] = [];
      let pageToken = "";
      do {
        const list = await api.listOrganizationMembers(
          { organizationId, pageSize: 200, pageToken },
          { signal },
        );
        result.push(...list.members);
        pageToken = list.nextPageToken;
      } while (pageToken);
      return result;
    },
  });
  const membersAccessMarker = useQuery({
    queryKey: membersAccessLostKey,
    enabled: false,
    gcTime: Infinity,
    initialData: false,
    queryFn: () => false,
  });
  useEffect(() => {
    if (
      !focusMembersHeadingAfterRetry.current ||
      members.isPending ||
      members.isError ||
      !members.data
    ) {
      return;
    }
    focusMembersHeadingAfterRetry.current = false;
    membersHeading.current?.focus();
  }, [members.data, members.isError, members.isPending]);

  const needsInvitations = page === "members" && canInvite;
  const invitationsKey = [
    "directory",
    membership?.userId,
    organizationId,
    "invitations",
    needsInvitations ? membership?.membershipId : null,
  ];
  const settingsMutationKey = [
    "organization-settings",
    membership?.userId,
    organizationId,
    membership?.membershipId,
  ];
  const change = useDirectoryMutation(async (action: SettingsChange) => {
    if (action.kind !== SettingsChangeKind.RevokeInvitation) {
      return action.run();
    }

    const invitationId = action.revokeInvitationId;
    try {
      await api.revokeOrganizationInvitation({ organizationId, invitationId });
      toast({ title: t("inviteRevoked") });
    } catch (error) {
      if (ConnectError.from(error).code !== Code.NotFound) throw error;
    }
    await cache.cancelQueries({ queryKey: invitationsKey });
    cache.setQueryData<OrganizationInvitation[]>(invitationsKey, (previous) =>
      previous?.filter((item) => item.invitationId !== invitationId),
    );
  }, settingsMutationKey);
  const pendingChangeKind = change.isPending
    ? change.variables?.kind
    : undefined;
  const invitePending = pendingChangeKind === SettingsChangeKind.Invite;
  const renamePending = pendingChangeKind === SettingsChangeKind.Rename;
  // The rename form is far below the page banner on a long Members page, so
  // its rejection is shown at the form instead of the top of the page.
  const renameFailed =
    change.isError && change.variables?.kind === SettingsChangeKind.Rename;
  const pendingSettingsChanges = {
    mutationKey: settingsMutationKey,
    exact: true,
    status: "pending",
  } as const;
  // A directory refresh error can unmount Settings while its request continues.
  const revokingInvitationIds = useMutationState({
    filters: pendingSettingsChanges,
    select: ({ state }) => revokeInvitationId(state.variables),
  });
  // A second input event can arrive before the cache subscription rerenders.
  function isRevocationPending(invitationId: string) {
    return (
      cache.isMutating({
        ...pendingSettingsChanges,
        predicate: ({ state }) =>
          revokeInvitationId(state.variables) === invitationId,
      }) > 0
    );
  }
  const invitations = useQuery({
    queryKey: invitationsKey,
    gcTime: 0,
    enabled: needsInvitations,
    queryFn: async ({ signal }) => {
      const result: OrganizationInvitation[] = [];
      let pageToken = "";
      do {
        const list = await api.listOrganizationInvitations(
          { organizationId, pageSize: 200, pageToken },
          { signal },
        );
        result.push(...list.invitations);
        pageToken = list.nextPageToken;
      } while (pageToken);
      return result;
    },
  });
  const invitationErrorCode =
    invitations.error && ConnectError.from(invitations.error).code;
  const memberErrorCode =
    members.error && ConnectError.from(members.error).code;
  const membersAccessDenied =
    memberErrorCode === Code.Unauthenticated ||
    memberErrorCode === Code.PermissionDenied ||
    memberErrorCode === Code.NotFound ||
    memberErrorCode === Code.FailedPrecondition;
  const currentMember = members.data?.find(
    (member) => member.userId === membership?.userId,
  );
  const membersMembershipConfirmed = Boolean(
    membership &&
    currentMember &&
    currentMember.membershipId === membership.membershipId &&
    currentMember.role === membership.role,
  );
  const membersMembershipMismatch =
    members.isSuccess && !membersMembershipConfirmed;
  const membersAccessLost =
    membersAccessDenied ||
    membersAccessMarker.data ||
    membersMembershipMismatch;
  const invitationAccessLost =
    invitationErrorCode === Code.Unauthenticated ||
    invitationErrorCode === Code.PermissionDenied ||
    invitationErrorCode === Code.NotFound ||
    invitationErrorCode === Code.FailedPrecondition;
  useEffect(() => {
    if (
      (membersAccessDenied || membersMembershipMismatch) &&
      !membersAccessMarker.data
    ) {
      cache.setQueryData(membersAccessLostKey, true);
    } else if (
      members.isSuccess &&
      membersMembershipConfirmed &&
      membersAccessMarker.data
    ) {
      cache.setQueryData(membersAccessLostKey, false);
    }
  }, [
    cache,
    members.isSuccess,
    membersMembershipConfirmed,
    membersMembershipMismatch,
    membersAccessDenied,
    membersAccessMarker.data,
    membersAccessLostKey,
  ]);

  const roster = members.data;
  const memberList = members.data ?? [];
  const memberCount = new Intl.NumberFormat(lang).format(memberList.length);
  const confirmationStale =
    confirmation !== null &&
    !confirmationExecuting &&
    roster !== undefined &&
    membership !== undefined &&
    !confirmationAvailable(
      confirmation,
      roster,
      membership,
      org.kind === OrganizationKind.TEAM,
    );
  useEffect(() => {
    if (confirmation === null) return;
    if (confirmationStale) {
      setConfirmation(null);
      setConfirmationFailed(false);
      setConfirmationClosed(true);
    } else {
      setConfirmationClosed(false);
    }
  }, [confirmation, confirmationStale]);
  // A confirmed member action can remove the control that opened its dialog
  // with the row or role change. The dialog then has nothing to return focus
  // to and the browser drops it to the document body. Restore it after the
  // closed dialog has run its own focus return.
  useLayoutEffect(() => {
    const request = pendingConfirmationFocus.current;
    if (!request) return;
    if (confirmation !== null && !confirmationStale) return;
    if (request.trigger.isConnected) {
      pendingConfirmationFocus.current = null;
      return;
    }
    if (holdsFocus(document.activeElement)) {
      pendingConfirmationFocus.current = null;
      return;
    }
    // A membership role refresh can briefly show the access banner while the
    // directory and roster settle. Wait for the Members page controls to
    // return before restoring focus.
    const list = memberListRef.current;
    const heading = rosterHeading.current ?? membersHeading.current;
    if (list === null && heading === null) return;
    pendingConfirmationFocus.current = null;
    const target =
      (request.index === null
        ? null
        : nextMemberControl(list, request.index)) ?? heading;
    target?.focus({ preventScroll: true });
  });

  if (page === "billing") {
    return (
      <div className="console-settings-stack">
        <PageHeader
          title={t("billing")}
          description={t("billingDescription")}
        />

        <Card
          className="console-billing-card"
          aria-labelledby="billing-handoff-title"
        >
          <div className="console-billing-icon" aria-hidden="true">
            <DelinoLogoMark product="accounts" size={28} />
          </div>
          <h2 id="billing-handoff-title" className="console-card-heading">
            {t("billingCardTitle")}
          </h2>
          <p className="console-card-copy">
            {t("billingCardDescription", { name: org.name })}
          </p>
          <div className="console-billing-cta">
            <a
              href={ACCOUNTS_BILLING_URL}
              className="dui-button console-cta-link"
              data-variant="primary"
              data-size="medium"
            >
              <span>{t("openAccountsBilling")}</span>
              <ExternalArrowIcon />
            </a>
            <p className="console-muted-caption">{t("opensAccountsUrl")}</p>
          </div>
        </Card>

        <Card aria-labelledby="billing-where-title">
          <h2 id="billing-where-title" className="console-card-subheading">
            {t("billingWhereTitle")}
          </h2>
          <div className="console-billing-grid">
            <div className="console-billing-item">
              <h3>{t("billingSharedTitle")}</h3>
              <p>{t("billingSharedDescription")}</p>
            </div>
            <div className="console-billing-item">
              <h3>{t("billingProductTitle")}</h3>
              <p>{t("billingProductDescription")}</p>
            </div>
          </div>
        </Card>
      </div>
    );
  }

  if (!membership || (page !== "members" && page !== "permissions")) {
    return (
      <Banner variant={BannerVariant.Danger} role="alert">
        {t("missing")}
      </Banner>
    );
  }

  if (membersAccessLost || (members.isError && isPermissions)) {
    return (
      <Banner
        variant={BannerVariant.Danger}
        role="alert"
        actions={
          !membersAccessLost ? (
            <Button
              pendingAnnouncement={t("loading")}
              onClick={() => {
                focusMembersHeadingAfterRetry.current = true;
                return members.refetch();
              }}
            >
              {t("retry")}
            </Button>
          ) : undefined
        }
      >
        {t("failed")}
      </Banner>
    );
  }

  if (!members.data && members.isPending) return <SettingsSkeleton />;

  function openConfirmation(
    next: PendingConfirmation,
    trigger: HTMLElement,
    index: number | null,
  ) {
    confirmationOrigin.current = { trigger, index };
    setConfirmation(next);
  }

  async function executeConfirmation() {
    // A click can reach the action before the effect closes a stale dialog.
    if (!confirmation || confirmationStale) return;
    setConfirmationFailed(false);
    setConfirmationExecuting(true);
    try {
      await runConfirmation(confirmation);
      pendingConfirmationFocus.current = confirmationOrigin.current;
      setConfirmation(null);
    } catch (error) {
      if (error instanceof QueuedChangeCancelled) {
        setConfirmation(null);
        return;
      }
      setConfirmationFailed(true);
      // Rejecting keeps the dialog open for a retry or a cancellation.
      throw error;
    } finally {
      setConfirmationExecuting(false);
    }
  }

  async function runConfirmation(confirmation: PendingConfirmation) {
    switch (confirmation.kind) {
      case ConfirmKind.Transfer: {
        const target = {
          organizationId,
          membershipId: confirmation.member.membershipId,
        };
        await change.mutateAsync({
          kind: SettingsChangeKind.Confirmation,
          run: () => api.transferOrganizationOwnership(target),
        });
        toast({ title: t("ownershipTransferred") });
        break;
      }
      case ConfirmKind.Remove:
      case ConfirmKind.Leave: {
        const target = {
          organizationId,
          membershipId: confirmation.member.membershipId,
        };
        const isSelf =
          confirmation.member.membershipId === membership?.membershipId;
        await change.mutateAsync({
          kind: SettingsChangeKind.Confirmation,
          run: async () => {
            await api.removeOrganizationMember(target);
            if (isSelf) window.location.replace("/");
          },
        });
        if (!isSelf) toast({ title: t("memberRemoved") });
        break;
      }
      case ConfirmKind.Delete: {
        await change.mutateAsync({
          kind: SettingsChangeKind.Confirmation,
          run: async () => {
            await api.deleteOrganization({ organizationId });
            window.location.replace("/");
          },
        });
        break;
      }
    }
  }

  if (isPermissions) {
    const permissionsNotice = t(
      isTeam
        ? isOwner
          ? "permissionsOwnerNotice"
          : "permissionsReadOnlyNotice"
        : "permissionsPersonalNotice",
    );
    const permissionsFooterText = plural(
      isTeam ? "permissionsFooter" : "permissionsPersonalFooter",
      memberList.length,
    );

    return (
      <div className="console-settings-stack">
        <PageHeader
          title={t("permissions")}
          description={isTeam ? t("permissionsDescription") : undefined}
        />

        {change.isError ? (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t("failed")}
          </Banner>
        ) : null}

        {change.isPaused ? (
          <QueuedChangeBanner onCancel={change.cancelQueued} />
        ) : null}

        <Banner variant={BannerVariant.Info}>{permissionsNotice}</Banner>

        {isCompactTable ? (
          <div className="console-permission-cards">
            {memberList.map((member) => {
              const target = {
                organizationId,
                membershipId: member.membershipId,
              };
              const isSelf = member.membershipId === membership.membershipId;
              const isMemberOwner = member.role === OrganizationRole.OWNER;
              const editable = isOwner && !isMemberOwner;
              return (
                <Card
                  key={member.membershipId}
                  className="console-permission-card"
                >
                  <div className="console-permission-card-header">
                    <div className="console-member-identity">
                      <Avatar
                        alt=""
                        fallback={userInitials(member.userId)}
                        size={AvatarSize.Small}
                      />
                      <span className="console-member-id">{member.userId}</span>
                    </div>
                    <span className="console-member-badges">
                      {isSelf ? (
                        <Badge variant={BadgeVariant.AccentSubtle}>
                          {t("you")}
                        </Badge>
                      ) : null}
                      <Badge variant={BadgeVariant.Neutral}>
                        {t(orgRoleKey(member.role))}
                      </Badge>
                    </span>
                  </div>
                  {isMemberOwner ? (
                    <div className="console-permission-owner-summary">
                      <Badge
                        variant={BadgeVariant.AccentSubtle}
                        className="console-locked-badge"
                      >
                        <LockIcon />
                        <span>{t("admin")}</span>
                      </Badge>
                      <span className="console-permission-owner-note">
                        {t("roleOwnerDetail")}
                      </span>
                    </div>
                  ) : (
                    <ul className="console-permission-product-list" role="list">
                      {products.map((item) => {
                        const currentRole = access(member, item.product);
                        const roleLabel = t(
                          (["none", "admin", "member"] as const)[currentRole],
                        );
                        return (
                          <li
                            key={item.path}
                            className="console-permission-product-row"
                          >
                            <span className="console-table-product-header">
                              <DelinoLogoMark product={item.path} size={18} />
                              <span>{item.name}</span>
                            </span>
                            {editable ? (
                              <div
                                className="console-inline-select"
                                data-permission-member={member.membershipId}
                                data-permission-product={item.path}
                                onFocus={(event) =>
                                  rememberPermissionControl(event.currentTarget)
                                }
                              >
                                <Select
                                  label={
                                    <span className="visually-hidden">
                                      {member.userId}, {item.name}
                                    </span>
                                  }
                                  value={String(currentRole)}
                                  disabled={change.isPending}
                                  onValueChange={(next) => {
                                    if (next === null) return;
                                    const nextRole = Number(
                                      next,
                                    ) as ProductRole;
                                    if (nextRole === currentRole) return;
                                    change.mutate(
                                      {
                                        kind: SettingsChangeKind.ProductAccess,
                                        run: () =>
                                          nextRole === ProductRole.UNSPECIFIED
                                            ? api.revokeProductAccess({
                                                ...target,
                                                product: item.product,
                                              })
                                            : api.setProductAccess({
                                                ...target,
                                                grant: {
                                                  product: item.product,
                                                  role: nextRole,
                                                },
                                              }),
                                      },
                                      {
                                        onSuccess: () => {
                                          toast({
                                            title: t("permissionUpdated"),
                                          });
                                        },
                                      },
                                    );
                                  }}
                                >
                                  <SelectOption
                                    value={String(ProductRole.UNSPECIFIED)}
                                  >
                                    {t("none")}
                                  </SelectOption>
                                  <SelectOption
                                    value={String(ProductRole.MEMBER)}
                                  >
                                    {t("member")}
                                  </SelectOption>
                                  <SelectOption
                                    value={String(ProductRole.ADMIN)}
                                  >
                                    {t("admin")}
                                  </SelectOption>
                                </Select>
                              </div>
                            ) : (
                              <Badge variant={productRoleVariant(currentRole)}>
                                {roleLabel}
                              </Badge>
                            )}
                          </li>
                        );
                      })}
                    </ul>
                  )}
                </Card>
              );
            })}
            <p className="console-permission-cards-footer">
              {permissionsFooterText}
            </p>
          </div>
        ) : (
          <DataTableRegion
            aria-label={t("permissions")}
            className="console-permissions-region"
          >
            <table className="console-permissions-table">
              <thead>
                <tr>
                  <th scope="col">{t("member")}</th>
                  {products.map((item) => (
                    <th key={item.path} scope="col">
                      <span className="console-table-product-header">
                        <DelinoLogoMark product={item.path} size={16} />
                        <span>{item.name}</span>
                      </span>
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {memberList.map((member) => {
                  const target = {
                    organizationId,
                    membershipId: member.membershipId,
                  };
                  const isSelf =
                    member.membershipId === membership.membershipId;
                  const isMemberOwner = member.role === OrganizationRole.OWNER;
                  const editable = isOwner && !isMemberOwner;
                  return (
                    <tr key={member.membershipId}>
                      <th scope="row" className="console-member-cell">
                        <div className="console-member-identity">
                          <Avatar
                            alt=""
                            fallback={userInitials(member.userId)}
                            size={AvatarSize.Small}
                          />
                          <div className="console-member-meta">
                            <span className="console-member-id">
                              {member.userId}
                            </span>
                            <span className="console-member-badges">
                              {isSelf ? (
                                <Badge variant={BadgeVariant.AccentSubtle}>
                                  {t("you")}
                                </Badge>
                              ) : null}
                              <Badge variant={BadgeVariant.Neutral}>
                                {t(orgRoleKey(member.role))}
                              </Badge>
                            </span>
                          </div>
                        </div>
                      </th>
                      {products.map((item) => {
                        const currentRole = access(member, item.product);
                        const roleLabel = t(
                          (["none", "admin", "member"] as const)[currentRole],
                        );
                        return (
                          <td
                            key={item.path}
                            className="console-permission-cell"
                          >
                            {isMemberOwner ? (
                              <Badge
                                variant={BadgeVariant.AccentSubtle}
                                className="console-locked-badge"
                              >
                                <LockIcon />
                                <span>{t("admin")}</span>
                              </Badge>
                            ) : editable ? (
                              <div
                                className="console-inline-select"
                                data-permission-member={member.membershipId}
                                data-permission-product={item.path}
                                onFocus={(event) =>
                                  rememberPermissionControl(event.currentTarget)
                                }
                              >
                                <Select
                                  label={
                                    <span className="visually-hidden">
                                      {member.userId}, {item.name}
                                    </span>
                                  }
                                  value={String(currentRole)}
                                  disabled={change.isPending}
                                  onValueChange={(next) => {
                                    if (next === null) return;
                                    const nextRole = Number(
                                      next,
                                    ) as ProductRole;
                                    if (nextRole === currentRole) return;
                                    change.mutate(
                                      {
                                        kind: SettingsChangeKind.ProductAccess,
                                        run: () =>
                                          nextRole === ProductRole.UNSPECIFIED
                                            ? api.revokeProductAccess({
                                                ...target,
                                                product: item.product,
                                              })
                                            : api.setProductAccess({
                                                ...target,
                                                grant: {
                                                  product: item.product,
                                                  role: nextRole,
                                                },
                                              }),
                                      },
                                      {
                                        onSuccess: () => {
                                          toast({
                                            title: t("permissionUpdated"),
                                          });
                                        },
                                      },
                                    );
                                  }}
                                >
                                  <SelectOption
                                    value={String(ProductRole.UNSPECIFIED)}
                                  >
                                    {t("none")}
                                  </SelectOption>
                                  <SelectOption
                                    value={String(ProductRole.MEMBER)}
                                  >
                                    {t("member")}
                                  </SelectOption>
                                  <SelectOption
                                    value={String(ProductRole.ADMIN)}
                                  >
                                    {t("admin")}
                                  </SelectOption>
                                </Select>
                              </div>
                            ) : (
                              <Badge variant={productRoleVariant(currentRole)}>
                                {roleLabel}
                              </Badge>
                            )}
                          </td>
                        );
                      })}
                    </tr>
                  );
                })}
              </tbody>
            </table>
            <div className="console-table-footer">{permissionsFooterText}</div>
          </DataTableRegion>
        )}
      </div>
    );
  }

  // Members & Organization Management
  const confirmTitle = !confirmation
    ? ""
    : confirmation.kind === ConfirmKind.Transfer
      ? t("confirmTransfer", { user: confirmation.member.userId })
      : confirmation.kind === ConfirmKind.Leave
        ? t("confirmLeave", { name: org.name })
        : confirmation.kind === ConfirmKind.Remove
          ? t("confirmRemove", { user: confirmation.member.userId })
          : t("confirmDelete", { name: org.name, slug: org.slug });

  const confirmDescription = !confirmation
    ? ""
    : confirmation.kind === ConfirmKind.Transfer
      ? t("transferDescription", {
          user: confirmation.member.userId,
          name: org.name,
        })
      : confirmation.kind === ConfirmKind.Leave
        ? t("leaveDescription", { name: org.name })
        : confirmation.kind === ConfirmKind.Remove
          ? t("removeDescription", {
              user: confirmation.member.userId,
              name: org.name,
            })
          : t("deleteDescription");

  const confirmActionLabel = !confirmation
    ? t("confirm")
    : confirmation.kind === ConfirmKind.Transfer
      ? t("transfer")
      : confirmation.kind === ConfirmKind.Leave
        ? t("leave")
        : confirmation.kind === ConfirmKind.Remove
          ? t("remove")
          : t("deleteOrganization");

  return (
    <div className="console-settings-stack">
      <PageHeader
        title={t("members")}
        headingRef={membersHeading}
        description={
          isTeam
            ? isOwner
              ? t("membersDescription", { name: org.name })
              : isAdmin
                ? t("membersAdminDescription")
                : t("membersMemberDescription")
            : undefined
        }
      />

      {members.isError ? (
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          actions={
            <Button
              pendingAnnouncement={t("loading")}
              onClick={() => {
                focusMembersHeadingAfterRetry.current = true;
                return members.refetch();
              }}
            >
              {t("retry")}
            </Button>
          }
        >
          {t("failed")}
        </Banner>
      ) : null}

      {change.isError && !renameFailed ? (
        <Banner variant={BannerVariant.Danger} role="alert">
          {t("failed")}
        </Banner>
      ) : null}

      {change.isPaused ? (
        <QueuedChangeBanner onCancel={change.cancelQueued} />
      ) : null}

      {confirmationClosed ? (
        <Banner variant={BannerVariant.Warning} role="alert">
          {t("confirmationClosed")}
        </Banner>
      ) : null}

      {!isTeam ? (
        <Banner
          variant={BannerVariant.Info}
          actions={
            onCreateOrganization ? (
              <Button
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={onCreateOrganization}
              >
                {t("create")}
              </Button>
            ) : undefined
          }
        >
          {t("personalMembersDescription")}
        </Banner>
      ) : null}

      {canInvite ? (
        <Card aria-labelledby="invite-member-heading">
          <h2 id="invite-member-heading" className="console-card-subheading">
            {t("inviteSectionTitle")}
          </h2>
          <form
            className="console-inline-form"
            noValidate
            onSubmit={(event) => {
              event.preventDefault();
              const checked = checkInvitationEmail(inviteEmail);
              if (!checked.ok) {
                setInviteEmailFailure({
                  value: trimInvitationEmail(inviteEmail),
                  reason: checked.reason,
                });
                return;
              }
              const email = checked.value;
              if (
                inviteEmailFailure?.reason !== "alreadyMember" ||
                inviteEmailFailure.value !== email
              ) {
                setInviteEmailFailure(null);
              }
              setNewInvitation(null);
              change.mutate({
                kind: SettingsChangeKind.Invite,
                run: async () => {
                  let res;
                  try {
                    res = await api.inviteOrganizationMember({
                      organizationId,
                      email,
                    });
                  } catch (error) {
                    // The API answers this only for the inviter's own address.
                    if (ConnectError.from(error).code !== Code.AlreadyExists) {
                      throw error;
                    }
                    setInviteEmailFailure({
                      value: email,
                      reason: "alreadyMember",
                    });
                    return UnchangedDirectory;
                  }
                  setInviteEmailFailure(null);
                  await cache.cancelQueries({ queryKey: invitationsKey });
                  // Match Accounts' comparison of invitation addresses.
                  const emailKey = email.replace(/[A-Z]/g, (letter) =>
                    letter.toLowerCase(),
                  );
                  const invitation = create(OrganizationInvitationSchema, {
                    email: emailKey,
                    invitationId: res.invitationId,
                    expireTime: res.expireTime,
                  });
                  cache.setQueryData<OrganizationInvitation[]>(
                    invitationsKey,
                    (previous) => [
                      invitation,
                      ...(previous ?? []).filter(
                        (item) => item.email !== emailKey,
                      ),
                    ],
                  );
                  setInviteEmail("");
                  setInviteFieldKey((key) => key + 1);
                  setNewInvitation({
                    invitationId: res.invitationId,
                    email: emailKey,
                  });
                },
              });
            }}
          >
            <div className="console-inline-form-field">
              <TextField
                key={inviteFieldKey}
                label={t("email")}
                name="email"
                type="email"
                required
                placeholder={t("emailPlaceholder")}
                error={
                  inviteEmailFailure !== null &&
                  trimInvitationEmail(inviteEmail) ===
                    inviteEmailFailure.value ? (
                    <span role="alert">
                      {t(
                        inviteEmailFailure.reason === "alreadyMember"
                          ? "inviteAlreadyMember"
                          : inviteEmailFailure.reason === "required"
                            ? "emailRequired"
                            : "emailInvalid",
                      )}
                    </span>
                  ) : undefined
                }
                value={inviteEmail}
                disabled={change.isPending}
                onChange={(event) => {
                  const value = event.currentTarget.value;
                  setInviteEmail(value);
                  if (
                    inviteEmailFailure !== null &&
                    trimInvitationEmail(value) !== inviteEmailFailure.value
                  ) {
                    setInviteEmailFailure(null);
                  }
                }}
              />
            </div>
            <Button
              type="submit"
              disabled={change.isPending}
              data-pending={invitePending ? "" : undefined}
              pendingAnnouncement={invitePending ? t("loading") : undefined}
            >
              {t("inviteMember")}
            </Button>
          </form>

          <p role="status" className="visually-hidden">
            {newInvitation
              ? t("inviteLinkReady", { email: newInvitation.email })
              : ""}
          </p>

          {invitations.isPending ? <p role="status">{t("loading")}</p> : null}
          {invitations.isError ? (
            <Banner
              variant={BannerVariant.Danger}
              role="alert"
              actions={
                <Button
                  pendingAnnouncement={t("loading")}
                  onClick={() => invitations.refetch()}
                >
                  {t("retry")}
                </Button>
              }
            >
              {t("failed")}
            </Banner>
          ) : null}
          {!invitationAccessLost &&
            invitations.data?.map((invitation) => (
              <InvitationLink
                key={invitation.invitationId}
                invitation={invitation}
                focusRequest={
                  newInvitation?.invitationId === invitation.invitationId
                    ? newInvitation
                    : null
                }
                isRevoking={revokingInvitationIds.includes(
                  invitation.invitationId,
                )}
                isRevocationPending={() =>
                  isRevocationPending(invitation.invitationId)
                }
                revokeDisabled={change.isPending}
                onRevoke={() =>
                  change.mutate({
                    kind: SettingsChangeKind.RevokeInvitation,
                    revokeInvitationId: invitation.invitationId,
                  })
                }
              />
            ))}
        </Card>
      ) : null}

      {members.data ? (
        <Card aria-labelledby="members-list-heading">
          <h2
            id="members-list-heading"
            ref={rosterHeading}
            tabIndex={-1}
            className="console-card-subheading"
          >
            {t("organizationMembers", { count: memberCount })}
          </h2>
          <ul className="console-member-list" role="list" ref={memberListRef}>
            {memberList.map((member, index) => {
              const target = {
                organizationId,
                membershipId: member.membershipId,
              };
              const isSelf = member.membershipId === membership.membershipId;
              const editable =
                isOwner && member.role !== OrganizationRole.OWNER;
              const canRemove =
                isTeam &&
                member.role !== OrganizationRole.OWNER &&
                (isSelf ||
                  isOwner ||
                  (isAdmin && member.role === OrganizationRole.MEMBER));
              return (
                <li key={member.membershipId} className="console-member-row">
                  <div className="console-member-identity">
                    <Avatar
                      alt=""
                      fallback={userInitials(member.userId)}
                      size={AvatarSize.Medium}
                    />
                    <div className="console-member-row-text">
                      <span className="console-member-id">{member.userId}</span>
                      {isSelf ? (
                        <Badge variant={BadgeVariant.AccentSubtle}>
                          {t("you")}
                        </Badge>
                      ) : null}
                    </div>
                  </div>

                  <div className="console-member-actions">
                    {editable ? (
                      <div className="console-inline-select">
                        <Select
                          label={
                            <span className="visually-hidden">
                              {t("roleForMember", { user: member.userId })}
                            </span>
                          }
                          value={String(member.role)}
                          disabled={change.isPending}
                          onValueChange={(next) => {
                            if (next === null) return;
                            const role = Number(next) as OrganizationRole;
                            if (role === member.role) return;
                            change.mutate(
                              {
                                kind: SettingsChangeKind.MemberRole,
                                run: () =>
                                  api.setOrganizationRole({ ...target, role }),
                              },
                              {
                                onSuccess: () => {
                                  toast({ title: t("roleUpdated") });
                                },
                              },
                            );
                          }}
                        >
                          <SelectOption value={String(OrganizationRole.MEMBER)}>
                            {t("member")}
                          </SelectOption>
                          <SelectOption value={String(OrganizationRole.ADMIN)}>
                            {t("admin")}
                          </SelectOption>
                        </Select>
                      </div>
                    ) : (
                      <Badge
                        variant={
                          member.role === OrganizationRole.OWNER
                            ? BadgeVariant.AccentSubtle
                            : BadgeVariant.Neutral
                        }
                      >
                        {t(orgRoleKey(member.role))}
                      </Badge>
                    )}

                    {editable ? (
                      <Button
                        aria-label={t("transferForMember", {
                          user: member.userId,
                        })}
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        disabled={change.isPending}
                        onClick={(event) =>
                          openConfirmation(
                            {
                              kind: ConfirmKind.Transfer,
                              member,
                            },
                            event.currentTarget,
                            index,
                          )
                        }
                      >
                        {t("transfer")}
                      </Button>
                    ) : null}

                    {canRemove ? (
                      <Button
                        aria-label={t(
                          isSelf ? "leaveForMember" : "removeForMember",
                          { user: member.userId },
                        )}
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        disabled={change.isPending}
                        onClick={(event) =>
                          openConfirmation(
                            {
                              kind: isSelf
                                ? ConfirmKind.Leave
                                : ConfirmKind.Remove,
                              member,
                            },
                            event.currentTarget,
                            index,
                          )
                        }
                      >
                        {isSelf ? t("leave") : t("remove")}
                      </Button>
                    ) : null}
                  </div>
                </li>
              );
            })}
          </ul>
        </Card>
      ) : null}

      {isOwner && isTeam ? (
        <>
          <Card aria-labelledby="org-profile-heading">
            <h2 id="org-profile-heading" className="console-card-subheading">
              {t("organizationProfile")}
            </h2>
            {renameFailed ? (
              <Banner
                variant={BannerVariant.Danger}
                role="alert"
                className="console-profile-error"
              >
                {t("failed")}
              </Banner>
            ) : null}
            <form
              className="console-profile-form"
              onSubmit={(event) => {
                event.preventDefault();
                if (orgNameError) {
                  const field = event.currentTarget.elements.namedItem("name");
                  (field as HTMLInputElement).focus();
                  return;
                }
                if (!orgNameChanged) return;
                change.mutate(
                  {
                    kind: SettingsChangeKind.Rename,
                    run: () =>
                      api.renameOrganization({
                        organizationId,
                        name: orgNameTrimmed,
                      }),
                  },
                  {
                    onSuccess: () => {
                      setOrgNameDraft(null);
                      toast({ title: latestT("organizationRenamed") });
                    },
                  },
                );
              }}
            >
              <div className="console-profile-field">
                <TextField
                  label={t("name")}
                  name="name"
                  // Not `required`: the browser would report an empty name in
                  // its own language and leave a name of spaces unexplained.
                  aria-required="true"
                  error={
                    orgNameError === OrganizationNameError.Blank
                      ? t("nameBlank")
                      : orgNameError === OrganizationNameError.TooLong
                        ? t("nameTooLong", {
                            max: MAX_ORGANIZATION_NAME_CODE_POINTS,
                          })
                        : undefined
                  }
                  value={orgName}
                  disabled={change.isPending}
                  onChange={(event) =>
                    setOrgNameDraft({
                      value: event.currentTarget.value,
                      baseName: org.name,
                    })
                  }
                />
              </div>
              <div className="console-profile-field">
                <TextField
                  label={t("slug")}
                  name="slug"
                  readOnly
                  value={`${window.location.host}${organizationPath(org.slug)}`}
                />
              </div>
              <Button
                type="submit"
                disabled={change.isPending || !orgNameChanged}
                data-pending={renamePending ? "" : undefined}
                pendingAnnouncement={renamePending ? t("loading") : undefined}
              >
                {t("save")}
              </Button>
            </form>
          </Card>

          <Card
            className="console-danger-zone"
            aria-labelledby="danger-zone-heading"
          >
            <h2 id="danger-zone-heading" className="console-danger-title">
              {t("dangerZone")}
            </h2>
            <div className="console-danger-row">
              <div className="console-danger-copy">
                <p className="console-danger-item-title">
                  {t("deleteOrganizationHeading", {
                    name: org.name,
                    path: organizationPath(org.slug),
                  })}
                </p>
                <p className="console-danger-item-desc">
                  {t("deleteDescription")}
                </p>
              </div>
              <Button
                variant={ButtonVariant.Danger}
                disabled={change.isPending}
                onClick={(event) =>
                  openConfirmation(
                    { kind: ConfirmKind.Delete },
                    event.currentTarget,
                    null,
                  )
                }
              >
                {t("deleteOrganization")}
              </Button>
            </div>
          </Card>
        </>
      ) : null}

      <AlertDialog
        open={confirmation !== null && !confirmationStale}
        onOpenChange={(next) => {
          if (!next) {
            if (change.isPaused) change.cancelQueued();
            setConfirmation(null);
            setConfirmationFailed(false);
            confirmationOrigin.current = null;
          }
        }}
      >
        <AlertDialogContent>
          <AlertDialogTitle>{confirmTitle}</AlertDialogTitle>
          <AlertDialogDescription className="console-confirm-description">
            {confirmDescription}
          </AlertDialogDescription>
          {change.isPaused ? (
            <QueuedChangeBanner onCancel={change.cancelQueued} />
          ) : confirmationFailed ? (
            <Banner variant={BannerVariant.Danger} role="alert">
              {t("failed")}
            </Banner>
          ) : null}
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("cancel")}
            </AlertDialogClose>
            <AlertDialogClose
              value="confirm"
              variant={
                confirmation?.kind === ConfirmKind.Transfer
                  ? ButtonVariant.Primary
                  : ButtonVariant.Danger
              }
              action={() => executeConfirmation()}
            >
              {confirmActionLabel}
            </AlertDialogClose>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
