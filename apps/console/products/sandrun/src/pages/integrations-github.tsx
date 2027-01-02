// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  createQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  useInfiniteQuery,
  useIsMutating,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { GitHubInstallationState } from "@delino/sandrun-protos/v1/common_pb";
import {
  type GitHubInstallation,
  GitHubService,
  type ListGitHubInstallationsResponse,
  type ListGitHubRunnerGroupsResponse,
} from "@delino/sandrun-protos/v1/github_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { useCallback, useRef, useState } from "react";
import {
  invalidateServices,
  MAX_PAGE_SIZE,
  refreshAuditEventsAfterWrite,
  resetOrganizationInfiniteList,
} from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  FormDialog,
  ListPagination,
  QueryBoundary,
  showsFullError,
  usableQueryData,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { enumLabel, formatTime, labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { externalNavigation } from "../navigation.ts";
import { can, Permission } from "../roles.ts";
import { useRouter } from "../router.tsx";

/**
 * The session-ended notice state of the GitHub section. The Integrations tab
 * filter unmounts the section while the visit goes on, so the owner of the
 * tabs holds this state and a failure that arrives after a tab change still
 * reaches the section when its tab comes back.
 */
type GitHubSectionNotice = ReturnType<typeof useActionSignInNotice>;

export function GitHubSection({
  admin,
  notice: { signInError, reportActionError },
}: {
  admin: boolean;
  notice: GitHubSectionNotice;
}) {
  const { lang, t } = useI18n();
  const { organizationId } = useOrg();
  const { isCurrentVisit, mount } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = () => invalidateServices(queryClient, GitHubService);
  const listOptions = createInfiniteQueryOptions(
    GitHubService.method.listGitHubInstallations,
    { organizationId, pageSize: MAX_PAGE_SIZE, pageToken: "" },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (page) => page.nextPageToken || undefined,
    },
  );
  const list = useInfiniteQuery(listOptions);
  // The mutation cache outlives the section, which the Integrations tab filter
  // unmounts. Match only connection attempts for this organization on the
  // current transport so the button stays pending across tab changes.
  const connectMutationKey = createConnectQueryKey({
    schema: GitHubService.method.createGitHubInstallUrl,
    input: { organizationId },
    transport,
    cardinality: "finite",
  });
  const connectFilter = { mutationKey: connectMutationKey, exact: true };
  const connecting = useIsMutating(connectFilter) > 0;
  const installUrl = useMutation(GitHubService.method.createGitHubInstallUrl, {
    mutationKey: connectMutationKey,
  });
  const [unlinking, setUnlinking] = useState<GitHubInstallation>();
  // The mutation cache survives a closed dialog and navigation, so a reopened
  // confirmation of the same installation stays locked while its request runs.
  const unlinkInput =
    unlinking === undefined
      ? undefined
      : { organizationId, installationId: unlinking.installationId };
  const unlinkMutationKey = createConnectQueryKey({
    schema: GitHubService.method.unlinkGitHubInstallation,
    input: unlinkInput,
    transport,
    cardinality: "finite",
  });
  const unlinkFilter = { mutationKey: unlinkMutationKey, exact: true };
  const unlinkPending = useIsMutating(unlinkFilter) > 0;
  const unlink = useMutation(GitHubService.method.unlinkGitHubInstallation, {
    mutationKey: unlinkMutationKey,
    onMutate: () => ({ transport, queryKey: listOptions.queryKey }),
    onSuccess: async (
      _response,
      { organizationId, installationId },
      { transport: issuingTransport, queryKey },
    ) => {
      if (!organizationId) return refresh();
      // Cancel older reads before editing the cache. Cancellation can restore
      // the pages that still contain the unlinked installation.
      await queryClient.cancelQueries({ queryKey, exact: true });
      const query = queryClient
        .getQueryCache()
        .find<InfiniteData<ListGitHubInstallationsResponse>>({ queryKey });
      if (query?.state.data) {
        const { data } = query.state;
        // Keep any list error until a successful read clears it.
        query.setState({
          data: {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              installations: page.installations.filter(
                (item) => item.installationId !== installationId,
              ),
            })),
          },
        });
      }
      await Promise.all([
        refresh(),
        resetOrganizationInfiniteList(
          queryClient,
          WorkService.method.listRequests,
          organizationId,
          issuingTransport,
        ),
        resetOrganizationInfiniteList(
          queryClient,
          WorkService.method.listRunners,
          organizationId,
          issuingTransport,
        ),
        refreshAuditEventsAfterWrite(
          queryClient,
          issuingTransport,
          organizationId,
        ),
      ]);
    },
  });
  const [grouping, setGrouping] = useState<{
    installation: GitHubInstallation;
    trigger: HTMLElement;
  }>();
  const availableInstallations = usableQueryData(list);
  const findInstallation = (
    data: InfiniteData<ListGitHubInstallationsResponse> | undefined,
    id: string,
  ) =>
    data?.pages
      .flatMap((page) => page.installations)
      .findLast((installation) => installation.installationId === id);
  // The confirmation names the installation as the latest loaded list shows
  // it, not the row snapshot taken at click time, so a renamed GitHub
  // organization never appears under its former login.
  const currentUnlinking =
    unlinking === undefined
      ? undefined
      : findInstallation(availableInstallations, unlinking.installationId);
  const canUnlink = admin && currentUnlinking !== undefined;
  // The runner group dialog receives the installation as the latest loaded
  // list shows it, not the row snapshot taken at click time, so a group that
  // another administrator set stays visible to an untouched picker.
  const currentGrouping =
    grouping === undefined
      ? undefined
      : findInstallation(
          availableInstallations,
          grouping.installation.installationId,
        );
  const canChangeGroup =
    admin && currentGrouping?.state === GitHubInstallationState.ACTIVE;
  if (unlinking !== undefined && !canUnlink) {
    setUnlinking(undefined);
  }
  if (grouping !== undefined && !canChangeGroup) {
    setGrouping(undefined);
  }
  const currentInstallation = (id: string) =>
    findInstallation(
      usableQueryData(queryClient.getQueryState(listOptions.queryKey)),
      id,
    );

  const connect = async () => {
    if (queryClient.isMutating(connectFilter) > 0) return;
    // Only the route visit decides whether the outcome still counts. A tab
    // change on the same visit unmounts this section but does not end it.
    try {
      const res = await installUrl.mutateAsync({ organizationId });
      if (isCurrentVisit()) {
        if (mount)
          sessionStorage.setItem("console.github.organization", organizationId);
        externalNavigation.assign(res.url);
      }
    } catch (error) {
      if (isCurrentVisit()) {
        reportActionError(error);
      }
    }
  };

  return (
    <section className="section" aria-labelledby="github-title">
      <div className="section-header">
        <h2 id="github-title">GitHub</h2>
        {admin ? (
          <Button
            variant={ButtonVariant.Secondary}
            onClick={() => void connect()}
            disabled={connecting}
          >
            {t("integrations.github.connect")}
          </Button>
        ) : null}
      </div>
      <p className="muted">
        {t("integrations.github.description", { label: "runs-on" })}
      </p>
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <QueryBoundary query={list} loading={t("integrations.github.loading")}>
        {(data) => {
          const installations = new Map<string, GitHubInstallation>();
          for (const page of data.pages) {
            for (const installation of page.installations) {
              installations.set(installation.installationId, installation);
            }
          }
          return installations.size === 0 ? (
            <Empty title={t("integrations.github.empty.title")}>
              {admin
                ? t("integrations.github.empty.admin")
                : t("integrations.github.empty.member")}
            </Empty>
          ) : (
            <ul
              className="list"
              aria-label={t("integrations.github.listLabel")}
            >
              {Array.from(installations.values(), (i) => (
                <li
                  key={i.installationId}
                  className="list-row github-installation-row"
                >
                  <div className="list-main">
                    <span className="list-title github-installation-title">
                      {i.githubAccountLogin} ·{" "}
                      {t(enumLabel(labels.gitHubInstallationState, i.state))}
                    </span>
                    <span className="muted github-installation-meta">
                      {t("integrations.github.runnerGroup", {
                        name:
                          i.runnerGroupName ||
                          t("integrations.github.defaultGroup"),
                      })}{" "}
                      ·{" "}
                      {t("integrations.github.linked", {
                        time: formatTime(i.createTime, lang),
                      })}
                    </span>
                  </div>
                  {admin ? (
                    <div className="list-actions">
                      {i.state === GitHubInstallationState.ACTIVE ? (
                        <Button
                          aria-label={t(
                            "integrations.github.changeGroupAction",
                            { name: i.githubAccountLogin },
                          )}
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          onClick={(event) =>
                            setGrouping({
                              installation: i,
                              trigger: event.currentTarget,
                            })
                          }
                        >
                          {t("integrations.github.changeGroup")}
                        </Button>
                      ) : null}
                      <Button
                        variant={ButtonVariant.Danger}
                        size={ButtonSize.Small}
                        onClick={() => setUnlinking(i)}
                      >
                        {t("integrations.github.unlink")}
                      </Button>
                    </div>
                  ) : null}
                </li>
              ))}
            </ul>
          );
        }}
      </QueryBoundary>
      <ListPagination query={list} />
      {canChangeGroup &&
      grouping !== undefined &&
      currentGrouping !== undefined ? (
        <RunnerGroupDialog
          installation={currentGrouping}
          canSubmit={() =>
            admin &&
            currentInstallation(grouping.installation.installationId)?.state ===
              GitHubInstallationState.ACTIVE
          }
          onClose={() => {
            const { trigger } = grouping;
            setGrouping(undefined);
            // The dialog unmounts on close. Restore focus after its modal layer is gone.
            requestAnimationFrame(() => {
              const { activeElement, body } = trigger.ownerDocument;
              if (trigger.isConnected && activeElement === body)
                trigger.focus();
            });
          }}
        />
      ) : null}
      <ConfirmDialog
        open={canUnlink}
        onOpenChange={(open) => !open && setUnlinking(undefined)}
        title={
          currentUnlinking === undefined
            ? t("integrations.github.unlinkDialog.titleUnnamed")
            : t("integrations.github.unlinkDialog.title", {
                name: currentUnlinking.githubAccountLogin,
              })
        }
        description={t("integrations.github.unlinkDialog.description")}
        confirmLabel={t("integrations.github.unlink")}
        confirmDisabled={unlinkPending}
        onConfirm={async () => {
          if (
            !admin ||
            unlinkInput === undefined ||
            queryClient.isMutating(unlinkFilter) > 0 ||
            currentInstallation(unlinkInput.installationId) === undefined
          ) {
            return;
          }
          await unlink.mutateAsync(unlinkInput);
        }}
      />
    </section>
  );
}

