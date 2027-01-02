// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  createInfiniteQueryOptions,
  TransportProvider,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { TextField } from "delino-ui/text-field";
import { ApiKeyState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type ApiKey,
  ApiKeyService,
  type ListApiKeysResponse,
} from "@delino/ownsand-protos/v1/api_key_pb";
import { useMemo, useState } from "react";
import { invalidateServices } from "../api.ts";
import { useOpenerRemovalFocus } from "../components/focus.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  FormDialog,
  ListNoun,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  SecretDialog,
  isTerminalError,
  showsFullError,
} from "../components/ui.tsx";
import { formatTime, labels } from "../format.ts";
import { isDisplayNameTooLong, MAX_DISPLAY_NAME_BYTES } from "../forms.ts";
import { useI18n } from "../i18n.ts";
import {
  FOLLOW_ALL_PAGES_OPTIONS,
  boundaryOf,
  cancelUncachedList,
  markContinuationRejections,
  useFollowAllPages,
} from "../pagination.ts";
import { uniqueRows } from "../../../../src/shared/pagination.ts";
import { can, Permission } from "../roles.ts";
import { useRouter } from "../router.tsx";
import { useSecretMutation } from "../secret-mutation.ts";
import { enumText, type MessageKey, type Text } from "../text.ts";

enum KeyFilter {
  All = "all",
  Active = "active",
}

/** The name field error as data, so it follows the current language. */
interface NameError {
  key: MessageKey;
  values?: Parameters<Text["t"]>[1];
}

enum KeyScope {
  Personal = "personal",
  Organization = "organization",
}

function keyRows(data: InfiniteData<ListApiKeysResponse> | undefined) {
  return uniqueRows(
    data?.pages,
    (page) => page.apiKeys,
    (key) => key.apiKeyId,
  );
}

function isKeyInactive(keys: readonly ApiKey[], apiKeyId: string): boolean {
  return keys.some(
    (key) => key.apiKeyId === apiKeyId && key.state !== ApiKeyState.ACTIVE,
  );
}

// Connect Query keys lists by transport. Reuse the personal wrapper across
// visits so a pending creation can cancel a later visit's uncached read.
const personalKeyTransports = new WeakMap<Transport, Transport>();

function personalKeyTransport(base: Transport): Transport {
  const cached = personalKeyTransports.get(base);
  if (cached) return cached;

  const personal: Transport = {
    unary(method, signal, timeout, headers, input, context) {
      const requestHeaders = new Headers(headers);
      if (method.parent === ApiKeyService) {
        requestHeaders.set("Delino-Key-Scope", KeyScope.Personal);
      }
      return base.unary(
        method,
        signal,
        timeout,
        requestHeaders,
        input,
        context,
      );
    },
    stream: (method, ...args) => base.stream(method, ...args),
  };
  personalKeyTransports.set(base, personal);
  return personal;
}

export function ApiKeysPage() {
  const { mount } = useRouter();
  const { role } = useOrg();
  const { t } = useI18n();
  const base = useTransport();
  const [selection, setSelection] = useState(KeyScope.Organization);
  const [creatingScope, setCreatingScope] = useState<KeyScope | null>(null);
  const admin = can(role, Permission.ManageApiKeys);
  const scope = !mount
    ? KeyScope.Organization
    : admin
      ? selection
      : KeyScope.Personal;
  // A scope change retires the create dialog of the previous scope. Without
  // this reset, returning to the old scope would make `creatingScope === scope`
  // true again and reopen the dialog without a new request.
  if (creatingScope !== null && creatingScope !== scope) {
    setCreatingScope(null);
  }
  const creating = creatingScope === scope;
  const onCreatingChange = (open: boolean) =>
    setCreatingScope(open ? scope : null);

  return (
    <>
      <PageHeader
        title={t(
          scope === KeyScope.Personal ? "apiKeys.personal" : "apiKeys.title",
        )}
        description={t("apiKeys.description")}
        action={
          <Button onClick={() => setCreatingScope(scope)}>
            {t("apiKeys.create")}
          </Button>
        }
      />
      {mount && admin ? (
        <div className="subnav-bar">
          <SegmentedControl
            className="subnav-control"
            aria-label={t("apiKeys.title")}
            value={scope}
            onValueChange={(value) => {
              if (
                value === KeyScope.Organization ||
                value === KeyScope.Personal
              ) {
                setSelection(value);
              }
            }}
          >
            <SegmentedControlItem value={KeyScope.Organization}>
              {t("settings.organization")}
            </SegmentedControlItem>
            <SegmentedControlItem value={KeyScope.Personal}>
              {t("apiKeys.personal")}
            </SegmentedControlItem>
          </SegmentedControl>
        </div>
      ) : null}
      {mount ? (
        <TransportProvider
          transport={
            scope === KeyScope.Personal ? personalKeyTransport(base) : base
          }
        >
          <KeyList
            key={scope}
            scope={scope}
            creating={creating}
            onCreatingChange={onCreatingChange}
          />
        </TransportProvider>
      ) : (
        <KeyList
          scope={scope}
          creating={creating}
          onCreatingChange={onCreatingChange}
        />
      )}
    </>
  );
}

