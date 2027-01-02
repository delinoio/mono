// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  type QueryClient,
  useInfiniteQuery,
  useIsMutating,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import {
  type ApiKey,
  ApiKeyService,
  ListApiKeysResponseSchema,
  type ListApiKeysResponse,
} from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { useRef, useState } from "react";
import { PAGE_SIZE, refreshAuditEventsAfterWrite } from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  FormDialog,
  ListPagination,
  PageHeader,
  QueryBoundary,
  SecretDialog,
  usableQueryData,
} from "../components/ui.tsx";
import { enumLabel, formatTime, labels } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import {
  API_KEY_NAME_LIMIT,
  DisplayNameError,
  hasVisibleCharacter,
  trimDisplayName,
  validateDisplayName,
} from "../name.ts";
import {
  hasRepeatedContinuation,
  nextPageTokenUnlessRepeated,
  uniqueRows,
} from "../../../../src/shared/pagination.ts";
import { useExpiryClock } from "../../../../src/shared/use-expiry-clock.ts";

enum ApiKeyFilter {
  All = "all",
  Active = "active",
}

/** Expiry choices of a new key, in days; 0 means no expiry. */
const EXPIRY_DAYS = [30, 90, 365, 0] as const;

/** The expiry selected whenever the create form opens, as a select value. */
const DEFAULT_EXPIRY = String(EXPIRY_DAYS[1]);
const DAY_MS = 24 * 3600 * 1000;

/**
 * The state of a key at `now`. The server reports a key as expired only when
 * the list is read, so a key whose expiry passes while the page is open
 * counts as expired from that moment, as the server rule does: at or past
 * its expiry.
 */
function effectiveKeyState(key: ApiKey, now: number): ApiKeyState {
  return key.state === ApiKeyState.ACTIVE &&
    key.expiresAt !== undefined &&
    timestampMs(key.expiresAt) <= now
    ? ApiKeyState.EXPIRED
    : key.state;
}

/**
 * The name shown for a key in rows, Revoke controls and confirmation titles.
 * A stored name with no visible character (for example one created before the
 * form rejected them or through the API) falls back to the key ID so the
 * controls remain recognizable.
 */
function keyDisplayName(key: ApiKey): string {
  return hasVisibleCharacter(key.name) ? key.name : key.apiKeyId;
}

function keyNameAndPrefix(key: ApiKey) {
  // Compare the name as the user sees it: the row text and the accessible
  // names collapse runs of whitespace, so names that differ only in interior
  // spacing look identical and need the key ID to tell them apart.
  return JSON.stringify([
    keyDisplayName(key).replace(/\s+/g, " ").trim(),
    key.displayPrefix,
  ]);
}

function isRevocableKey(key: ApiKey, now: number): boolean {
  const state = effectiveKeyState(key, now);
  return state === ApiKeyState.ACTIVE || state === ApiKeyState.EXPIRED;
}

/**
 * True when any key reports a state other than active, expired or revoked,
 * such as a value from a newer server. Such a key prevents the Active filter
 * from claiming that every key is expired or revoked.
 */
function hasUnknownKeyState(keys: readonly ApiKey[], now: number): boolean {
  return keys.some((key) => {
    const state = effectiveKeyState(key, now);
    return (
      state !== ApiKeyState.ACTIVE &&
      state !== ApiKeyState.EXPIRED &&
      state !== ApiKeyState.REVOKED
    );
  });
}

function apiKeyListOptions(
  organizationId: string | undefined,
  transport: Transport,
) {
  return createInfiniteQueryOptions(
    ApiKeyService.method.listApiKeys,
    { organizationId, pageSize: PAGE_SIZE, pageToken: "" },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: nextPageTokenUnlessRepeated,
    },
  );
}

function loadedApiKeys(data: InfiniteData<ListApiKeysResponse> | undefined) {
  return uniqueRows(
    data?.pages,
    (page) => page.apiKeys,
    (key) => key.apiKeyId,
  );
}

/**
 * Finds the mounted Revoke action to focus after the action of `revokedKeyId`
 * disappears. Search the next revocable keys in the order the visible list had
 * when the confirmation opened, wrapping to the closest earlier keys when none
 * follows, so focus stays in the list while any Revoke action remains.
 */
