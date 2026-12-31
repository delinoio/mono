// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  useQuery as useReactQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { toast } from "delino-ui/toast";
import { InvitationState, Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  ListInvitationsResponseSchema,
  MemberService,
} from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { collect, paginate } from "sandrun-sdk";
import {
  refreshAuditEventsAfterWrite,
  invalidateServices,
  MAX_PAGE_SIZE,
  resetWorkLists,
} from "../api.ts";
import { useAuth } from "../auth.tsx";
import { MemberListStatus } from "../components/member-list-status.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  FormDialog,
  PageHeader,
  QueryBoundary,
  SecretDialog,
  showsFullError,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { enumLabel, formatTime, labels } from "../format.ts";
import { type MessageKey, type Translate, useI18n } from "../i18n.ts";
import { invitationLink } from "../../../../src/shared/invitation-secret.ts";
import {
  currentRoster,
  displayName,
  memberIdentity,
  useMembers,
} from "../members.ts";
import { can, canManageMember, Permission } from "../roles.ts";
import { useRouter } from "../router.tsx";

function useSuccessToast(t: Translate) {
  const translateOnCompletion = useRef(t);
  useLayoutEffect(() => {
    translateOnCompletion.current = t;
  }, [t]);
  return (key: MessageKey) => toast.success(translateOnCompletion.current(key));
}

const LIST_INVITATIONS = MemberService.method.listInvitations;

/** The request of the pending invitation list of one organization. */
function invitationListInput(organizationId: string) {
  return { organizationId, pageSize: MAX_PAGE_SIZE };
}

function invitationListQueryKey(transport: Transport, organizationId: string) {
  return createQueryOptions(
    LIST_INVITATIONS,
    invitationListInput(organizationId),
    { transport },
  ).queryKey;
}

