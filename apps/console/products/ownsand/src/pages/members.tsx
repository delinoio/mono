// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  type QueryState,
  useInfiniteQuery,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { toast } from "delino-ui/toast";
import { InvitationState, Role } from "@delino/ownsand-protos/v1/common_pb";
import {
  type Invitation,
  type ListInvitationsResponse,
  type Member,
  MemberService,
  type UpdateMemberRoleRequest,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  type GetOrganizationResponse,
  OrganizationService,
} from "@delino/ownsand-protos/v1/organization_pb";
import { useMemo, useRef, useState } from "react";
import { invalidateServices } from "../api.ts";
import { useAuth } from "../auth.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  FormDialog,
  ListNoun,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  SecretDialog,
  useActionSignInNotice,
  isTerminalError,
} from "../components/ui.tsx";
import { formatTime, labels } from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import { invitationLink } from "../../../../src/shared/invitation-secret.ts";
import { membersBoundary, useMembers } from "../members.ts";
import {
  FOLLOW_ALL_PAGES_OPTIONS,
  boundaryOf,
  cancelUncachedList,
  markContinuationRejections,
  useFollowAllPages,
} from "../pagination.ts";
import { uniqueRows } from "../../../../src/shared/pagination.ts";
import { useSecretMutation } from "../secret-mutation.ts";
import { repeatedLabels } from "../revocation.ts";
import { can, canManageMember, Permission } from "../roles.ts";
import { useRouter } from "../router.tsx";
import { enumText } from "../text.ts";

function displayName(m: Member): string {
  return m.displayName !== "" ? m.displayName : m.userId;
}