function nextRevokeAction(
  order: readonly string[],
  revokedKeyId: string | undefined,
): HTMLElement | undefined {
  if (revokedKeyId === undefined) return undefined;
  const index = order.indexOf(revokedKeyId);
  if (index === -1) return undefined;
  const actions = Array.from(
    document.querySelectorAll<HTMLElement>("[data-revoke-key-id]"),
  );
  for (const keyId of [
    ...order.slice(index + 1),
    ...order.slice(0, index).reverse(),
  ]) {
    const action = actions.find(
      (element) => element.dataset.revokeKeyId === keyId,
    );
    if (action !== undefined) return action;
  }
  return undefined;
}

/**
 * The selected key as the cached list of the submitting target has it, for a
 * confirmation click that can arrive before React renders a refresh.
 */
function cachedApiKey(
  queryClient: QueryClient,
  organizationId: string | undefined,
  transport: Transport,
  apiKeyId: string,
): ApiKey | undefined {
  const data = usableQueryData(
    queryClient.getQueryState<InfiniteData<ListApiKeysResponse>>(
      apiKeyListOptions(organizationId, transport).queryKey,
    ),
  );
  return loadedApiKeys(data).find((key) => key.apiKeyId === apiKeyId);
}

/**
 * Applies the key that a successful `CreateApiKey` returned to the cached list
 * before it refreshes, so the confirmed key stays visible when the refresh
 * read fails. The server lists keys in ascending ID order, so the new key goes
 * after the loaded pages. A list with an unloaded continuation keeps its
 * loaded pages and shows only the refresh failure.
 */
async function applyConfirmedApiKey(
  queryClient: QueryClient,
  organizationId: string | undefined,
  transport: Transport,
  confirmed: ApiKey | undefined,
): Promise<void> {
  if (confirmed === undefined) return;
  const { queryKey } = apiKeyListOptions(organizationId, transport);
  // A list read that started before the create can answer without the new key.
  await queryClient.cancelQueries({ queryKey, exact: true });
  queryClient.setQueryData<InfiniteData<ListApiKeysResponse>>(
    queryKey,
    (data) => {
      if (data === undefined) {
        return {
          pages: [
            create(ListApiKeysResponseSchema, {
              apiKeys: [confirmed],
              nextPageToken: "",
            }),
          ],
          pageParams: [""],
        };
      }
      const lastPage = data.pages.at(-1);
      if (lastPage === undefined || lastPage.nextPageToken !== "") {
        return undefined;
      }
      if (
        data.pages.some((page) =>
          page.apiKeys.some((key) => key.apiKeyId === confirmed.apiKeyId),
        )
      ) {
        return undefined;
      }
      return {
        ...data,
        pages: [
          ...data.pages.slice(0, -1),
          {
            ...lastPage,
            apiKeys: [...lastPage.apiKeys, confirmed],
          },
        ],
      };
    },
  );
}

/**
 * Route `api-keys`: the signed-in user's personal API keys. A key works only
 * for dev sessions; the secret appears once.
 */
