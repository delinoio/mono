// SPDX-License-Identifier: Apache-2.0
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  type QueryClient,
  type QueryKey,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import { Avatar, AvatarSize } from "delino-ui/avatar";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { visibleName } from "../../account-names.ts";
import {
  cancelPendingFirstRead,
  invalidateServices,
  LIST_PAGE_SIZE,
  refreshBillingAccounts,
} from "../../api.ts";
import { useAuth } from "../../auth.tsx";
import { useActionFailure } from "../../components/action-failure.tsx";
import { useBillingAccount } from "../../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  RefetchNotice,
  FormDialog,
  formInvalid,
  formSubmitted,
  Loading,
  MorePages,
} from "../../components/ui.tsx";
import { checkEmail } from "../../forms.ts";
import { formatDate, labels } from "../../format.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import { initialsOf } from "../../initials.ts";
import { useAllPages } from "../../paging.ts";
import {
  type BillingAccount,
  type BillingAccountMember,
  BillingAccountRole,
  BillingAccountService,
  type GetBillingAccountResponse,
  InvitationState,
  type ListInvitationsResponse,
  type ListMembersResponse,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { can, canManageMember, Permission } from "../../roles.ts";
import { parseRoute, RouteId, routePath, useRouter } from "../../router.tsx";
import { sameBillingAccountId } from "../../uuid.ts";

function displayName(member: BillingAccountMember): string {
  return member.displayName !== "" ? member.displayName : member.userId;
}

/**
 * The name as the roster renders it: HTML collapses each run of whitespace to
 * one space and ignores whitespace at both edges, and canonically equivalent
 * Unicode spellings look the same, so names that match after normalization
 * need the user ID to tell the members apart.
 */
function renderedName(member: BillingAccountMember): string {
  return visibleName(displayName(member));
}

function roleUpdateUserId(variables: unknown): string | undefined {
  return (variables as { userId?: string } | undefined)?.userId;
}

const roleMutationKey = ["accounts", "updateMemberRole"];

/**
 * Limits the wait for an invitation expiry so a forward clock jump still
 * refreshes the list promptly.
 */
const INVITATION_EXPIRY_RECHECK_MS = 60_000;
/** Delay before the first recovery read of an already overdue invitation. */
const INVITATION_OVERDUE_RECHECK_MS = 1_000;
/** Maximum automatic recovery reads for overdue rows after opening Members. */
const INVITATION_OVERDUE_MAX_RECHECKS = 5;

function invitationListFilters(
  transport: Transport,
  accountId: string | undefined,
): { queryKey: QueryKey; exact: boolean } {
  return {
    queryKey: createConnectQueryKey({
      schema: BillingAccountService.method.listInvitations,
      transport,
      input: { billingAccountId: accountId, pageSize: LIST_PAGE_SIZE },
      cardinality: "infinite",
      pageParamKey: "pageToken",
    }),
    exact: true,
  };
}

interface PendingRoleRefresh {
  billingAccountId: string;
  userId: string;
}

interface RoleRefreshStore {
  subscribe(listener: () => void): () => void;
  getSnapshot(): readonly PendingRoleRefresh[];
  add(billingAccountId: string, userId: string): void;
}

const roleRefreshStores = new WeakMap<QueryClient, RoleRefreshStore>();

function listMembersAccountId(
  queryKey: readonly unknown[],
): string | undefined {
  if (queryKey[0] !== "connect-query") return undefined;
  const props = queryKey[1];
  if (typeof props !== "object" || props === null) return undefined;
  const { serviceName, methodName, input } = props as {
    serviceName?: unknown;
    methodName?: unknown;
    input?: unknown;
  };
  if (
    serviceName !== BillingAccountService.typeName ||
    methodName !== BillingAccountService.method.listMembers.name
  ) {
    return undefined;
  }
  if (typeof input !== "object" || input === null) return undefined;
  const { billingAccountId } = input as { billingAccountId?: unknown };
  return typeof billingAccountId === "string" ? billingAccountId : undefined;
}

function roleRefreshStore(queryClient: QueryClient): RoleRefreshStore {
  const existing = roleRefreshStores.get(queryClient);
  if (existing !== undefined) return existing;
  let pending: readonly PendingRoleRefresh[] = [];
  const listeners = new Set<() => void>();
  const setPending = (next: readonly PendingRoleRefresh[]) => {
    pending = next;
    for (const listener of listeners) listener();
  };
  const store: RoleRefreshStore = {
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getSnapshot: () => pending,
    add(billingAccountId, userId) {
      if (
        pending.some(
          (entry) =>
            entry.billingAccountId === billingAccountId &&
            entry.userId === userId,
        )
      ) {
        return;
      }
      setPending([...pending, { billingAccountId, userId }]);
    },
  };
  roleRefreshStores.set(queryClient, store);
  queryClient.getQueryCache().subscribe((event) => {
    if (event.type !== "updated") return;
    if (
      event.action.type !== "error" &&
      (event.action.type !== "success" || event.action.manual === true)
    ) {
      return;
    }
    const billingAccountId = listMembersAccountId(event.query.queryKey);
    if (billingAccountId === undefined) return;
    const next = pending.filter(
      (entry) => entry.billingAccountId !== billingAccountId,
    );
    if (next.length !== pending.length) setPending(next);
  });
  return store;
}

function updateInfinitePages<Page>(
  queryClient: QueryClient,
  queryKey: QueryKey,
  update: (page: Page) => Page,
): void {
  queryClient.setQueryData<InfiniteData<Page>>(queryKey, (data) => {
    if (data === undefined) return undefined;
    const pages = data.pages.map(update);
    if (pages.every((page, index) => page === data.pages[index])) return data;
    return { ...data, pages };
  });
}

function membersListKey(transport: Transport, billingAccountId: string) {
  return createConnectQueryKey({
    schema: BillingAccountService.method.listMembers,
    transport,
    input: { billingAccountId, pageSize: LIST_PAGE_SIZE },
    cardinality: "infinite",
    pageParamKey: "pageToken",
  });
}

function applyConfirmedMemberRole(
  queryClient: QueryClient,
  transport: Transport,
  billingAccountId: string,
  member: BillingAccountMember,
): void {
  updateInfinitePages<ListMembersResponse>(
    queryClient,
    membersListKey(transport, billingAccountId),
    (page) => {
      if (!page.members.some((m) => m.userId === member.userId)) return page;
      return {
        ...page,
        members: page.members.map((m) =>
          m.userId === member.userId ? member : m,
        ),
      };
    },
  );
}

function applyConfirmedOwnershipTransfer(
  queryClient: QueryClient,
  transport: Transport,
  billingAccountId: string,
  newOwnerUserId: string | undefined,
  billingAccount: BillingAccount,
): void {
  queryClient.setQueryData<GetBillingAccountResponse>(
    createConnectQueryKey({
      schema: BillingAccountService.method.getBillingAccount,
      transport,
      input: { billingAccountId },
      cardinality: "finite",
    }),
    (data) => (data === undefined ? undefined : { ...data, billingAccount }),
  );
  if (newOwnerUserId === undefined) return;
  queryClient.setQueryData<InfiniteData<ListMembersResponse>>(
    membersListKey(transport, billingAccountId),
    (data) => {
      if (data === undefined) return undefined;
      if (
        !data.pages.some((page) =>
          page.members.some((member) => member.userId === newOwnerUserId),
        )
      ) {
        return data;
      }
      let changed = false;
      const pages = data.pages.map((page) => {
        let pageChanged = false;
        const members = page.members.map((member) => {
          if (member.userId === newOwnerUserId) {
            if (member.role === BillingAccountRole.OWNER) return member;
            pageChanged = true;
            changed = true;
            return { ...member, role: BillingAccountRole.OWNER };
          }
          if (member.role === BillingAccountRole.OWNER) {
            pageChanged = true;
            changed = true;
            return { ...member, role: BillingAccountRole.ADMIN };
          }
          return member;
        });
        return pageChanged ? { ...page, members } : page;
      });
      return changed ? { ...data, pages } : data;
    },
  );
}

function applyConfirmedRevocation(
  queryClient: QueryClient,
  queryKey: QueryKey,
  invitationId: string,
): void {
  updateInfinitePages<ListInvitationsResponse>(
    queryClient,
    queryKey,
    (page) => {
      if (!page.invitations.some((i) => i.invitationId === invitationId)) {
        return page;
      }
      return {
        ...page,
        invitations: page.invitations.filter(
          (i) => i.invitationId !== invitationId,
        ),
      };
    },
  );
}

/**
 * Whether `element` is something the user is working with. The page body and
 * an element inside a dialog that has finished closing hold no focus: the UI
 * SDK removes `data-open` from a dialog when it closes, and a test DOM that
 * has not yet moved the focus out of the hidden dialog still reports its
 * button as active.
 */
function isHoldingFocus(element: Element | null): boolean {
  if (element === null || element === document.body || !element.isConnected) {
    return false;
  }
  const popup = element.closest('[role="dialog"], [role="alertdialog"]');
  return popup === null || popup.hasAttribute("data-open");
}

/** The first control of a roster row that can take keyboard focus. */
function firstRowControl(row: Element): HTMLElement | null {
  const controls = row.querySelectorAll<HTMLElement>(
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
  return null;
}

/**
 * The control of the row next to a removed row in a list: the row that takes
 * the removed row's place first, then the rows after it, then the rows before
 * it. `fallback` is the target when no remaining row has a control.
 */
function adjacentRowControl(
  list: HTMLElement | null,
  removedIndex: number,
  fallback: HTMLElement | null,
): HTMLElement | null {
  if (list === null) return fallback;
  const rows = Array.from(list.children).filter(
    (child) => child.tagName === "LI",
  ) as HTMLElement[];
  const start = Math.max(0, Math.min(removedIndex, rows.length));
  for (let index = start; index < rows.length; index++) {
    const control = firstRowControl(rows[index]!);
    if (control !== null) return control;
  }
  for (let index = Math.min(start - 1, rows.length - 1); index >= 0; index--) {
    const control = firstRowControl(rows[index]!);
    if (control !== null) return control;
  }
  return fallback;
}

/**
 * The members tab: members and roles, removal, leaving, ownership transfer
 * and email invitations.
 */
export function MembersSection() {
  const { billingAccountId, role } = useBillingAccount();
  const { userId } = useAuth();
  const { navigate } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const roleFailure = useActionFailure();
  const i18n = useI18n();
  const { lang, t } = i18n;
  const currentI18n = useCurrentI18n(i18n);
  const refresh = () => {
    // Invalidation reuses an in-flight first read without cached data. Cancel
    // a pending invitation read before invalidating so a response from before
    // a member change cannot show an invitation the server revoked.
    const cancellation = cancelPendingFirstRead(
      queryClient,
      invitationListFilters(transport, billingAccountId),
    );
    if (cancellation === undefined) {
      return invalidateServices(queryClient, BillingAccountService);
    }
    return cancellation.then(() =>
      invalidateServices(queryClient, BillingAccountService),
    );
  };
  const members = useAllPages(
    BillingAccountService.method.listMembers,
    { billingAccountId },
    (page) => ({ items: page.members, nextPageToken: page.nextPageToken }),
    (m) => m.userId,
  );
  const roleUpdateFilters = {
    mutationKey: [...roleMutationKey, billingAccountId],
    exact: true,
    status: "pending",
  } as const;
  const store = roleRefreshStore(queryClient);
  const pendingRoleRefreshes = useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
  );
  const updateRole = useMutation(
    BillingAccountService.method.updateMemberRole,
    {
      mutationKey: roleUpdateFilters.mutationKey,
      onSuccess: (response, variables) => {
        const { billingAccountId: accountId, userId } = variables;
        if (accountId !== undefined && userId !== undefined) {
          store.add(accountId, userId);
          if (response.member !== undefined) {
            applyConfirmedMemberRole(
              queryClient,
              transport,
              accountId,
              response.member,
            );
          }
        }
        return refresh();
      },
    },
  );
  // Both the mutation and its refresh outlive this section when the user
  // changes tabs, so their pending state is held outside component state.
  const pendingRoleUserIds = useMutationState({
    filters: roleUpdateFilters,
    select: (mutation) => roleUpdateUserId(mutation.state.variables),
  });
  const roleUpdatePending = (userId: string) =>
    pendingRoleUserIds.includes(userId) ||
    queryClient.isMutating({
      ...roleUpdateFilters,
      predicate: (mutation) =>
        roleUpdateUserId(mutation.state.variables) === userId,
    }) > 0 ||
    pendingRoleRefreshes.some(
      (entry) =>
        entry.billingAccountId === billingAccountId && entry.userId === userId,
    );
  const rowPrefix = useId();
  const membersListRef = useRef<HTMLUListElement>(null);
  // The member whose role selector was disabled by a pending role update, and
  // the member row whose removal a confirmed dialog waits for.
  const roleFocus = useRef<string | null>(null);
  const removalFocus = useRef<{ userId: string; index: number } | null>(null);
  const removeMember = useMutation(BillingAccountService.method.removeMember, {
    onSuccess: refresh,
  });
  // Leaving has no `onSuccess` refresh: the leaving user can no longer read
  // the account, so refetching its queries would render the not-found notice
  // before the page navigates away. A per-call `onSuccess` would not replace
  // the hook-level one, so leaving uses its own mutation.
  const leave = useMutation(BillingAccountService.method.removeMember);
  const transfer = useMutation(BillingAccountService.method.transferOwnership, {
    onSuccess: (response, variables) => {
      const account = response.billingAccount;
      if (account !== undefined) {
        applyConfirmedOwnershipTransfer(
          queryClient,
          transport,
          variables.billingAccountId ?? account.billingAccountId,
          variables.userId,
          account,
        );
      }
      return refresh();
    },
  });
  const [removingId, setRemovingId] = useState<string>();
  const [transferringId, setTransferringId] = useState<string>();
  const [leaving, setLeaving] = useState(false);
  const leaveUserId = can(role, Permission.Leave) ? userId : undefined;
  const canLeave = Boolean(leaveUserId);
  const canTransfer = can(role, Permission.TransferOwnership);
  const hasCallerId = Boolean(userId);
  const manageable = (member: BillingAccountMember) =>
    hasCallerId &&
    member.userId !== userId &&
    canManageMember(role, member.role);
  const nameCounts = new Map<string, number>();
  for (const member of members.items) {
    const name = renderedName(member);
    nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
  }
  const hasNameCollision = (member: BillingAccountMember) =>
    (nameCounts.get(renderedName(member)) ?? 0) > 1;
  const memberLabel = (member: BillingAccountMember) =>
    member.displayName !== "" && hasNameCollision(member)
      ? `${member.displayName} (${member.userId})`
      : displayName(member);
  const removing = members.items.find(
    (member) => member.userId === removingId && manageable(member),
  );
  const transferring = canTransfer
    ? members.items.find(
        (member) => member.userId === transferringId && manageable(member),
      )
    : undefined;

  // Clear invalid selections before the dialog can render again.
  if (leaving && !canLeave) {
    setLeaving(false);
  }
  if (removingId !== undefined && removing === undefined) {
    setRemovingId(undefined);
  }
  if (transferringId !== undefined && transferring === undefined) {
    setTransferringId(undefined);
  }

  // A role update disables its selector while the update and the refresh
  // run, which drops the focus of a browser to the page body. When the
  // selector is enabled again, return the focus to it unless the user moved
  // the focus to another control meanwhile.
  useLayoutEffect(() => {
    const focusedUserId = roleFocus.current;
    if (focusedUserId === null) return;
    const index = members.items.findIndex(
      (member) => member.userId === focusedUserId,
    );
    if (index === -1 || !manageable(members.items[index]!)) {
      roleFocus.current = null;
      return;
    }
    if (roleUpdatePending(focusedUserId)) return;
    roleFocus.current = null;
    if (isHoldingFocus(document.activeElement)) return;
    const row = membersListRef.current?.children[index];
    const selector = row?.querySelector<HTMLButtonElement>(
      'button[role="combobox"]',
    );
    if (selector === undefined || selector === null) return;
    if (selector.matches(":disabled")) return;
    selector.focus({ preventScroll: true });
  });

  // A confirmed removal removes the row that opened the dialog while the
  // dialog closes. The opener is then gone, so the focus falls to the page
  // body. Move it to the next or previous remaining roster control, or to
  // the roster itself when no row has one.
  useLayoutEffect(() => {
    const request = removalFocus.current;
    if (request === null) return;
    if (members.items.some((member) => member.userId === request.userId)) {
      return;
    }
    if (removing !== undefined) return;
    removalFocus.current = null;
    if (isHoldingFocus(document.activeElement)) return;
    const roster = membersListRef.current;
    adjacentRowControl(roster, request.index, roster)?.focus({
      preventScroll: true,
    });
  });

  return (
    <div className="stack">
      <section className="section" aria-label={t("members.title")}>
        {canLeave ? (
          <div className="section-header">
            <span className="muted" />
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => setLeaving(true)}
            >
              {t("members.leave")}
            </Button>
          </div>
        ) : null}
        <RefetchNotice error={members.refreshError} onRetry={members.refetch} />
        {roleFailure.notice}
        {members.isPending ? (
          <Loading label={t("members.loading")} />
        ) : members.error ? (
          <ErrorNotice error={members.error} onRetry={members.refetch} />
        ) : (
          <>
            <ul
              className="list"
              role="list"
              aria-label={t("members.title")}
              ref={membersListRef}
              tabIndex={-1}
            >
              {members.items.map((m, index) => {
                const self = hasCallerId && m.userId === userId;
                const nameId = `${rowPrefix}-${index}-name`;
                const transferId = `${rowPrefix}-${index}-transfer`;
                const removeId = `${rowPrefix}-${index}-remove`;
                return (
                  <li key={m.userId} className="list-row">
                    <div className="list-row-lead">
                      <Avatar
                        alt=""
                        fallback={initialsOf(displayName(m)) || "?"}
                        size={AvatarSize.Medium}
                      />
                      <div className="list-main">
                        <span className="list-title" id={nameId}>
                          {memberLabel(m)}
                          {self ? (
                            <span className="muted"> {t("members.you")}</span>
                          ) : null}
                        </span>
                        <span className="muted">
                          {t("members.joined", {
                            date: formatDate(m.createTime, lang),
                          })}
                        </span>
                      </div>
                    </div>
                    {manageable(m) ? (
                      <div className="list-actions member-actions">
                        <Select
                          label={t("members.roleOf", {
                            name: memberLabel(m),
                          })}
                          value={String(m.role)}
                          disabled={roleUpdatePending(m.userId)}
                          onValueChange={async (v) => {
                            if (
                              v === null ||
                              Number(v) === m.role ||
                              roleUpdatePending(m.userId)
                            ) {
                              return;
                            }
                            roleFocus.current = m.userId;
                            try {
                              await updateRole.mutateAsync({
                                billingAccountId,
                                userId: m.userId,
                                role: Number(v) as BillingAccountRole,
                              });
                              roleFailure.clear();
                              toast.success(
                                currentI18n.current.t("members.roleChanged"),
                              );
                            } catch (error) {
                              roleFailure.report(error);
                            }
                          }}
                        >
                          <SelectOption
                            value={String(BillingAccountRole.ADMIN)}
                          >
                            {t(labels.role(BillingAccountRole.ADMIN))}
                          </SelectOption>
                          <SelectOption
                            value={String(BillingAccountRole.VIEWER)}
                          >
                            {t(labels.role(BillingAccountRole.VIEWER))}
                          </SelectOption>
                        </Select>
                        {canTransfer ? (
                          <Button
                            variant={ButtonVariant.Secondary}
                            size={ButtonSize.Small}
                            id={transferId}
                            aria-labelledby={`${transferId} ${nameId}`}
                            onClick={() => setTransferringId(m.userId)}
                          >
                            {t("members.makeOwner")}
                          </Button>
                        ) : null}
                        <Button
                          variant={ButtonVariant.Danger}
                          size={ButtonSize.Small}
                          id={removeId}
                          aria-labelledby={`${removeId} ${nameId}`}
                          onClick={() => setRemovingId(m.userId)}
                        >
                          {t("members.remove")}
                        </Button>
                      </div>
                    ) : (
                      <Badge
                        variant={
                          m.role === BillingAccountRole.OWNER
                            ? BadgeVariant.AccentSubtle
                            : BadgeVariant.Neutral
                        }
                        className="role"
                      >
                        {t(labels.role(m.role))}
                      </Badge>
                    )}
                  </li>
                );
              })}
            </ul>
            <MorePages pages={members} />
          </>
        )}
      </section>
      {can(role, Permission.ManageMembers) ? <Invitations /> : null}
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemovingId(undefined)}
        target={removing?.userId}
        title={t("members.removeDialog.title", {
          name: removing ? memberLabel(removing) : "",
        })}
        description={t("members.removeDialog.description")}
        confirmLabel={t("members.removeDialog.confirm")}
        onConfirm={async () => {
          if (removing === undefined) return;
          const index = members.items.findIndex(
            (member) => member.userId === removing.userId,
          );
          await removeMember.mutateAsync({
            billingAccountId,
            userId: removing.userId,
          });
          removalFocus.current = { userId: removing.userId, index };
        }}
      />
      <ConfirmDialog
        open={transferring !== undefined}
        onOpenChange={(open) => !open && setTransferringId(undefined)}
        target={transferring?.userId}
        title={t("members.transferDialog.title", {
          name: transferring ? memberLabel(transferring) : "",
        })}
        description={t("members.transferDialog.description")}
        confirmLabel={t("members.transferDialog.confirm")}
        onConfirm={async () => {
          if (transferring === undefined) return;
          await transfer.mutateAsync({
            billingAccountId,
            userId: transferring.userId,
          });
          toast.success(currentI18n.current.t("members.transferred"));
        }}
      />
      <ConfirmDialog
        open={leaving && canLeave}
        onOpenChange={setLeaving}
        target={leaveUserId}
        title={t("members.leaveDialog.title")}
        description={t("members.leaveDialog.description")}
        confirmLabel={t("members.leave")}
        onConfirm={async () => {
          if (!leaveUserId) return;
          await leave.mutateAsync({ billingAccountId, userId: leaveUserId });
          // Read the live route after the RPC. Move off this account before
          // refreshing because the caller can no longer read it.
          const route = parseRoute(window.location.pathname);
          if (
            route.id === RouteId.BillingAccount &&
            sameBillingAccountId(route.billingAccountId, billingAccountId)
          ) {
            navigate(routePath({ id: RouteId.Billing }));
          }
          await refreshBillingAccounts(queryClient, BillingAccountService);
        }}
      />
    </div>
  );
}

