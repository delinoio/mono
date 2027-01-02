// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  useIsMutating,
  useQuery as useReactQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import {
  AgentVersionPolicyMode,
  Role,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type AgentVersionPolicy,
  DeviceService,
  type GetAgentVersionPolicyResponse,
  GetAgentVersionPolicyResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { type RefObject, useEffect, useMemo, useRef, useState } from "react";
import { useMediaQuery } from "../../../../src/shared/use-media-query.ts";
import { invalidateServices } from "../api.ts";
import { focusPageHeading } from "../components/focus.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  ErrorNotice,
  ListNoun,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  useActionSignInNotice,
  isTerminalError,
} from "../components/ui.tsx";
import { formatTime, labels } from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import { membersBoundary, useMembers } from "../members.ts";
import { distinctLabels } from "../revocation.ts";
import { can, Permission } from "../roles.ts";
import { RouteId, routePath, useRouter } from "../router.tsx";
import { enumText } from "../text.ts";
import { BillingSection } from "./billing-settings.tsx";

const MODES = [
  AgentVersionPolicyMode.FOLLOW_DEFAULT,
  AgentVersionPolicyMode.PIN,
  AgentVersionPolicyMode.HOLD,
] as const;

// Widest viewport that stacks the update modes. The longest localized labels
// (German) need over 300 px side by side, which does not fit a 320 px screen.
const NARROW_MODES_QUERY = "(max-width: 480px)";

// Widest viewport that stacks the Settings tabs. Long localized labels
// (German) need over 450 px side by side.
const NARROW_TABS_QUERY = "(max-width: 560px)";

enum SettingsTab {
  General = "general",
  Billing = "billing",
  Danger = "danger",
}

function settingsTabFromSearch(
  search: string,
  canBilling: boolean,
  canDanger: boolean,
): SettingsTab {
  const param = new URLSearchParams(search).get("tab");
  if (param === SettingsTab.Billing && canBilling) return SettingsTab.Billing;
  if (param === SettingsTab.Danger && canDanger) return SettingsTab.Danger;
  return SettingsTab.General;
}

/**
 * Route `settings`: the agent version policy (read for members, changed by
 * admins), billing (owner and admins; linking by the owner), ownership
 * transfer and organization deletion (owner).
 */
export function SettingsPage() {
  const { organizationId, name, role } = useOrg();
  const { search, navigate, mount } = useRouter();
  const i18n = useI18n();
  const { t } = i18n;
  const canViewBilling = can(role, Permission.ViewBilling);
  const canTransfer = !mount && can(role, Permission.TransferOwnership);
  const narrowTabs = useMediaQuery(NARROW_TABS_QUERY);
  const effectiveTab = settingsTabFromSearch(
    search,
    canViewBilling,
    canTransfer,
  );
  // Set while a confirmed ownership transfer is under way. The role refresh
  // can remove the owner section, with its open dialog, before the dialog
  // reports that it closed, so the dialog cannot restore the focus. This
  // page survives the refresh and does it when the section is gone.
  const transferConfirmed = useRef(false);
  // The policy form is one section of this page, so the page holds its unsaved
  // values and its pending save. A switch to another section keeps them.
  const policyForm = useAgentPolicyForm();
  useEffect(() => {
    if (canTransfer || !transferConfirmed.current) return;
    transferConfirmed.current = false;
    focusPageHeading();
  }, [canTransfer]);
  // A section change unmounts the previous section with any dialog that it has
  // open. Browser Back and Forward change the section without a new route
  // visit, so neither the dialog nor the router restores the focus. A focus
  // that survived, such as on the section control, stays.
  const shownTab = useRef(effectiveTab);
  useEffect(() => {
    if (shownTab.current === effectiveTab) return;
    shownTab.current = effectiveTab;
    focusPageHeading();
  }, [effectiveTab]);
  // The copy toast follows the clipboard write, so it uses the language active then.
  const latestT = useLatestTranslate();
  const copyOrgId = async () => {
    try {
      await navigator.clipboard.writeText(organizationId);
      toast.success(latestT("secret.copied"));
    } catch {
      toast.error(latestT("secret.copyFailed"));
    }
  };
  return (
    <>
      <PageHeader
        title={t("settings.title")}
        description={t("settings.description")}
      />
      {canViewBilling || canTransfer ? (
        <div className="subnav-bar">
          <SegmentedControl
            className="subnav-control"
            orientation={narrowTabs ? "vertical" : "horizontal"}
            aria-label={t("settings.tabs.label")}
            value={effectiveTab}
            onValueChange={(next) => {
              if (
                next === SettingsTab.General ||
                next === SettingsTab.Billing ||
                next === SettingsTab.Danger
              ) {
                const base = routePath({
                  id: RouteId.Settings,
                  organizationId,
                });
                const params = new URLSearchParams(search);
                if (next === SettingsTab.General) {
                  params.delete("tab");
                } else {
                  params.set("tab", next);
                }
                const query = params.toString();
                navigate(query ? `${base}?${query}` : base, { replace: true });
              }
            }}
          >
            <SegmentedControlItem value={SettingsTab.General}>
              {t("settings.tabs.general")}
            </SegmentedControlItem>
            {canViewBilling ? (
              <SegmentedControlItem value={SettingsTab.Billing}>
                {t("settings.tabs.billing")}
              </SegmentedControlItem>
            ) : null}
            {canTransfer ? (
              <SegmentedControlItem value={SettingsTab.Danger}>
                {t("settings.tabs.danger")}
              </SegmentedControlItem>
            ) : null}
          </SegmentedControl>
        </div>
      ) : null}
      {effectiveTab === SettingsTab.General ? (
        <>
          <dl className="details">
            <Detail term={t("settings.organization")}>{name}</Detail>
            <Detail term={t("settings.organizationId")}>
              <span className="list-title-row">
                <code>{organizationId}</code>
                <Button
                  type="button"
                  variant={ButtonVariant.Secondary}
                  onClick={copyOrgId}
                >
                  {t("secret.copy")}
                </Button>
              </span>
            </Detail>
            <Detail term={t("settings.yourRole")}>
              {enumText(i18n, labels.role, role)}
            </Detail>
          </dl>
          <AgentPolicy form={policyForm} />
        </>
      ) : effectiveTab === SettingsTab.Billing && canViewBilling ? (
        <BillingSection />
      ) : canTransfer ? (
        <OwnerActions transferConfirmed={transferConfirmed} />
      ) : null}
    </>
  );
}