export function ApiKeysPage() {
  const { lang, t, plural } = useI18n();
  const { organizationId } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const listOptions = apiKeyListOptions(organizationId, transport);
  const list = useInfiniteQuery(listOptions);
  const repeatedContinuation = hasRepeatedContinuation(list.data);
  // An expired or repeated token cannot advance the list. Restart at page one.
  const restart = () =>
    queryClient.resetQueries({
      queryKey: listOptions.queryKey,
      exact: true,
    });
  const refresh = async (
    restartInitialRead = false,
    target = { organizationId, transport },
  ) => {
    const listFilter = {
      queryKey: apiKeyListOptions(target.organizationId, target.transport)
        .queryKey,
      exact: true,
    };
    if (restartInitialRead) {
      // Invalidation can reuse an in-progress first fetch with no cached data.
      await queryClient.cancelQueries({
        ...listFilter,
        fetchStatus: "fetching",
        predicate: (query) => query.state.data === undefined,
      });
    }
    await Promise.all([
      queryClient.invalidateQueries(listFilter),
      refreshAuditEventsAfterWrite(
        queryClient,
        target.transport,
        target.organizationId,
      ),
    ]);
  };
  // Keep only the selected key ID; the latest loaded pages provide its name,
  // reference and revocability, so a refresh updates or closes an open
  // confirmation.
  const [revokingId, setRevokingId] = useState<string>();
  // The mutation cache survives a closed dialog, so a reopened confirmation of
  // the same key stays locked while its request runs.
  const revokeInput =
    revokingId === undefined
      ? undefined
      : { organizationId, apiKeyId: revokingId };
  const revokeMutationKey = createConnectQueryKey({
    schema: ApiKeyService.method.revokeApiKey,
    input: revokeInput,
    transport,
    cardinality: "finite",
  });
  const revokeFilter = { mutationKey: revokeMutationKey, exact: true };
  const revokePending = useIsMutating(revokeFilter) > 0;
  const revoke = useMutation(ApiKeyService.method.revokeApiKey, {
    mutationKey: revokeMutationKey,
    onMutate: () => ({ organizationId, transport }),
    onSuccess: async ({ apiKey }, _request, submitted) => {
      const { queryKey } = apiKeyListOptions(
        submitted.organizationId,
        submitted.transport,
      );
      // An older list read holds the key from before the revocation. Cancel it
      // first, because a cancellation also restores the data from before that
      // read started.
      await queryClient.cancelQueries({ queryKey, exact: true });
      if (apiKey !== undefined) {
        queryClient.setQueryData<InfiniteData<ListApiKeysResponse>>(
          queryKey,
          (data) =>
            data === undefined
              ? data
              : {
                  ...data,
                  pages: data.pages.map((page) => ({
                    ...page,
                    apiKeys: page.apiKeys.map((key) =>
                      key.apiKeyId === apiKey.apiKeyId ? apiKey : key,
                    ),
                  })),
                },
        );
      }
      // The revocation is confirmed, so the dialog does not wait for the
      // reads.
      void refresh(false, submitted);
    },
  });
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [expiry, setExpiry] = useState(DEFAULT_EXPIRY);
  const [nameError, setNameError] = useState<MessageKey>();
  const [secret, setSecret] = useState<string>();
  const [filter, setFilter] = useState<ApiKeyFilter>(ApiKeyFilter.All);
  const revokeOpenerRef = useRef<HTMLElement | null>(null);
  const revokeTargetRef = useRef<string | undefined>(undefined);
  const revokeOrderRef = useRef<readonly string[]>([]);
  const keys = loadedApiKeys(usableQueryData(list));
  const now = useExpiryClock(
    keys.flatMap((k) =>
      k.state === ApiKeyState.ACTIVE && k.expiresAt !== undefined
        ? [timestampMs(k.expiresAt)]
        : [],
    ),
  );
  const revoking = keys.find((key) => key.apiKeyId === revokingId);
  const revokeOpen = revoking !== undefined && isRevocableKey(revoking, now);
  if (revokingId !== undefined && !revokeOpen) {
    setRevokingId(undefined);
  }
  const visibleKeys =
    filter === ApiKeyFilter.Active
      ? keys.filter((k) => effectiveKeyState(k, now) === ApiKeyState.ACTIVE)
      : keys;
  const unknownKeyState = hasUnknownKeyState(keys, now);
  const labelCounts = new Map<string, number>();
  for (const key of keys) {
    const label = keyNameAndPrefix(key);
    labelCounts.set(label, (labelCounts.get(label) ?? 0) + 1);
  }
  const hasCollision = (key: ApiKey) =>
    (labelCounts.get(keyNameAndPrefix(key)) ?? 0) > 1;
  const keyReference = (key: ApiKey, showId: boolean) =>
    showId
      ? `${key.displayPrefix}… · ${t("apiKeys.keyId", { id: key.apiKeyId })}`
      : `${key.displayPrefix}…`;

  return (
    <>
      <PageHeader
        title={t("apiKeys.title")}
        description={t("apiKeys.description", {
          command: "delino mcp",
        })}
        action={
          <Button onClick={() => setCreating(true)}>
            {t("apiKeys.create")}
          </Button>
        }
      />
      <QueryBoundary query={list} loading={t("apiKeys.loading")}>
        {() =>
          keys.length === 0 ? (
            <Empty title={t("apiKeys.empty.title")}>
              {t("apiKeys.empty.description")}
            </Empty>
          ) : (
            <>
              <div className="tabs-toolbar">
                <SegmentedControl
                  aria-label={t("apiKeys.filter.label")}
                  value={filter}
                  onValueChange={(value) => {
                    if (value) setFilter(value as ApiKeyFilter);
                  }}
                >
                  <SegmentedControlItem value={ApiKeyFilter.All}>
                    {t("apiKeys.filter.all")}
                  </SegmentedControlItem>
                  <SegmentedControlItem value={ApiKeyFilter.Active}>
                    {t("apiKeys.filter.active")}
                  </SegmentedControlItem>
                </SegmentedControl>
              </div>
              {visibleKeys.length === 0 ? (
                repeatedContinuation ? (
                  <Empty title={t("apiKeys.empty.activeLoadedTitle")} />
                ) : list.hasNextPage ? (
                  <Empty title={t("apiKeys.empty.activeLoadedTitle")}>
                    {list.isFetchNextPageError
                      ? t("apiKeys.empty.activeLoadedFailedDescription")
                      : t("apiKeys.empty.activeLoadedDescription")}
                  </Empty>
                ) : unknownKeyState ? (
                  <Empty title={t("apiKeys.empty.activeUnknownTitle")}>
                    {t("apiKeys.empty.activeUnknownDescription")}
                  </Empty>
                ) : (
                  <Empty title={t("apiKeys.empty.activeTitle")}>
                    {t("apiKeys.empty.activeDescription")}
                  </Empty>
                )
              ) : (
                <ul className="list" aria-label={t("apiKeys.title")}>
                  {visibleKeys.map((k) => {
                    const showId = hasCollision(k);
                    const state = effectiveKeyState(k, now);
                    const name = keyDisplayName(k);
                    return (
                      <li
                        key={k.apiKeyId}
                        className="list-row"
                        data-key-state={state}
                      >
                        <div className="list-main">
                          <span className="list-title api-key-title">
                            {name} · {t(enumLabel(labels.apiKeyState, state))}
                          </span>
                          <span className="muted">
                            <code>{k.displayPrefix}…</code> ·{" "}
                            {[
                              t("apiKeys.created", {
                                time: formatTime(k.createdAt, lang),
                              }),
                              k.expiresAt === undefined
                                ? t("apiKeys.noExpiry")
                                : t("apiKeys.expires", {
                                    time: formatTime(k.expiresAt, lang),
                                  }),
                              k.lastUsedAt === undefined
                                ? t("apiKeys.neverUsed")
                                : t("apiKeys.lastUsed", {
                                    time: formatTime(k.lastUsedAt, lang),
                                  }),
                            ].join(" · ")}
                          </span>
                          {showId ? (
                            <span className="muted api-key-title">
                              {t("apiKeys.keyId", { id: k.apiKeyId })}
                            </span>
                          ) : null}
                        </div>
                        {state === ApiKeyState.ACTIVE ||
                        state === ApiKeyState.EXPIRED ? (
                          <Button
                            aria-label={t("apiKeys.revokeAction", {
                              name,
                              reference: keyReference(k, showId),
                            })}
                            variant={ButtonVariant.Danger}
                            size={ButtonSize.Small}
                            data-revoke-key-id={k.apiKeyId}
                            onClick={(event) => {
                              revokeOpenerRef.current = event.currentTarget;
                              revokeTargetRef.current = k.apiKeyId;
                              revokeOrderRef.current = visibleKeys
                                .filter((key) => isRevocableKey(key, now))
                                .map((key) => key.apiKeyId);
                              setRevokingId(k.apiKeyId);
                            }}
                          >
                            {t("apiKeys.revoke")}
                          </Button>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
              )}
            </>
          )
        }
      </QueryBoundary>
      <ListPagination
        query={list}
        onRestart={restart}
        repeatedContinuation={repeatedContinuation}
      />
      <FormDialog
        open={creating}
        onOpenChange={(open) => {
          setCreating(open);
          if (!open) {
            setName("");
            setExpiry(DEFAULT_EXPIRY);
            setNameError(undefined);
          }
        }}
        title={t("apiKeys.createDialog.title")}
        description={t("apiKeys.createDialog.description")}
        submitLabel={t("apiKeys.createDialog.submit")}
        onSubmit={async (opening) => {
          const trimmed = trimDisplayName(name);
          const error = validateDisplayName(trimmed, API_KEY_NAME_LIMIT);
          if (error !== undefined || !hasVisibleCharacter(trimmed)) {
            setNameError(
              error === DisplayNameError.ControlCharacter
                ? "common.nameControlCharacter"
                : "apiKeys.createDialog.nameInvalid",
            );
            return;
          }
          const days = Number(expiry);
          const res = await callUnaryMethod(
            transport,
            ApiKeyService.method.createApiKey,
            {
              organizationId,
              name: trimmed,
              expiresAt:
                days === 0
                  ? undefined
                  : timestampFromMs(Date.now() + days * DAY_MS),
            },
          );
          await applyConfirmedApiKey(
            queryClient,
            organizationId,
            transport,
            res.apiKey,
          );
          void refresh(true);
          if (!opening.isCurrent()) return;
          setCreating(false);
          setName("");
          setExpiry(DEFAULT_EXPIRY);
          setSecret(res.secret);
        }}
      >
        <TextField
          label={t("apiKeys.createDialog.nameLabel")}
          description={t("apiKeys.createDialog.nameDescription")}
          value={name}
          onValueChange={(v) => {
            setName(v);
            setNameError(undefined);
          }}
          error={nameError && t(nameError, { max: API_KEY_NAME_LIMIT })}
          autoFocus
          autoComplete="off"
        />
        <Select
          label={t("apiKeys.createDialog.expiry")}
          value={expiry}
          onValueChange={(v) => v && setExpiry(v)}
        >
          {EXPIRY_DAYS.map((d) => (
            <SelectOption key={d} value={String(d)}>
              {d === 0
                ? t("apiKeys.createDialog.expiryNever")
                : plural("apiKeys.createDialog.expiryDays", d)}
            </SelectOption>
          ))}
        </Select>
      </FormDialog>
      <SecretDialog
        title={t("apiKeys.secretDialog.title")}
        label={t("apiKeys.secretDialog.label")}
        secret={secret}
        hint={t("apiKeys.secretDialog.hint", {
          variable: "SANDRUN_API_KEY",
          command: "delino mcp",
        })}
        onClose={() => setSecret(undefined)}
      />
      <ConfirmDialog
        open={revokeOpen}
        onOpenChange={(open) => !open && setRevokingId(undefined)}
        title={
          revoking === undefined
            ? t("apiKeys.revokeDialog.titleUnnamed")
            : t("apiKeys.revokeDialog.title", {
                name: keyDisplayName(revoking),
                reference: keyReference(revoking, hasCollision(revoking)),
              })
        }
        description={t("apiKeys.revokeDialog.description")}
        confirmLabel={t("apiKeys.revokeDialog.confirm")}
        confirmDisabled={revokePending}
        finalFocus={() => {
          const opener = revokeOpenerRef.current;
          if (opener?.isConnected) return opener;
          const nextAction = nextRevokeAction(
            revokeOrderRef.current,
            revokeTargetRef.current,
          );
          if (nextAction !== undefined) {
            nextAction.scrollIntoView?.({ block: "nearest" });
            return nextAction;
          }
          const heading = document.querySelector<HTMLElement>("main h1");
          heading?.scrollIntoView?.({ block: "nearest" });
          return heading ?? undefined;
        }}
        onConfirm={async () => {
          if (
            revokeInput === undefined ||
            queryClient.isMutating(revokeFilter) > 0
          )
            return false;
          const current = cachedApiKey(
            queryClient,
            organizationId,
            transport,
            revokeInput.apiKeyId,
          );
          if (current === undefined || !isRevocableKey(current, now)) {
            setRevokingId(undefined);
            return false;
          }
          await revoke.mutateAsync(revokeInput);
        }}
      />
    </>
  );
}