function KeyList({
  scope,
  creating,
  onCreatingChange,
}: {
  scope: KeyScope;
  creating: boolean;
  onCreatingChange: (open: boolean) => void;
}) {
  const { organizationId } = useOrg();
  const [filter, setFilter] = useState<KeyFilter>(KeyFilter.All);
  const i18n = useI18n();
  const { t, lang } = i18n;
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = () => invalidateServices(queryClient, ApiKeyService);
  // The control plane lists keys in ascending ID order, so a new key is on the
  // last page. Read every page, or it could not be revoked from here.
  const listOptions = (listOrganizationId: string) => {
    const options = createInfiniteQueryOptions(
      ApiKeyService.method.listApiKeys,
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
  const list = useInfiniteQuery({
    ...listOptions(organizationId),
    ...FOLLOW_ALL_PAGES_OPTIONS,
  });
  const pages = useFollowAllPages(list);
  const { apiKeys, collidingIds } = useMemo(() => {
    const apiKeys = keyRows(list.data);
    const firstIdByNameAndPrefix = new Map<string, string>();
    const collidingIds = new Set<string>();
    for (const key of apiKeys) {
      if (key.state !== ApiKeyState.ACTIVE) continue;
      // Compare the rendered name: the row text and the accessible names
      // collapse runs of whitespace and show canonically equivalent Unicode
      // spellings the same way, so names that differ only in interior spacing
      // or Unicode composition look identical.
      const nameAndPrefix = JSON.stringify([
        key.name.normalize("NFC").replace(/\s+/g, " ").trim(),
        key.keyPrefix,
      ]);
      const firstId = firstIdByNameAndPrefix.get(nameAndPrefix);
      if (firstId === undefined) {
        firstIdByNameAndPrefix.set(nameAndPrefix, key.apiKeyId);
      } else {
        collidingIds.add(firstId);
        collidingIds.add(key.apiKeyId);
      }
    }
    return { apiKeys, collidingIds };
  }, [list.data]);
  const create = useSecretMutation(ApiKeyService.method.createApiKey, {
    secretOf: (res) => res.apiKeySecret,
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
  const revoke = useMutation(ApiKeyService.method.revokeApiKey, {
    onSuccess: refresh,
  });
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState<NameError>();
  const [secret, setSecret] = useState<string>();
  const [revoking, setRevoking] = useState<ApiKey>();
  // The Revoke button that opened the confirmation. When the list refresh of a
  // revoke fails, a later refresh removes that button after the focus already
  // returned to it, so the page heading takes the focus then.
  const [revokeOpener, setRevokeOpener] = useState<HTMLElement | null>(null);
  const openerRemovalFocus = useOpenerRemovalFocus(organizationId);

  if (
    revoking !== undefined &&
    (isTerminalError(pages.error) || isKeyInactive(apiKeys, revoking.apiKeyId))
  ) {
    setRevoking(undefined);
  }

  const activeKeys = apiKeys.filter((k) => k.state === ApiKeyState.ACTIVE);
  const visibleKeys = filter === KeyFilter.Active ? activeKeys : apiKeys;
  const boundary = boundaryOf(list, pages);
  // A terminal list error replaces the rows, so its discarded counts are not
  // presented as totals of a usable list.
  const hideCounts = showsFullError(boundary);

  return (
    <>
      <div className="subnav-bar">
        <SegmentedControl
          className="subnav-control"
          aria-label={t("apiKeys.filter")}
          value={filter}
          onValueChange={(next) => {
            if (next === KeyFilter.All || next === KeyFilter.Active) {
              setFilter(next);
            }
          }}
        >
          <SegmentedControlItem value={KeyFilter.All}>
            {`${t("apiKeys.filter.all")} (${hideCounts ? "—" : apiKeys.length})`}
          </SegmentedControlItem>
          <SegmentedControlItem value={KeyFilter.Active}>
            {`${t("apiKeys.filter.active")} (${hideCounts ? "—" : activeKeys.length})`}
          </SegmentedControlItem>
        </SegmentedControl>
      </div>
      <QueryBoundary query={boundary} loading={t("apiKeys.loading")}>
        {() =>
          // The empty state means that the organization has no key at all,
          // not that the filter hides every row.
          apiKeys.length === 0 && !pages.isIncomplete ? (
            <Empty title={t("apiKeys.empty")} />
          ) : (
            <>
              {visibleKeys.length > 0 ? (
                <ul className="list" aria-label={t("apiKeys.list")}>
                  {visibleKeys.map((k) => {
                    const showId = collidingIds.has(k.apiKeyId);
                    return (
                      <li key={k.apiKeyId} className="list-row">
                        <div className="list-main">
                          <span className="list-title list-title-row">
                            <span>{k.name}</span>
                            <Badge
                              variant={
                                k.state === ApiKeyState.ACTIVE
                                  ? BadgeVariant.Success
                                  : BadgeVariant.Neutral
                              }
                            >
                              {enumText(i18n, labels.apiKeyState, k.state)}
                            </Badge>
                          </span>
                          <span className="muted">
                            {i18n.rich("apiKeys.rowDetails", {
                              prefix: <code>{k.keyPrefix}…</code>,
                              time: formatTime(k.createTime, lang),
                            })}
                          </span>
                          {showId ? (
                            <span className="muted api-key-metadata">
                              {i18n.rich("apiKeys.keyId", {
                                id: <code>{k.apiKeyId}</code>,
                              })}
                            </span>
                          ) : null}
                        </div>
                        {k.state === ApiKeyState.ACTIVE ? (
                          <Button
                            variant={ButtonVariant.Danger}
                            size={ButtonSize.Small}
                            aria-label={
                              showId
                                ? t("apiKeys.revokeNamedWithId", {
                                    name: k.name,
                                    prefix: k.keyPrefix,
                                    id: k.apiKeyId,
                                  })
                                : t("apiKeys.revokeNamed", {
                                    name: k.name,
                                    prefix: k.keyPrefix,
                                  })
                            }
                            onClick={(event) => {
                              setRevokeOpener(event.currentTarget);
                              setRevoking(k);
                            }}
                          >
                            {t("apiKeys.revoke")}
                          </Button>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
              ) : null}
              <MorePagesNotice noun={ListNoun.ApiKeys} pages={pages} />
            </>
          )
        }
      </QueryBoundary>
      <FormDialog
        open={creating}
        onOpenChange={(open) => {
          onCreatingChange(open);
          if (!open) {
            setName("");
            setNameError(undefined);
          }
        }}
        title={t("apiKeys.createDialog.title")}
        description={t(
          scope === KeyScope.Personal
            ? "apiKeys.createDialog.personalDescription"
            : "apiKeys.createDialog.organizationDescription",
        )}
        errorResetKey={name.trim()}
        submitLabel={t("apiKeys.createDialog.submit")}
        onSubmit={async (opening) => {
          const trimmedName = name.trim();
          if (trimmedName === "") {
            setNameError({ key: "apiKeys.createDialog.nameRequired" });
            return;
          }
          // The API limit counts UTF-8 bytes of the trimmed name, so a native
          // `maxLength` (UTF-16 units, untrimmed) would reject or truncate
          // valid input. Reject an oversized name instead of truncating it.
          if (isDisplayNameTooLong(trimmedName)) {
            setNameError({
              key: "organizations.createDialog.nameTooLong",
              values: { max: MAX_DISPLAY_NAME_BYTES },
            });
            return;
          }
          const issuedSecret = await create.mutateAsync({
            organizationId,
            name: trimmedName,
          });
          // The list refreshes either way (`onSuccess`). A request of a
          // dismissed opening neither closes the form of a later opening nor
          // shows its key; the key stays listed and can be revoked.
          if (!opening.isCurrent()) return;
          onCreatingChange(false);
          setName("");
          setSecret(issuedSecret);
        }}
      >
        <TextField
          label={t("apiKeys.createDialog.name")}
          description={t("apiKeys.createDialog.nameDescription")}
          value={name}
          onValueChange={(v) => {
            setName(v);
            setNameError(undefined);
          }}
          error={nameError && t(nameError.key, nameError.values)}
          autoFocus
        />
      </FormDialog>
      <SecretDialog
        title={t("apiKeys.secret.title")}
        label={t("apiKeys.secret.label")}
        secret={secret}
        hint={t("apiKeys.secret.hint", { variable: "OWNSAND_API_KEY" })}
        onClose={() => setSecret(undefined)}
      />
      <ConfirmDialog
        open={revoking !== undefined}
        onOpenChange={(open) => !open && setRevoking(undefined)}
        title={
          revoking
            ? t("apiKeys.revokeDialog.title", { name: revoking.name })
            : t("apiKeys.revokeDialog.titleUnnamed")
        }
        description={
          <>
            {revoking ? (
              <span className="api-key-metadata">
                {i18n.rich("apiKeys.prefix", {
                  prefix: <code>{revoking.keyPrefix}</code>,
                })}
                {collidingIds.has(revoking.apiKeyId) ? (
                  <>
                    <br />
                    {i18n.rich("apiKeys.keyId", {
                      id: <code>{revoking.apiKeyId}</code>,
                    })}
                  </>
                ) : null}
                <br />
              </span>
            ) : null}
            {t("apiKeys.revokeDialog.description")}
          </>
        }
        confirmLabel={t("apiKeys.revokeDialog.confirm")}
        onClosed={openerRemovalFocus.closed}
        onConfirm={async (opening) => {
          if (!revoking) return false;
          // A list response can update the cache before this handler re-renders.
          const current = queryClient.getQueryState<
            InfiniteData<ListApiKeysResponse>
          >(listOptions(organizationId).queryKey);
          if (
            isTerminalError(current?.error) ||
            isKeyInactive(keyRows(current?.data), revoking.apiKeyId)
          ) {
            setRevoking(undefined);
            return false;
          }
          await revoke.mutateAsync({
            organizationId,
            apiKeyId: revoking.apiKeyId,
          });
          // A request of a dismissed opening leaves the focus where the SDK
          // returned it.
          if (opening.isCurrent()) openerRemovalFocus.watch(revokeOpener);
        }}
      />
    </>
  );
}