/**
 * The newer of two agent version policies of the same organization. A policy
 * response without a revision cannot be ordered and replaces the cached
 * policy. A read that arrives with a smaller revision than the cached policy
 * keeps the cached policy, so a readback that began before or raced with a
 * save cannot revert the confirmed policy.
 */
function keepNewerPolicy(
  incoming: AgentVersionPolicy | undefined,
  current: AgentVersionPolicy | undefined,
): AgentVersionPolicy | undefined {
  if (incoming === undefined || current === undefined) return incoming;
  if (incoming.revision === undefined || current.revision === undefined) {
    return incoming;
  }
  return current.revision > incoming.revision ? current : incoming;
}

/** The values that the user changed and did not save yet. */
interface PolicyDraft {
  mode?: AgentVersionPolicyMode;
  version?: string;
}

// The control plane's limit for a pinned agent version, in UTF-8 bytes.
const MAX_PINNED_VERSION_BYTES = 64;
// The control plane rejects any of these characters in a pinned version.
const PINNED_VERSION_WHITESPACE = /[ \t\r\n]/;

enum PinnedVersionError {
  Required = "required",
  TooLong = "tooLong",
  Whitespace = "whitespace",
}

/** The validation error of a trimmed pinned version, if any. */
function pinnedVersionError(version: string): PinnedVersionError | null {
  if (version === "") return PinnedVersionError.Required;
  if (new TextEncoder().encode(version).byteLength > MAX_PINNED_VERSION_BYTES) {
    return PinnedVersionError.TooLong;
  }
  if (PINNED_VERSION_WHITESPACE.test(version)) {
    return PinnedVersionError.Whitespace;
  }
  return null;
}

/**
 * The unsaved values and the save state of the agent version policy form. They
 * live as long as the component that calls this hook: the Settings page, so
 * they are dropped when the user leaves Settings or the organization.
 */