class InvitationSendUnconfirmed extends Error {
  readonly email: string;

  constructor(email: string, cause: ConnectError) {
    super(cause.message, { cause });
    this.email = email;
  }
}

function Invitations() {
  const { billingAccountId } = useBillingAccount();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const revokeFailure = useActionFailure();
  const i18n = useI18n();
  const { lang, t } = i18n;
  const currentI18n = useCurrentI18n(i18n);
  const refresh = () => invalidateServices(queryClient, BillingAccountService);
  const invitationsSectionRef = useRef<HTMLElement>(null);
  const invitationsListRef = useRef<HTMLUListElement>(null);
  // The invitation whose Revoke button started the pending revocation.
  const revokeFocus = useRef<{ invitationId: string; index: number } | null>(
    null,
  );
  const list = useAllPages(
    BillingAccountService.method.listInvitations,
    { billingAccountId },
    (page) => ({ items: page.invitations, nextPageToken: page.nextPageToken }),
    (i) => i.invitationId,
  );
  // Record when this visit opened so rows already past their expiry remain
  // handled by the FailedPrecondition refresh instead of being requested
  // again on every visit.
  const [openedAt] = useState(() => Date.now());
  const expiryKey = list.items
    .flatMap((invitation) =>
      invitation.expireTime === undefined
        ? []
        : [timestampMs(invitation.expireTime)],
    )
    .sort((a, b) => a - b)
    .join(",");
  // Members can stay open while pending invitations expire. Refresh at the
  // next future expiry, and keep later expiries armed while overdue rows wait
  // for a bounded number of recovery refreshes.
  useEffect(() => {
    if (expiryKey === "") return;
    const expiries = expiryKey.split(",").map(Number);
    let cancelled = false;
    let expiryTimer: ReturnType<typeof setTimeout> | undefined;
    let overdueTimer: ReturnType<typeof setTimeout> | undefined;
    let overdueRechecks = 0;

    const refetchInvitations = () =>
      queryClient.refetchQueries(
        invitationListFilters(transport, billingAccountId),
        { cancelRefetch: true },
      );

    function scheduleOverdue() {
      if (cancelled || overdueTimer !== undefined) return;
      if (overdueRechecks >= INVITATION_OVERDUE_MAX_RECHECKS) return;
      const now = Date.now();
      if (!expiries.some((expiry) => expiry <= now && expiry > openedAt)) {
        return;
      }
      const delay = INVITATION_OVERDUE_RECHECK_MS * 2 ** overdueRechecks;
      overdueTimer = setTimeout(() => {
        overdueTimer = undefined;
        if (cancelled) return;
        overdueRechecks += 1;
        void refetchInvitations().then(() => {
          if (cancelled) return;
          scheduleOverdue();
        });
      }, delay);
    }

    function armNextExpiry() {
      if (cancelled) return;
      const next = expiries.find((expiry) => expiry > Date.now());
      if (next !== undefined) armExpiry(next);
    }

    function armExpiry(target: number) {
      if (cancelled) return;
      const delay = target - Date.now();
      if (delay > 0) {
        expiryTimer = setTimeout(
          () => armExpiry(target),
          Math.min(delay, INVITATION_EXPIRY_RECHECK_MS),
        );
        return;
      }
      // A continuation cannot refresh the stale first page.
      void refetchInvitations().then(() => {
        if (cancelled) return;
        // A response can return the same expired row when the browser clock is
        // ahead of the server or the row expired in flight. Recover it with
        // bounded rechecks without dropping later expiry timers.
        overdueRechecks = 0;
        scheduleOverdue();
        armNextExpiry();
      });
    }

    armNextExpiry();
    scheduleOverdue();
    return () => {
      cancelled = true;
      clearTimeout(expiryTimer);
      clearTimeout(overdueTimer);
    };
  }, [expiryKey, openedAt, billingAccountId, queryClient, transport]);
  const create = useMutation(BillingAccountService.method.createInvitation, {
    onSettled: (_data, error, { billingAccountId: invitedAccountId }) => {
      const filters = invitationListFilters(transport, invitedAccountId);
      // A failed request can leave a saved invitation, for example when the
      // server cannot confirm the email send, and only the list offers to
      // revoke it. A failure changes nothing else.
      const reread =
        error === null ? refresh : () => queryClient.invalidateQueries(filters);
      const cancellation = cancelPendingFirstRead(queryClient, filters);
      void (cancellation ? cancellation.then(reread) : reread());
    },
  });
  const revoke = useMutation(BillingAccountService.method.revokeInvitation, {
    onSuccess: (response, variables) => {
      const invitation = response.invitation;
      const accountId = variables.billingAccountId;
      if (
        invitation !== undefined &&
        invitation.state === InvitationState.REVOKED &&
        accountId !== undefined
      ) {
        applyConfirmedRevocation(
          queryClient,
          invitationListFilters(transport, accountId).queryKey,
          invitation.invitationId,
        );
      }
      return refresh();
    },
  });
  const [creating, setCreating] = useState(false);
  const [email, setEmail] = useState("");
  // The rejected address, not the message text, so that the dialog translates
  // the error with the current catalog.
  const [invalidEmail, setInvalidEmail] = useState<string>();
  const emailCheck =
    invalidEmail === undefined ? undefined : checkEmail(invalidEmail, i18n);
  const [inviteRole, setInviteRole] = useState(
    String(BillingAccountRole.VIEWER),
  );
  const openInvite = (open: boolean) => {
    if (!open) {
      setEmail("");
      setInvalidEmail(undefined);
      setInviteRole(String(BillingAccountRole.VIEWER));
    }
    setCreating(open);
  };

  // A revoked invitation row disappears while its Revoke button has the
  // focus, which falls to the page body. Move the focus to the next or
  // previous remaining Revoke button, or to the Invite button when none
  // remains.
  useLayoutEffect(() => {
    const request = revokeFocus.current;
    if (request === null) return;
    if (
      list.items.some(
        (invitation) => invitation.invitationId === request.invitationId,
      )
    ) {
      return;
    }
    revokeFocus.current = null;
    if (isHoldingFocus(document.activeElement)) return;
    const invite = invitationsSectionRef.current?.querySelector<HTMLElement>(
      ".section-header button",
    );
    adjacentRowControl(
      invitationsListRef.current,
      request.index,
      invite !== undefined && invite !== null && !invite.matches(":disabled")
        ? invite
        : null,
    )?.focus({ preventScroll: true });
  });

  return (
    <section
      className="section"
      aria-labelledby="invitations-title"
      ref={invitationsSectionRef}
    >
      <div className="section-header">
        <h2 id="invitations-title">{t("invitations.title")}</h2>
        <Button
          variant={ButtonVariant.Secondary}
          onClick={() => setCreating(true)}
        >
          {t("invitations.invite")}
        </Button>
      </div>
      <RefetchNotice error={list.refreshError} onRetry={list.refetch} />
      {revokeFailure.notice}
      {list.isPending ? (
        <Loading label={t("invitations.loading")} />
      ) : list.error ? (
        <ErrorNotice error={list.error} onRetry={list.refetch} />
      ) : list.items.length === 0 && list.isExhausted ? (
        <Empty title={t("invitations.empty")} />
      ) : (
        <>
          {list.items.length > 0 ? (
            <ul
              className="list"
              role="list"
              aria-label={t("invitations.list")}
              ref={invitationsListRef}
            >
              {list.items.map((i) => (
                <li key={i.invitationId} className="list-row">
                  <div className="list-main">
                    <span className="list-title">{i.email}</span>
                    <span className="muted">
                      {t("invitations.details", {
                        role: t(labels.role(i.role)),
                        date: formatDate(i.expireTime, lang),
                      })}
                    </span>
                  </div>
                  <Button
                    variant={ButtonVariant.Secondary}
                    size={ButtonSize.Small}
                    aria-label={`${t("invitations.revoke")} ${i.email}`}
                    pendingAnnouncement={t("common.loading")}
                    onClick={async () => {
                      const index = list.items.findIndex(
                        (invitation) =>
                          invitation.invitationId === i.invitationId,
                      );
                      revokeFocus.current = {
                        invitationId: i.invitationId,
                        index,
                      };
                      try {
                        await revoke.mutateAsync({
                          billingAccountId,
                          invitationId: i.invitationId,
                        });
                        revokeFailure.clear();
                        toast.success(
                          currentI18n.current.t("invitations.revoked"),
                        );
                      } catch (error) {
                        if (
                          revokeFocus.current?.invitationId === i.invitationId
                        ) {
                          revokeFocus.current = null;
                        }
                        revokeFailure.report(error);
                        if (
                          error instanceof ConnectError &&
                          error.code === Code.FailedPrecondition
                        ) {
                          // A continuation cannot refresh the stale first page.
                          void queryClient.refetchQueries(
                            invitationListFilters(transport, billingAccountId),
                            { cancelRefetch: true },
                          );
                        }
                      }
                    }}
                  >
                    {t("invitations.revoke")}
                  </Button>
                </li>
              ))}
            </ul>
          ) : null}
          <MorePages pages={list} />
        </>
      )}
      <FormDialog
        open={creating}
        onOpenChange={openInvite}
        title={t("invitations.invite")}
        description={t("invitations.dialog.description")}
        submitLabel={t("invitations.dialog.submit")}
        errorText={(error) =>
          error instanceof InvitationSendUnconfirmed
            ? t("invitations.unconfirmed", { email: error.email })
            : undefined
        }
        onSubmit={async () => {
          const checked = checkEmail(email);
          if (!checked.ok) {
            setInvalidEmail(email);
            return formInvalid();
          }
          setInvalidEmail(undefined);
          try {
            await create.mutateAsync({
              billingAccountId,
              email: checked.value,
              role: Number(inviteRole) as BillingAccountRole,
            });
          } catch (error) {
            if (
              error instanceof ConnectError &&
              error.code === Code.Unavailable
            ) {
              throw new InvitationSendUnconfirmed(checked.value, error);
            }
            throw error;
          }
          // The list refreshes in the mutation's `onSettled` for every
          // request; the close, reset and toast belong to this opening.
          return formSubmitted(() => {
            openInvite(false);
            toast.success(
              currentI18n.current.t("invitations.sent", {
                email: checked.value,
              }),
            );
          });
        }}
      >
        {(pending) => (
          <>
            <TextField
              label={t("invitations.dialog.email")}
              type="email"
              value={email}
              disabled={pending}
              onChange={(event) => {
                setEmail(event.target.value);
                // Clear the validation error for the previous address.
                setInvalidEmail(undefined);
              }}
              error={emailCheck?.ok === false ? emailCheck.error : undefined}
              autoFocus
              autoComplete="off"
            />
            <Select
              label={t("invitations.dialog.role")}
              value={inviteRole}
              disabled={pending}
              onValueChange={(v) => v && setInviteRole(v)}
            >
              <SelectOption value={String(BillingAccountRole.VIEWER)}>
                {t("invitations.dialog.roleViewer")}
              </SelectOption>
              <SelectOption value={String(BillingAccountRole.ADMIN)}>
                {t("invitations.dialog.roleAdmin")}
              </SelectOption>
            </Select>
          </>
        )}
      </FormDialog>
    </section>
  );
}