/** Route `members`: members, roles, leaving and invitations. */
export function MembersPage() {
  const { organizationId, role } = useOrg();
  const { userId } = useAuth();
  const { signInError, startAction } = useActionSignInNotice();
  const i18n = useI18n();
  const { t, lang } = i18n;
  // Feedback after an awaited request uses the language active at that time.
  const latestT = useLatestTranslate();
  const { navigate } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const latestRefresh = useRef<Promise<void> | undefined>(undefined);
  const refresh = () => {
    const started = invalidateServices(
      queryClient,
      MemberService,
      OrganizationService,
    );
    latestRefresh.current = started;
    return started;
  };
  // Read every page: a member that sorts after the first 200 would otherwise
  // be missing from the list and could not get a role change or a removal.
  const members = useMembers(organizationId);
  const collidingNames = useMemo(
    () => repeatedLabels(members.members.map(displayName)),
    [members.members],
  );
  const showUserId = (member: Member) =>
    member.displayName !== "" && collidingNames.has(member.displayName);
  const memberActionName = (member: Member) =>
    showUserId(member)
      ? `${member.displayName} (${member.userId})`
      : displayName(member);
  const pendingRoleUpdates = {
    mutationKey: [MemberService.method.updateMemberRole.name, organizationId],
    exact: true,
    status: "pending",
  } as const;
  const pendingRoleUserIds = useMutationState({
    filters: pendingRoleUpdates,
    select: ({ state }) => (state.variables as UpdateMemberRoleRequest).userId,
  });
  const updateRole = useMutation(MemberService.method.updateMemberRole, {
    mutationKey: pendingRoleUpdates.mutationKey,
    onSuccess: async () => {
      let current = refresh();
      await current;
      // Another roster refresh can cancel this one. Wait for its replacement.
      while (latestRefresh.current && latestRefresh.current !== current) {
        current = latestRefresh.current;
        await current;
      }
    },
  });
  const removeMember = useMutation(MemberService.method.removeMember, {
    onSuccess: refresh,
  });
  // Leaving has no awaited refetch: the caller no longer has access to the
  // organization, so a refetch of its member and organization queries would
  // fail with `not_found` and render that error before the navigation.
  const leave = useMutation(MemberService.method.removeMember);
  const [removingUserId, setRemovingUserId] = useState<string>();
  const [leaving, setLeaving] = useState(false);
  const canLeave = !!userId && can(role, Permission.LeaveOrganization);
  const organizationKey = createQueryOptions(
    OrganizationService.method.getOrganization,
    { organizationId },
    { transport },
  ).queryKey;

  if (!canLeave && leaving) {
    setLeaving(false);
  }

  const removing = members.members.find((m) => m.userId === removingUserId);
  const canRemove =
    removing !== undefined && canManageMember(role, userId, removing);
  const terminalMembersError = isTerminalError(members.error);
  const hasCompleteRoster =
    members.isLoaded &&
    !members.isFetching &&
    !members.isIncomplete &&
    members.error === null;
  if (
    removingUserId !== undefined &&
    (terminalMembersError ||
      (removing !== undefined ? !canRemove : hasCompleteRoster))
  ) {
    setRemovingUserId(undefined);
  }

  return (
    <>
      <PageHeader
        title={t("members.title")}
        description={t("members.description")}
        action={
          canLeave ? (
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => setLeaving(true)}
            >
              {t("members.leave")}
            </Button>
          ) : undefined
        }
      />
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <QueryBoundary
        query={membersBoundary(members)}
        loading={t("members.loading")}
      >
        {(loaded) => (
          <>
            <ul className="list" aria-label={t("members.list")}>
              {loaded.map((m) => {
                const manageable = canManageMember(role, userId, m);
                const showId = showUserId(m);
                const name = displayName(m);
                const roleLabel = t("members.roleOf", { name });
                return (
                  <li
                    key={m.userId}
                    className={manageable ? "list-row member-row" : "list-row"}
                  >
                    <div className="list-main">
                      <span className="list-title">
                        {name}
                        {m.userId === userId ? (
                          <span className="muted">
                            {` ${t("members.you")}`}
                          </span>
                        ) : null}
                      </span>
                      {showId ? (
                        <span className="muted list-record-id">
                          <code>{m.userId}</code>
                        </span>
                      ) : null}
                      <span className="muted">
                        {t("members.joined", {
                          time: formatTime(m.joinTime, lang),
                        })}
                      </span>
                    </div>
                    {manageable ? (
                      <div className="list-actions member-actions">
                        <Select
                          label={
                            showId ? (
                              <>
                                <span aria-hidden="true">{roleLabel}</span>
                                <span className="member-role-accessible-name">
                                  {t("members.roleOf", {
                                    name: memberActionName(m),
                                  })}
                                </span>
                              </>
                            ) : (
                              roleLabel
                            )
                          }
                          value={String(m.role)}
                          disabled={pendingRoleUserIds.includes(m.userId)}
                          onValueChange={async (v) => {
                            if (v === null || Number(v) === m.role) return;
                            // Check the cache before React can render the disabled selector.
                            if (
                              queryClient.isMutating({
                                ...pendingRoleUpdates,
                                predicate: ({ state }) =>
                                  (state.variables as UpdateMemberRoleRequest)
                                    .userId === m.userId,
                              })
                            )
                              return;
                            const action = startAction();
                            try {
                              await updateRole.mutateAsync({
                                organizationId,
                                userId: m.userId,
                                role: Number(v) as Role,
                              });
                              action.reportSuccess();
                              toast.success(latestT("members.roleChanged"));
                            } catch (error) {
                              action.reportActionError(error);
                            }
                          }}
                        >
                          <SelectOption value={String(Role.ADMIN)}>
                            {enumText(i18n, labels.role, Role.ADMIN)}
                          </SelectOption>
                          <SelectOption value={String(Role.MEMBER)}>
                            {enumText(i18n, labels.role, Role.MEMBER)}
                          </SelectOption>
                        </Select>
                        <Button
                          variant={ButtonVariant.Danger}
                          size={ButtonSize.Small}
                          aria-label={t("members.removeNamed", {
                            name: memberActionName(m),
                          })}
                          onClick={() => setRemovingUserId(m.userId)}
                        >
                          {t("members.remove")}
                        </Button>
                      </div>
                    ) : (
                      <span className="role">
                        {enumText(i18n, labels.role, m.role)}
                      </span>
                    )}
                  </li>
                );
              })}
            </ul>
            <MorePagesNotice noun={ListNoun.Members} pages={members} />
          </>
        )}
      </QueryBoundary>
      {can(role, Permission.ManageInvitations) ? <Invitations /> : null}
      <ConfirmDialog
        open={canRemove && !terminalMembersError}
        onOpenChange={(open) => !open && setRemovingUserId(undefined)}
        title={t("members.removeDialog.title", {
          name: removing ? memberActionName(removing) : "",
        })}
        description={t("members.removeDialog.description")}
        confirmLabel={t("members.removeDialog.confirm")}
        onConfirm={async () => {
          if (removingUserId === undefined) return false;
          const current = members.getCurrentMember(removingUserId);
          if (
            current === undefined ||
            !canManageMember(role, userId, current)
          ) {
            return false;
          }
          await removeMember.mutateAsync({
            organizationId,
            userId: current.userId,
          });
        }}
      />
      <ConfirmDialog
        open={canLeave && leaving}
        onOpenChange={setLeaving}
        title={t("members.leaveDialog.title")}
        description={t("members.leaveDialog.description")}
        confirmLabel={t("members.leave")}
        onConfirm={async (opening) => {
          // A response can reach the cache before React renders its role.
          const current =
            queryClient.getQueryData<GetOrganizationResponse>(organizationKey);
          if (
            !canLeave ||
            !can(
              current?.organization?.callerRole,
              Permission.LeaveOrganization,
            )
          ) {
            return;
          }
          await leave.mutateAsync({
            organizationId,
            userId,
          });
          // Only the opening that asked to leave redirects; after a
          // dismissal the user stays on the page they went to.
          if (opening.isCurrent()) navigate("/");
          // After the navigation decision, so a redirected user refetches
          // only the organization list at `/`. It is not awaited and runs
          // for a dismissed opening too.
          void refresh();
        }}
      />
    </>
  );
}