function useAgentPolicyForm() {
  const { organizationId, role } = useOrg();
  const editable = can(role, Permission.ChangeAgentVersionPolicy);
  const { signInError, startAction } = useActionSignInNotice();
  // Feedback after an awaited request uses the language active at that time.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  // Identifies a policy save of one organization in the shared mutation
  // cache, so the form stays locked when Settings unmounts and mounts again
  // during the save and its readback.
  const pendingKey = [
    DeviceService.method.updateAgentVersionPolicy.name,
    organizationId,
  ] as const;
  const update = useMutation(DeviceService.method.updateAgentVersionPolicy, {
    mutationKey: pendingKey,
    onSuccess: ({ policy }, { organizationId }) => {
      if (policy?.revision !== undefined) {
        // Use the confirmed policy if the readback fails, unless the cache
        // already holds a newer one. A delayed response must not replace a
        // policy that a refresh or another save has cached since.
        const key = createConnectQueryKey({
          schema: DeviceService.method.getAgentVersionPolicy,
          input: { organizationId },
          transport,
          cardinality: "finite",
        });
        queryClient.setQueryData<GetAgentVersionPolicyResponse>(
          key,
          (cached) => {
            const keep = keepNewerPolicy(policy, cached?.policy);
            return keep === cached?.policy
              ? cached
              : create(GetAgentVersionPolicyResponseSchema, { policy: keep });
          },
        );
      }
      return invalidateServices(queryClient, DeviceService);
    },
  });
  const pendingSave =
    useIsMutating({
      mutationKey: pendingKey,
      exact: true,
    }) > 0;
  const [draft, setDraft] = useState<PolicyDraft>({});
  const [versionError, setVersionError] = useState<PinnedVersionError | null>(
    null,
  );
  // The mutation stays pending through the readback. The fields stay disabled
  // until the submitted draft is cleared. `pendingSave` reads the shared
  // mutation cache, so the same organization stays disabled when Settings
  // unmounts during the save and mounts again after navigating back. `saving`
  // and the cache check in `save` are the synchronous guards for a second
  // submission in the same tick, before React disables the button, and after
  // a remount during the save.
  const saving = useRef(false);
  const pending = update.isPending || pendingSave;
  // A save with an invalid pinned version asks the form to focus its invalid
  // field. The ref makes the request one-shot, so a form that mounts later
  // (a switch back to this section) does not take the focus. The counter
  // renders the form again when a repeated attempt leaves the state as it is.
  const focusInvalidField = useRef(false);
  const [focusRequest, setFocusRequest] = useState(0);
  // A form that became read-only (the role lost the permission) shows the
  // saved policy, never an unsaved edit. Discard the edit, so regaining edit
  // access starts from the saved policy. A save in flight settles its own
  // draft first.
  if (
    !editable &&
    !pending &&
    (versionError !== null ||
      draft.mode !== undefined ||
      draft.version !== undefined)
  ) {
    setDraft({});
    setVersionError(null);
  }

  const save = async (
    mode: AgentVersionPolicyMode,
    pinnedVersion: string,
  ): Promise<void> => {
    if (
      saving.current ||
      queryClient.isMutating({ mutationKey: pendingKey, exact: true }) > 0
    ) {
      return;
    }
    const isPin = mode === AgentVersionPolicyMode.PIN;
    const error = isPin ? pinnedVersionError(pinnedVersion) : null;
    if (error !== null) {
      setVersionError(error);
      focusInvalidField.current = true;
      setFocusRequest((request) => request + 1);
      return;
    }
    saving.current = true;
    const action = startAction();
    try {
      await update.mutateAsync({
        organizationId,
        mode,
        pinnedVersion: isPin ? pinnedVersion : "",
      });
      action.reportSuccess();
      setDraft({});
      setVersionError(null);
      toast.success(latestT("agentPolicy.saved"));
    } catch (error) {
      // The draft stays as the user left it and the form is usable again.
      action.reportActionError(error);
    } finally {
      saving.current = false;
    }
  };

  return {
    draft,
    editable,
    focusInvalidField,
    focusRequest,
    editDraft(change: PolicyDraft) {
      setDraft((draft) => ({ ...draft, ...change }));
      if (change.version !== undefined) setVersionError(null);
    },
    versionError,
    pending,
    signInError,
    save,
  };
}