/** Route `members`: members, roles, leaving and invitations. */
export function MembersPage() {
  const { lang, t } = useI18n();
  const showSuccessToast = useSuccessToast(t);
  const { organizationId, role, currentRole } = useOrg();
  const { userId } = useAuth();
  const { navigate } = useRouter();
  const { signInError, startAction } = useActionSignInNotice();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = async () => {
    // A member removal or demotion revokes the pending invitations of that
    // member. Cancel a first invitation load that is still in flight because
    // it can return the list from before the change, and invalidation would
    // reuse that fetch. A removal and a demotion also add audit events, so
    // the cached Audit pages of this organization are stale.
    const invitationQueryKey = invitationListQueryKey(
      transport,
      organizationId,
    );
    await queryClient.cancelQueries({
      queryKey: invitationQueryKey,
      exact: true,
      fetchStatus: "fetching",
      predicate: (query) => query.state.data === undefined,
    });
    await Promise.all([
      // Refresh only this invitation list. The write can finish after the user
      // opened another organization, and a service-wide invalidation would
      // cancel and restart the invitation read in progress there.
      queryClient.invalidateQueries({
        queryKey: invitationQueryKey,
        exact: true,
      }),
      queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: MemberService.method.listMembers,
          cardinality: undefined,
        }),
      }),
      invalidateServices(queryClient, OrganizationService),
      refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
    ]);
  };
  const roster = useMembers(organizationId);
  const rosterLabelId = useId();
  const repeatedNames = useMemo(() => {
    const seen = new Set<string>();
    const repeated = new Set<string>();
    for (const member of roster.members) {
      const name = displayName(member);
      if (seen.has(name)) repeated.add(name);
      seen.add(name);
    }
    return repeated;
  }, [roster.members]);
  const updateRole = useMutation(MemberService.method.updateMemberRole, {
    onSuccess: refresh,
  });
  const removeMember = useMutation(MemberService.method.removeMember);
  // Role changes in flight, keyed by organization and member. The ref rejects
  // a repeated selection that arrives before React re-renders the disabled
  // select; the state disables the row's select until the change settles and
  // the roster refetch that its success handler awaits finishes.
  const pendingRoleChanges = useRef(new Set<string>());
  const [pendingRoleKeys, setPendingRoleKeys] = useState<ReadonlySet<string>>(
    new Set(),
  );
  const [removingUserId, setRemovingUserId] = useState<string>();
  const [leaving, setLeaving] = useState(false);
  const canLeave = !!userId && can(role, Permission.LeaveOrganization);
  if (!canLeave && leaving) {
    setLeaving(false);
  }

  const selectedMember =
    removingUserId === undefined
      ? undefined
      : roster.members.find((member) => member.userId === removingUserId);
  const removalInvalid =
    showsFullError(roster.query) ||
    !userId ||
    !can(role, Permission.ManageMembers) ||
    (selectedMember
      ? !canManageMember(role, userId, selectedMember)
      : roster.query.isSuccess && !roster.query.hasNextPage);
  if (removingUserId !== undefined && removalInvalid) {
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
      <MemberListStatus roster={roster}>
        <ul className="list" aria-label={t("members.title")}>
          {roster.members.map((m, index) => {
            const name = displayName(m);
            const repeated = repeatedNames.has(name);
            const identity = repeated ? memberIdentity(m) : name;
            const identityId = `${rosterLabelId}-member-${index}`;
            const removeLabelId = `${identityId}-remove`;
            const manageable = canManageMember(role, userId, m);
            const roleChangeKey = `${organizationId}:${m.userId}`;
            return (
              <li key={m.userId} className="list-row member-row">
                <div className="list-main">
                  <span className="list-title">
                    <span id={identityId}>{identity}</span>
                    {m.userId === userId ? (
                      <span className="muted"> {t("common.you")}</span>
                    ) : null}
                  </span>
                  <span className="muted">
                    {t("members.joined", {
                      time: formatTime(m.joinTime, lang),
                    })}
                  </span>
                </div>
                {manageable ? (
                  <div className="list-actions">
                    <Select
                      label={t("members.roleOf", { name: identity })}
                      value={String(m.role)}
                      disabled={pendingRoleKeys.has(roleChangeKey)}
                      onValueChange={async (v) => {
                        if (v === null || Number(v) === m.role) return;
                        if (pendingRoleChanges.current.has(roleChangeKey)) {
                          return;
                        }
                        pendingRoleChanges.current.add(roleChangeKey);
                        setPendingRoleKeys(new Set(pendingRoleChanges.current));
                        const action = startAction();
                        try {
                          await updateRole.mutateAsync({
                            organizationId,
                            userId: m.userId,
                            role: Number(v) as Role,
                          });
                          action.reportSuccess();
                          showSuccessToast("members.roleChanged");
                        } catch (error) {
                          action.reportError(error);
                        } finally {
                          pendingRoleChanges.current.delete(roleChangeKey);
                          setPendingRoleKeys(
                            new Set(pendingRoleChanges.current),
                          );
                        }
                      }}
                    >
                      {/* A role that this console does not offer, such as
                          one from a newer server, still needs an option.
                          Otherwise the closed select shows its number. */}
                      {m.role !== Role.ADMIN && m.role !== Role.MEMBER ? (
                        <SelectOption value={String(m.role)} disabled>
                          {t(enumLabel(labels.role, m.role))}
                        </SelectOption>
                      ) : null}
                      <SelectOption value={String(Role.ADMIN)}>
                        {t(labels.role[Role.ADMIN])}
                      </SelectOption>
                      <SelectOption value={String(Role.MEMBER)}>
                        {t(labels.role[Role.MEMBER])}
                      </SelectOption>
                    </Select>
                    <Button
                      variant={ButtonVariant.Danger}
                      size={ButtonSize.Small}
                      aria-labelledby={
                        repeated ? `${removeLabelId} ${identityId}` : undefined
                      }
                      onClick={() => setRemovingUserId(m.userId)}
                    >
                      <span id={removeLabelId}>{t("members.remove")}</span>
                    </Button>
                  </div>
                ) : (
                  <span className="role">
                    {t(enumLabel(labels.role, m.role))}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      </MemberListStatus>
      {can(role, Permission.ManageInvitations) ? (
        <Invitations startAction={startAction} />
      ) : null}
      <ConfirmDialog
        open={removingUserId !== undefined && !removalInvalid}
        onOpenChange={(open) => {
          if (!open) setRemovingUserId(undefined);
        }}
        title={t("members.removeDialog.title", {
          name: selectedMember
            ? memberIdentity(selectedMember)
            : (removingUserId ?? ""),
        })}
        description={t("members.removeDialog.description")}
        confirmLabel={t("members.removeDialog.confirm")}
        confirmDisabled={selectedMember === undefined}
        onConfirm={async () => {
          if (!selectedMember || removalInvalid) return;
          // The render that created this callback can be older than the
          // caller role and the roster in the cache. Check both the caller and
          // the target against the cache again.
          const cached = currentRoster(queryClient, roster.queryKey);
          const current = cached?.members.find(
            (member) => member.userId === selectedMember.userId,
          );
          if (!current || !canManageMember(currentRole(), userId, current)) {
            setRemovingUserId(undefined);
            return;
          }
          await removeMember.mutateAsync({
            organizationId,
            userId: current.userId,
          });
          await Promise.all([
            // The control plane ends the removed member's queued and started
            // work, so the cached Requests, Runners and Dev Sessions pages of
            // this organization no longer match the server.
            resetWorkLists(queryClient, transport, organizationId),
            refresh(),
          ]);
        }}
      />
      <ConfirmDialog
        open={canLeave && leaving}
        onOpenChange={setLeaving}
        title={t("members.leaveDialog.title")}
        description={t("members.leaveDialog.description")}
        confirmLabel={t("members.leave")}
        onConfirm={async (opening) => {
          // The cached caller role can be newer than the one of the render
          // that created this callback. Returning closes the confirmation.
          if (!canLeave || !can(currentRole(), Permission.LeaveOrganization))
            return;
          // Capture the submitting scope: the response can arrive after the
          // user opened another organization or transport.
          const submittedOrganizationId = organizationId;
          const submittedTransport = transport;
          await removeMember.mutateAsync({
            organizationId: submittedOrganizationId,
            userId,
          });
          // The control plane ends the leaving member's queued and started
          // work, so reset the cached work lists of the submitting scope
          // before any navigation and also when the user has moved on.
          const reset = resetWorkLists(
            queryClient,
            submittedTransport,
            submittedOrganizationId,
          );
          // Refreshing the old route can unmount the confirmation.
          if (opening.isCurrent()) navigate("/");
          await Promise.all([reset, refresh()]);
        }}
      />
    </>
  );
}

function Invitations({
  startAction,
}: {
  startAction: ReturnType<typeof useActionSignInNotice>["startAction"];
}) {
  const { lang, t, rich } = useI18n();
  const showSuccessToast = useSuccessToast(t);
  const { organizationId } = useOrg();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const method = LIST_INVITATIONS;
  const input = invitationListInput(organizationId);
  const query = createQueryOptions(method, input, { transport });
  const list = useReactQuery({
    ...query,
    queryFn: async ({ signal }) => {
      const invitations = await collect(
        paginate(
          method.input,
          (request, options) =>
            callUnaryMethod(transport, method, request, options),
          input,
          (page) => page.invitations,
          { signal },
        ),
      );
      return create(ListInvitationsResponseSchema, { invitations });
    },
  });
  const refresh = async () => {
    // A write can finish while the first load is still paging.
    await queryClient.cancelQueries({ queryKey: query.queryKey, exact: true });
    // Invitation creation and revocation also add audit events.
    await Promise.all([
      invalidateServices(queryClient, MemberService),
      refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
    ]);
  };
  const revoke = useMutation(MemberService.method.revokeInvitation, {
    onSuccess: refresh,
  });
  const [creating, setCreating] = useState(false);
  const [inviteRole, setInviteRole] = useState(String(Role.MEMBER));
  const [link, setLink] = useState<string>();

  return (
    <section className="section" aria-labelledby="invitations-title">
      <div className="section-header">
        <h2 id="invitations-title">{t("members.invitations.title")}</h2>
        <Button
          variant={ButtonVariant.Secondary}
          onClick={() => setCreating(true)}
        >
          {t("members.invitations.invite")}
        </Button>
      </div>
      <QueryBoundary query={list} loading={t("members.invitations.loading")}>
        {(data) => {
          const pending = data.invitations.filter(
            (i) => i.state === InvitationState.PENDING,
          );
          return pending.length === 0 ? (
            <Empty title={t("members.invitations.empty")} />
          ) : (
            <ul
              className="list"
              aria-label={t("members.invitations.pendingLabel")}
            >
              {pending.map((i) => (
                <li key={i.invitationId} className="list-row">
                  <div className="list-main">
                    <span className="list-title">
                      {rich("members.invitations.item", {
                        role: t(enumLabel(labels.role, i.role)),
                        prefix: <code>{i.secretPrefix}…</code>,
                      })}
                    </span>
                    <span className="muted">
                      {t("members.invitations.expires", {
                        time: formatTime(i.expireTime, lang),
                      })}
                    </span>
                  </div>
                  <Button
                    variant={ButtonVariant.Secondary}
                    size={ButtonSize.Small}
                    pendingAnnouncement={t("common.loading")}
                    onClick={async () => {
                      const action = startAction();
                      try {
                        await revoke.mutateAsync({
                          organizationId,
                          invitationId: i.invitationId,
                        });
                        action.reportSuccess();
                        showSuccessToast("members.invitations.revoked");
                      } catch (error) {
                        action.reportError(error);
                        if (
                          error instanceof ConnectError &&
                          error.code === Code.FailedPrecondition
                        ) {
                          const filter = {
                            queryKey: query.queryKey,
                            exact: true,
                          };
                          await queryClient.cancelQueries(filter);
                          await queryClient.invalidateQueries(filter);
                        }
                      }
                    }}
                  >
                    {t("members.invitations.revoke")}
                  </Button>
                </li>
              ))}
            </ul>
          );
        }}
      </QueryBoundary>
      <FormDialog
        open={creating}
        onOpenChange={setCreating}
        title={t("members.invitations.invite")}
        description={t("members.invitations.createDialog.description")}
        submitLabel={t("members.invitations.createDialog.submit")}
        onSubmit={async (opening) => {
          const res = await callUnaryMethod(
            transport,
            MemberService.method.createInvitation,
            { organizationId, role: Number(inviteRole) as Role },
          );
          void refresh();
          if (!opening.isCurrent()) return;
          setCreating(false);
          setLink(invitationLink(window.location.origin, res.invitationSecret));
        }}
      >
        <Select
          label={t("members.invitations.createDialog.role")}
          value={inviteRole}
          onValueChange={(v) => v && setInviteRole(v)}
        >
          <SelectOption value={String(Role.MEMBER)}>
            {t(labels.role[Role.MEMBER])}
          </SelectOption>
          <SelectOption value={String(Role.ADMIN)}>
            {t(labels.role[Role.ADMIN])}
          </SelectOption>
        </Select>
      </FormDialog>
      <SecretDialog
        title={t("members.invitations.secretDialog.title")}
        label={t("members.invitations.secretDialog.label")}
        secret={link}
        onClose={() => setLink(undefined)}
      />
    </section>
  );
}