type InvitationListData = InfiniteData<ListInvitationsResponse>;

function pendingInvitations(data: InvitationListData | undefined) {
  return uniqueRows(
    data?.pages,
    (page) => page.invitations,
    (invitation) => invitation.invitationId,
  ).filter((invitation) => invitation.state === InvitationState.PENDING);
}

function isCompleteInvitationList(
  list: Pick<QueryState<InvitationListData>, "status" | "fetchStatus" | "data">,
): boolean {
  return (
    list.status === "success" &&
    list.fetchStatus === "idle" &&
    list.data?.pages.at(-1)?.nextPageToken === ""
  );
}

function Invitations() {
  const { organizationId } = useOrg();
  const i18n = useI18n();
  const { t, lang } = i18n;
  // The revoke toast follows an await, so it uses the language active then.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = () => invalidateServices(queryClient, MemberService);
  const listOptions = (listOrganizationId: string) => {
    const options = createInfiniteQueryOptions(
      MemberService.method.listInvitations,
      { organizationId: listOrganizationId, pageSize: 200, pageToken: "" },
      {
        transport,
        ...FOLLOW_ALL_PAGES_OPTIONS,
      },
    );
    return {
      ...options,
      queryFn: markContinuationRejections(
        options.queryFn,
        options.initialPageParam,
      ),
    };
  };
  const options = listOptions(organizationId);
  const list = useInfiniteQuery({
    ...options,
    ...FOLLOW_ALL_PAGES_OPTIONS,
  });
  const pages = useFollowAllPages(list);
  const pending = useMemo(() => pendingInvitations(list.data), [list.data]);
  const collisions = useMemo(
    () => repeatedLabels(pending.map((invitation) => invitation.secretPrefix)),
    [pending],
  );
  const create = useSecretMutation(MemberService.method.createInvitation, {
    secretOf: (res) => res.invitationSecret,
    onSuccess: ({ organizationId: submittedOrganizationId }) => {
      if (submittedOrganizationId === undefined) {
        void refresh();
        return;
      }
      void cancelUncachedList(
        queryClient,
        listOptions(submittedOrganizationId).queryKey,
      ).then(refresh);
    },
  });
  const revoke = useMutation(MemberService.method.revokeInvitation, {
    onSuccess: refresh,
  });
  const [creating, setCreating] = useState(false);
  const [inviteRole, setInviteRole] = useState(String(Role.MEMBER));
  const [link, setLink] = useState<string>();
  const [revoking, setRevoking] = useState<Invitation>();
  const revokingId =
    revoking && collisions.has(revoking.secretPrefix)
      ? ` (${revoking.invitationId})`
      : "";
  if (
    revoking !== undefined &&
    (isTerminalError(pages.error) ||
      (isCompleteInvitationList(list) &&
        !pending.some(
          ({ invitationId }) => invitationId === revoking.invitationId,
        )))
  ) {
    setRevoking(undefined);
  }

  return (
    <section className="section" aria-labelledby="invitations-title">
      <div className="section-header">
        <h2 id="invitations-title">{t("invitations.title")}</h2>
        <Button
          variant={ButtonVariant.Secondary}
          onClick={() => setCreating(true)}
        >
          {t("invitations.invite")}
        </Button>
      </div>
      <QueryBoundary
        query={boundaryOf(list, pages)}
        loading={t("invitations.loading")}
      >
        {() =>
          pending.length === 0 && !pages.isIncomplete ? (
            <Empty title={t("invitations.empty")} />
          ) : (
            <>
              {pending.length > 0 ? (
                <ul className="list" aria-label={t("invitations.list")}>
                  {pending.map((i) => {
                    const showId = collisions.has(i.secretPrefix);
                    const role = enumText(i18n, labels.role, i.role);
                    return (
                      <li key={i.invitationId} className="list-row">
                        <div className="list-main">
                          <span className="list-title">
                            {i18n.rich("invitations.rowTitle", {
                              role,
                              prefix: <code>{i.secretPrefix}…</code>,
                            })}
                          </span>
                          <span className="muted">
                            {t("invitations.expires", {
                              time: formatTime(i.expireTime, lang),
                            })}
                          </span>
                          {showId ? (
                            <span className="muted list-record-id">
                              {i18n.rich("invitations.recordId", {
                                id: <code>{i.invitationId}</code>,
                              })}
                            </span>
                          ) : null}
                        </div>
                        <Button
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          aria-label={
                            showId
                              ? t("invitations.revokeNamedWithId", {
                                  role,
                                  prefix: i.secretPrefix,
                                  id: i.invitationId,
                                })
                              : t("invitations.revokeNamed", {
                                  role,
                                  prefix: i.secretPrefix,
                                })
                          }
                          onClick={() => setRevoking(i)}
                        >
                          {t("invitations.revoke")}
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              ) : null}
              <MorePagesNotice
                noun={ListNoun.PendingInvitations}
                pages={pages}
              />
            </>
          )
        }
      </QueryBoundary>
      <ConfirmDialog
        open={revoking !== undefined}
        onOpenChange={(open) => !open && setRevoking(undefined)}
        title={t("invitations.revokeDialog.title", {
          invitation: revoking ? `${revoking.secretPrefix}…${revokingId}` : "",
        })}
        description={t("invitations.revokeDialog.description")}
        confirmLabel={t("invitations.revokeDialog.confirm")}
        onConfirm={async () => {
          if (!revoking) return false;
          // A list response can update the cache before this handler re-renders.
          const current = queryClient.getQueryState<InvitationListData>(
            options.queryKey,
          );
          if (
            isTerminalError(current?.error) ||
            (current !== undefined &&
              isCompleteInvitationList(current) &&
              !pendingInvitations(current.data).some(
                ({ invitationId }) => invitationId === revoking.invitationId,
              ))
          ) {
            setRevoking(undefined);
            return false;
          }
          await revoke.mutateAsync({
            organizationId,
            invitationId: revoking.invitationId,
          });
          toast.success(latestT("invitations.revoked"));
        }}
      />
      <FormDialog
        open={creating}
        onOpenChange={setCreating}
        title={t("invitations.invite")}
        description={t("invitations.createDialog.description")}
        submitLabel={t("invitations.createDialog.submit")}
        onSubmit={async (opening) => {
          const invitationSecret = await create.mutateAsync({
            organizationId,
            role: Number(inviteRole) as Role,
          });
          // The list refreshes either way (`onSuccess`). A request of a
          // dismissed opening neither closes the form of a later opening nor
          // shows its link; the invitation stays listed and can be revoked.
          if (!opening.isCurrent()) return;
          setCreating(false);
          setLink(invitationLink(window.location.origin, invitationSecret));
        }}
      >
        <Select
          label={t("invitations.createDialog.role")}
          value={inviteRole}
          onValueChange={(v) => v && setInviteRole(v)}
        >
          <SelectOption value={String(Role.MEMBER)}>
            {enumText(i18n, labels.role, Role.MEMBER)}
          </SelectOption>
          <SelectOption value={String(Role.ADMIN)}>
            {enumText(i18n, labels.role, Role.ADMIN)}
          </SelectOption>
        </Select>
      </FormDialog>
      <SecretDialog
        title={t("invitations.secret.title")}
        label={t("invitations.secret.label")}
        secret={link}
        onClose={() => setLink(undefined)}
      />
    </section>
  );
}