function AgentPolicy({
  form,
}: {
  form: ReturnType<typeof useAgentPolicyForm>;
}) {
  const { organizationId } = useOrg();
  const i18n = useI18n();
  const { t, lang } = i18n;
  const transport = useTransport();
  const policyOptions = createQueryOptions(
    DeviceService.method.getAgentVersionPolicy,
    { organizationId },
    { transport },
  );
  const policy = useReactQuery({
    ...policyOptions,
    // A policy read that began before a save committed can reach the cache
    // after the console cached the confirmed policy. Compare the revision
    // where the reply is written and keep the newer cached policy.
    structuralSharing: (previous, next) => {
      const read = next as GetAgentVersionPolicyResponse;
      const cached = previous as GetAgentVersionPolicyResponse | undefined;
      const keep = keepNewerPolicy(read.policy, cached?.policy);
      return policyOptions.structuralSharing(
        previous,
        keep === read.policy
          ? read
          : create(GetAgentVersionPolicyResponseSchema, { policy: keep }),
      );
    },
  });
  const {
    editable,
    editDraft,
    focusInvalidField,
    focusRequest,
    versionError,
    pending,
    signInError,
  } = form;
  const narrowModes = useMediaQuery(NARROW_MODES_QUERY);

  // A save with an invalid pinned version moves the focus to the invalid
  // field, so the message is announced with it. Only that save moves the
  // focus, not a later render.
  const formElement = useRef<HTMLFormElement>(null);
  useEffect(() => {
    if (!focusInvalidField.current) return;
    focusInvalidField.current = false;
    formElement.current
      ?.querySelector<HTMLElement>('[aria-invalid="true"]')
      ?.focus();
  }, [focusInvalidField, focusRequest]);

  return (
    <section className="section" aria-labelledby="policy-title">
      <h2 id="policy-title">{t("agentPolicy.title")}</h2>
      <p className="muted">{t("agentPolicy.description")}</p>
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <QueryBoundary query={policy} loading={t("agentPolicy.loading")}>
        {({ policy: current }) => {
          if (!current) {
            return (
              <p className="muted" role="status">
                {t("agentPolicy.unavailable")}
              </p>
            );
          }

          // Ignore unsaved edits in the render before a role change clears them.
          const draft = editable ? form.draft : {};
          const mode =
            draft.mode ??
            (current.mode || AgentVersionPolicyMode.FOLLOW_DEFAULT);
          const version = draft.version ?? current.pinnedVersion;
          // The control plane rejects only ASCII space, tab, CR and LF in a
          // pin. Trim only those at the edges so accepted stored pins, such
          // as ones with U+00A0, reach the server unchanged.
          const pinnedVersion = version.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "");
          const isPin = mode === AgentVersionPolicyMode.PIN;
          let pinError: string | undefined;
          if (
            versionError !== null &&
            pinnedVersionError(pinnedVersion) === versionError
          ) {
            switch (versionError) {
              case PinnedVersionError.Required:
                pinError = t("agentPolicy.versionRequired", {
                  example: "1.4.2",
                });
                break;
              case PinnedVersionError.TooLong:
                pinError = t("agentPolicy.versionTooLong");
                break;
              case PinnedVersionError.Whitespace:
                pinError = t("agentPolicy.versionWhitespace");
                break;
            }
          }

          return (
            <form
              className="form"
              onSubmit={(event) => {
                event.preventDefault();
                void form.save(mode, pinnedVersion);
              }}
              ref={formElement}
            >
              <SegmentedControl
                className="mode-control"
                orientation={narrowModes ? "vertical" : "horizontal"}
                aria-label={t("agentPolicy.mode")}
                value={String(mode)}
                onValueChange={(value) => {
                  const selectedMode = MODES.find(
                    (candidate) => String(candidate) === value,
                  );
                  if (selectedMode !== undefined) {
                    editDraft({ mode: selectedMode });
                  }
                }}
                disabled={!editable || pending}
              >
                {MODES.map((m) => (
                  <SegmentedControlItem key={m} value={String(m)}>
                    {enumText(i18n, labels.policyMode, m)}
                  </SegmentedControlItem>
                ))}
              </SegmentedControl>
              {isPin ? (
                <TextField
                  label={t("agentPolicy.pinnedVersion")}
                  value={version}
                  onValueChange={(version) => editDraft({ version })}
                  error={pinError}
                  disabled={!editable || pending}
                />
              ) : null}
              {current.updateTime ? (
                <p className="muted">
                  {t("agentPolicy.lastChanged", {
                    time: formatTime(current.updateTime, lang),
                  })}
                </p>
              ) : null}
              {editable ? (
                <div className="actions">
                  <Button type="submit" disabled={pending}>
                    {t("agentPolicy.save")}
                  </Button>
                </div>
              ) : (
                <p className="muted">{t("agentPolicy.adminsOnly")}</p>
              )}
            </form>
          );
        }}
      </QueryBoundary>
    </section>
  );
}