function RunnerGroupDialog({
  installation,
  canSubmit,
  onClose,
}: {
  installation: GitHubInstallation;
  canSubmit: () => boolean;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const groupsInput = {
    organizationId,
    installationId: installation.installationId,
  };
  const groups = useQuery(
    GitHubService.method.listGitHubRunnerGroups,
    groupsInput,
  );
  const { queryKey: groupsQueryKey } = createQueryOptions(
    GitHubService.method.listGitHubRunnerGroups,
    groupsInput,
    { transport },
  );
  const update = useMutation(GitHubService.method.updateGitHubInstallation, {
    onSuccess: (_response, { organizationId }) => {
      const refreshing = invalidateServices(queryClient, GitHubService);
      if (!organizationId) return refreshing;
      return Promise.all([
        refreshing,
        refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
      ]);
    },
    onError: (error) => {
      // The server rejects a group that no longer exists in the GitHub
      // organization as invalid_argument. The cached group list is then stale
      // for up to its stale time and still offers the dead group, so Save
      // would send it again. Refresh it without waiting: the render-time
      // check below clears the selection when the new list omits the group,
      // and the form dialog shows the rejection meanwhile.
      if (ConnectError.from(error).code === Code.InvalidArgument) {
        void invalidateServices(queryClient, GitHubService);
      }
    },
  });
  // `undefined` means the user has not touched the picker: it then follows the
  // installation's current group, so a refresh that reveals another
  // administrator's change is shown instead of being overwritten by Save. An
  // explicit choice, or `null` after the chosen group left the list, is kept.
  const [picked, setPicked] = useState<string | null>();
  const groupId =
    picked === undefined ? String(installation.githubRunnerGroupId) : picked;
  const hasFocusedPicker = useRef(false);
  const focusPicker = useCallback((field: HTMLDivElement | null) => {
    if (field === null || hasFocusedPicker.current) return;
    // Let the dialog capture its opener and focus a cached picker or the
    // refresh action of an empty list first.
    const frame = requestAnimationFrame(() => {
      if (!hasFocusedPicker.current) {
        field.querySelector<HTMLElement>('[role="combobox"], button')?.focus();
      }
    });
    return () => cancelAnimationFrame(frame);
  }, []);
  const selectedGroup = groups.data?.runnerGroups.find(
    (group) => String(group.githubRunnerGroupId) === groupId,
  );
  // An unchanged group needs no update: Save stays disabled while the picker
  // matches the installation's current group.
  const unchanged =
    selectedGroup !== undefined &&
    selectedGroup.githubRunnerGroupId === installation.githubRunnerGroupId;
  const submitDisabled =
    selectedGroup === undefined || showsFullError(groups) || unchanged;
  if (
    groupId !== null &&
    groups.data !== undefined &&
    selectedGroup === undefined
  ) {
    setPicked(null);
  }

  return (
    <FormDialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("integrations.github.groupDialog.title", {
        name: installation.githubAccountLogin,
      })}
      description={t("integrations.github.groupDialog.description")}
      submitLabel={t("common.save")}
      submitDisabled={submitDisabled}
      onSubmit={async (opening) => {
        // Validate against the latest group list in the query cache, not the
        // render-time result: a refresh can write a list without the selected
        // group before React commits it. The helper keeps the last valid list
        // through transient errors and drops it after a terminal error.
        const latestGroup = usableQueryData(
          queryClient.getQueryState<ListGitHubRunnerGroupsResponse>(
            groupsQueryKey,
          ),
        )?.runnerGroups.find(
          (group) => String(group.githubRunnerGroupId) === groupId,
        );
        if (
          !can(role, Permission.ManageIntegrations) ||
          !canSubmit() ||
          submitDisabled ||
          latestGroup === undefined ||
          latestGroup.githubRunnerGroupId === installation.githubRunnerGroupId
        ) {
          return;
        }
        await update.mutateAsync({
          organizationId,
          installationId: installation.installationId,
          githubRunnerGroupId: latestGroup.githubRunnerGroupId,
        });
        if (opening.isCurrent()) onClose();
      }}
    >
      <QueryBoundary
        query={groups}
        loading={t("integrations.github.groupDialog.loading")}
      >
        {(data) => (
          <div
            ref={focusPicker}
            onFocus={() => {
              hasFocusedPicker.current = true;
            }}
          >
            {data.runnerGroups.length === 0 ? (
              <Empty
                title={t("integrations.github.groupDialog.empty.title")}
                action={
                  <Button
                    type="button"
                    variant={ButtonVariant.Secondary}
                    pendingAnnouncement={t("common.loading")}
                    onClick={() => groups.refetch()}
                  >
                    {t("integrations.github.groupDialog.refresh")}
                  </Button>
                }
              >
                {t("integrations.github.groupDialog.empty.description")}
              </Empty>
            ) : (
              <Select
                label={t("integrations.github.groupDialog.label")}
                placeholder={t("integrations.github.groupDialog.placeholder")}
                value={selectedGroup === undefined ? null : groupId}
                onValueChange={setPicked}
              >
                {data.runnerGroups.map((g) => (
                  <SelectOption
                    key={String(g.githubRunnerGroupId)}
                    value={String(g.githubRunnerGroupId)}
                  >
                    {t(
                      g.isDefault
                        ? "integrations.github.groupDialog.defaultOption"
                        : "integrations.github.groupDialog.option",
                      { name: g.name, visibility: g.visibility },
                    )}
                  </SelectOption>
                ))}
              </Select>
            )}
          </div>
        )}
      </QueryBoundary>
    </FormDialog>
  );
}