function OwnerActions({
  transferConfirmed,
}: {
  transferConfirmed: RefObject<boolean>;
}) {
  const { organizationId, name } = useOrg();
  const { t } = useI18n();
  const { navigate } = useRouter();
  const queryClient = useQueryClient();
  // Read every page: the new owner can be a member that sorts after the
  // first 200.
  const members = useMembers(organizationId);
  const transfer = useMutation(OrganizationService.method.transferOwnership, {
    onSuccess: () =>
      invalidateServices(
        queryClient,
        OrganizationService,
        MemberService,
        BillingService,
      ),
  });
  // No `onSuccess` refetch: a refetch of the deleted organization's queries
  // fails with `not_found` and would render that error before the
  // navigation. The confirmation refreshes the cache after it navigates.
  const remove = useMutation(OrganizationService.method.deleteOrganization);
  const [target, setTarget] = useState<string | null>(null);
  const [confirmTransfer, setConfirmTransfer] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const terminalMembersError = isTerminalError(members.error);
  const candidates = useMemo(() => {
    const eligible = members.members
      .filter(({ role }) => role !== Role.OWNER)
      .map(({ displayName, userId }) => ({
        userId,
        name: displayName || userId,
      }));
    const finalLabels = distinctLabels(
      eligible.map(({ userId, name }) => ({ id: userId, label: name })),
    );
    return eligible.map(({ userId }) => ({
      userId,
      label: finalLabels.get(userId) ?? userId,
    }));
  }, [members.members]);
  const selectedMember = candidates.find((m) => m.userId === target);
  const hasCompleteRoster =
    members.isLoaded &&
    !members.isFetching &&
    !members.isIncomplete &&
    members.error === null;
  if (
    target !== null &&
    (terminalMembersError ||
      (hasCompleteRoster && selectedMember === undefined))
  ) {
    // A partial refresh can move the selected member to a page still loading.
    setTarget(null);
    setConfirmTransfer(false);
  }

  return (
    <>
      <section className="section" aria-labelledby="transfer-title">
        <h2 id="transfer-title">{t("ownership.title")}</h2>
        <p className="muted">{t("ownership.description")}</p>
        <QueryBoundary
          query={membersBoundary(members)}
          loading={t("members.loading")}
        >
          {() => (
            <>
              <div className="inline-form">
                <Select
                  label={t("ownership.newOwner")}
                  placeholder={t("ownership.chooseMember")}
                  value={selectedMember?.userId ?? null}
                  onValueChange={(userId) => {
                    setTarget(userId);
                    setConfirmTransfer(false);
                  }}
                >
                  {candidates.map((m) => (
                    <SelectOption key={m.userId} value={m.userId}>
                      {m.label}
                    </SelectOption>
                  ))}
                </Select>
                <Button
                  variant={ButtonVariant.Secondary}
                  disabled={selectedMember === undefined}
                  onClick={() => setConfirmTransfer(true)}
                >
                  {t("ownership.transfer")}
                </Button>
              </div>
              <MorePagesNotice noun={ListNoun.Members} pages={members} />
            </>
          )}
        </QueryBoundary>
      </section>
      <section className="section danger-zone" aria-labelledby="delete-title">
        <div className="danger-zone-row">
          <div className="danger-zone-copy">
            <h2 id="delete-title">{t("deleteOrganization.title")}</h2>
            <p className="muted">{t("deleteOrganization.description")}</p>
          </div>
          <Button
            variant={ButtonVariant.Danger}
            onClick={() => setConfirmDelete(true)}
          >
            {t("deleteOrganization.title")}
          </Button>
        </div>
      </section>
      <ConfirmDialog
        open={
          confirmTransfer &&
          !terminalMembersError &&
          selectedMember !== undefined
        }
        onOpenChange={setConfirmTransfer}
        title={
          selectedMember === undefined
            ? t("ownership.title")
            : t("ownership.dialog.title", {
                name: selectedMember.label,
              })
        }
        description={t("ownership.dialog.description")}
        confirmLabel={t("ownership.title")}
        onConfirm={async () => {
          if (target === null) return false;
          // A roster response can update the cache before React renders the
          // open confirmation, so resolve the target from the current cache.
          // A terminal error or a removed or owner member retires the
          // confirmation without a request.
          const current = members.getCurrentMember(target);
          if (current === undefined || current.role === Role.OWNER) {
            setTarget(null);
            setConfirmTransfer(false);
            return false;
          }
          transferConfirmed.current = true;
          try {
            await transfer.mutateAsync({
              organizationId,
              userId: current.userId,
            });
          } catch (error) {
            // A failed transfer keeps the owner section and its focus.
            transferConfirmed.current = false;
            throw error;
          }
        }}
      />
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t("deleteOrganization.dialog.title", { name })}
        description={t("deleteOrganization.dialog.description")}
        confirmLabel={t("deleteOrganization.title")}
        onConfirm={async (opening) => {
          await remove.mutateAsync({ organizationId });
          // Only the opening that asked for the deletion redirects; after a
          // dismissal the user stays on the page they went to. The refresh
          // runs either way, after the navigation decision, so a redirected
          // user does not refetch the deleted organization's queries.
          if (opening.isCurrent()) navigate("/");
          void invalidateServices(queryClient, OrganizationService);
        }}
      />
    </>
  );
}
