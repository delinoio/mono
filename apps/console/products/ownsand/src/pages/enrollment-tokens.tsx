// SPDX-License-Identifier: Apache-2.0
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import {
  createInfiniteQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  type QueryState,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { toast } from "delino-ui/toast";
import { EnrollmentTokenState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type EnrollmentToken,
  type ListEnrollmentTokensResponse,
  DeviceService,
} from "@delino/ownsand-protos/v1/device_pb";
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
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
  ShortId,
  isTerminalError,
  showsFullError,
} from "../components/ui.tsx";
import { formatCount, formatTime, labels } from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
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
import { Link, RouteId, routePath } from "../router.tsx";
import { enumText } from "../text.ts";
import { useExpiryClock } from "../../../../src/shared/use-expiry-clock.ts";

/** Token lifetimes that the console offers; the maximum is 24 hours. */
const TTL_HOURS = [1, 6, 12, 24] as const;

/** The lifetime that each opening of the create dialog starts with. */
const DEFAULT_TTL_HOURS = String(TTL_HOURS[0]);

/** Interactive enrollment also accepts a piped token for unattended setup. */
const ENROLL_COMMAND = "ownsand-agent enroll";

enum TokenFilter {
  All = "all",
  Active = "active",
}

function tokenStateVariant(state: EnrollmentTokenState): BadgeVariant {
  switch (state) {
    case EnrollmentTokenState.PENDING:
      return BadgeVariant.AccentSubtle;
    case EnrollmentTokenState.USED:
      return BadgeVariant.Success;
    case EnrollmentTokenState.REVOKED:
      return BadgeVariant.DangerSubtle;
    default:
      return BadgeVariant.Neutral;
  }
}

/**
 * The state of a token at `now`. The control plane reports a token as expired
 * only when the list is read, so a pending token whose expiry passes while
 * the page is open counts as expired from that moment, as the server rule
 * does: at or past its expiry.
 */
function effectiveTokenState(
  token: EnrollmentToken,
  now: number,
): EnrollmentTokenState {
  return token.state === EnrollmentTokenState.PENDING &&
    token.expireTime !== undefined &&
    timestampMs(token.expireTime) <= now
    ? EnrollmentTokenState.EXPIRED
    : token.state;
}

type EnrollmentTokenListData = InfiniteData<ListEnrollmentTokensResponse>;

/** The loaded rows of the token list, one per token. */
function tokenRows(data: EnrollmentTokenListData | undefined) {
  return uniqueRows(
    data?.pages,
    (page) => page.tokens,
    (token) => token.enrollmentTokenId,
  );
}

/**
 * Whether a completed list query holds every page. An active refresh or an
 * incomplete list can omit a row that still exists.
 */
function isCompleteTokenList(
  list: Pick<
    QueryState<EnrollmentTokenListData>,
    "status" | "fetchStatus" | "data"
  >,
): boolean {
  return (
    list.status === "success" &&
    list.fetchStatus === "idle" &&
    list.data?.pages.at(-1)?.nextPageToken === ""
  );
}

/**
 * Whether a complete list no longer holds the token, or the loaded row shows
 * that the token was used, expired, or revoked.
 */
function isTokenInactive(
  tokens: readonly EnrollmentToken[],
  enrollmentTokenId: string,
  now: number,
  isComplete: boolean,
): boolean {
  const token = tokens.find(
    (token) => token.enrollmentTokenId === enrollmentTokenId,
  );
  if (token === undefined) return isComplete;
  const state = effectiveTokenState(token, now);
  return (
    state === EnrollmentTokenState.USED ||
    state === EnrollmentTokenState.EXPIRED ||
    state === EnrollmentTokenState.REVOKED
  );
}

/** Rejects a queued revocation when its confirmation closes before it runs. */
class QueuedRevokeCancelled extends Error {
  constructor() {
    super("Queued revocation cancelled");
    this.name = "QueuedRevokeCancelled";
  }
}

/** Route `enrollment-tokens`: create, list and revoke enrollment tokens. */
export function EnrollmentTokensPage() {
  const { organizationId } = useOrg();
  const [filter, setFilter] = useState<TokenFilter>(TokenFilter.All);
  const i18n = useI18n();
  const { t, lang } = i18n;
  // The revoke toast follows an await, so it uses the language active then.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = () => invalidateServices(queryClient, DeviceService);
  // The control plane lists tokens in ascending ID order, so a new token is on
  // the last page. Read every page, or it could not be revoked from here.
  const listOptions = (listOrganizationId: string) => {
    const options = createInfiniteQueryOptions(
      DeviceService.method.listEnrollmentTokens,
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
  const tokens = useMemo(() => tokenRows(list.data), [list.data]);
  const now = useExpiryClock(
    tokens.flatMap((token) =>
      token.state === EnrollmentTokenState.PENDING &&
      token.expireTime !== undefined
        ? [timestampMs(token.expireTime)]
        : [],
    ),
  );
  const collisions = useMemo(
    () =>
      repeatedLabels(
        tokens
          .filter(
            (token) =>
              effectiveTokenState(token, now) === EnrollmentTokenState.PENDING,
          )
          .map((token) => token.tokenPrefix),
      ),
    [tokens, now],
  );
  const create = useSecretMutation(DeviceService.method.createEnrollmentToken, {
    secretOf: (res) => res.enrollmentToken,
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
  const revokeKey = useMemo(
    () => ["ownsand", "revoke-enrollment-token", organizationId],
    [organizationId],
  );
  const revoke = useMutation(DeviceService.method.revokeEnrollmentToken, {
    mutationKey: revokeKey,
    onSuccess: refresh,
    // A failed_precondition response reports that the token is already used.
    // Read the list before the failed request settles, so the stale
    // confirmation closes and the Active count follows the refreshed row.
    onError: (error) => {
      if (error.code === Code.FailedPrecondition) return refresh();
    },
  });
  const { mutateAsync: runRevoke, reset: resetRevoke } = revoke;
  const revokeWaiters = useRef(new Set<() => void>());
  const revokeToken = useCallback(
    async (variables: Parameters<typeof runRevoke>[0]) => {
      // The Console tsconfig lib is ES2023, which lacks Promise.withResolvers;
      // use an executor until the lib target moves to ES2024.
      let rejectQueued!: () => void;
      const cancelled = new Promise<never>((_, reject) => {
        rejectQueued = () => reject(new QueuedRevokeCancelled());
      });
      revokeWaiters.current.add(rejectQueued);
      try {
        return await Promise.race([runRevoke(variables), cancelled]);
      } finally {
        revokeWaiters.current.delete(rejectQueued);
      }
    },
    [runRevoke],
  );
  const discardQueuedRevoke = useCallback(() => {
    const mutationCache = queryClient.getMutationCache();
    let removed = false;
    for (const pending of mutationCache.findAll({ mutationKey: revokeKey })) {
      if (pending.state.isPaused) {
        mutationCache.remove(pending);
        removed = true;
      }
    }
    if (!removed) return;
    for (const reject of revokeWaiters.current) reject();
    revokeWaiters.current.clear();
    resetRevoke();
  }, [queryClient, revokeKey, resetRevoke]);
  // The Revoke button that opened the confirmation. When the list refresh of a
  // revoke fails, a later refresh removes that button after the focus already
  // returned to it, so the page heading takes the focus then.
  const [revokeOpener, setRevokeOpener] = useState<HTMLElement | null>(null);
  const openerRemovalFocus = useOpenerRemovalFocus(organizationId);
  const [creating, setCreating] = useState(false);
  const [ttl, setTtl] = useState(DEFAULT_TTL_HOURS);
  const [token, setToken] = useState<string>();
  const [revoking, setRevoking] = useState<EnrollmentToken>();
  const revokingId =
    revoking && collisions.has(revoking.tokenPrefix)
      ? ` (${revoking.enrollmentTokenId})`
      : "";

  // A revocation paused while offline must not run after its confirmation
  // closed or the page unmounted, for example when a list refresh showed the
  // target as used, expired, revoked or omitted.
  useLayoutEffect(() => {
    if (revoking === undefined) return;
    return discardQueuedRevoke;
  }, [revoking, discardQueuedRevoke]);

  if (
    revoking !== undefined &&
    (isTerminalError(pages.error) ||
      isTokenInactive(
        tokens,
        revoking.enrollmentTokenId,
        now,
        isCompleteTokenList(list),
      ))
  ) {
    setRevoking(undefined);
  }

  const activeTokens = tokens.filter(
    (item) => effectiveTokenState(item, now) === EnrollmentTokenState.PENDING,
  );
  const visibleTokens = filter === TokenFilter.Active ? activeTokens : tokens;
  const boundary = boundaryOf(list, pages);
  // A terminal list error replaces the rows, so its discarded counts are not
  // presented as totals of a usable list.
  const hideCounts = showsFullError(boundary);
  const copyCommand = async () => {
    try {
      await navigator.clipboard.writeText(ENROLL_COMMAND);
      toast.success(t("secret.copied"));
    } catch {
      toast.error(t("secret.copyFailed"));
    }
  };

  return (
    <>
      <PageHeader
        title={t("enrollmentTokens.title")}
        description={t("enrollmentTokens.description")}
        action={
          <Button
            onClick={() => {
              // A new opening does not take over the lifetime of an earlier one.
              setTtl(DEFAULT_TTL_HOURS);
              setCreating(true);
            }}
          >
            {t("enrollmentTokens.create")}
          </Button>
        }
      />
      <section className="section" aria-labelledby="enroll-howto-title">
        <div className="section-header">
          <h2 id="enroll-howto-title">{t("enrollmentTokens.howto.title")}</h2>
          <Link
            className="inline-link"
            to={routePath({ id: RouteId.Enrollment, organizationId })}
          >
            {t("enrollmentTokens.howto.install")}
          </Link>
        </div>
        <ol className="enrollment-steps">
          <li>
            {t("enrollmentTokens.howto.description")}
            <div className="cli-box">
              <code>{ENROLL_COMMAND}</code>
              <Button
                type="button"
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={copyCommand}
              >
                {t("secret.copy")}
              </Button>
            </div>
            <p className="muted">{t("enrollmentTokens.howto.ssh")}</p>
          </li>
          <li>{t("enroll.open")}</li>
        </ol>
      </section>
      <div className="subnav-bar">
        <SegmentedControl
          className="subnav-control"
          aria-label={t("enrollmentTokens.filter")}
          value={filter}
          onValueChange={(next) => {
            if (next === TokenFilter.All || next === TokenFilter.Active) {
              setFilter(next);
            }
          }}
        >
          <SegmentedControlItem value={TokenFilter.All}>
            {`${t("enrollmentTokens.filter.all")} (${hideCounts ? "—" : formatCount(BigInt(tokens.length), lang)})`}
          </SegmentedControlItem>
          <SegmentedControlItem value={TokenFilter.Active}>
            {`${t("enrollmentTokens.filter.active")} (${hideCounts ? "—" : formatCount(BigInt(activeTokens.length), lang)})`}
          </SegmentedControlItem>
        </SegmentedControl>
      </div>
      <QueryBoundary query={boundary} loading={t("enrollmentTokens.loading")}>
        {() =>
          // The empty state means that the organization has no token at all,
          // not that the filter hides every row.
          tokens.length === 0 && !pages.isIncomplete ? (
            <Empty title={t("enrollmentTokens.empty")} />
          ) : (
            <>
              {visibleTokens.length > 0 ? (
                <ul className="list" aria-label={t("enrollmentTokens.list")}>
                  {visibleTokens.map((t) => {
                    const state = effectiveTokenState(t, now);
                    const pending = state === EnrollmentTokenState.PENDING;
                    const showId = pending && collisions.has(t.tokenPrefix);
                    return (
                      <li key={t.enrollmentTokenId} className="list-row">
                        <div className="list-main">
                          <span className="list-title list-title-row">
                            <code>{t.tokenPrefix}…</code>
                            <Badge variant={tokenStateVariant(state)}>
                              {enumText(i18n, labels.tokenState, state)}
                            </Badge>
                          </span>
                          <span className="muted">
                            {i18n.t("enrollmentTokens.rowTimes", {
                              created: formatTime(t.createTime, lang),
                              expires: formatTime(t.expireTime, lang),
                            })}
                            {t.deviceId ? (
                              <>
                                {" "}
                                {i18n.rich("enrollmentTokens.rowDevice", {
                                  device: <ShortId id={t.deviceId} />,
                                })}
                              </>
                            ) : null}
                          </span>
                          {showId ? (
                            <span className="muted list-record-id">
                              {i18n.rich("invitations.recordId", {
                                id: <code>{t.enrollmentTokenId}</code>,
                              })}
                            </span>
                          ) : null}
                        </div>
                        {pending ? (
                          <Button
                            variant={ButtonVariant.Secondary}
                            size={ButtonSize.Small}
                            aria-label={
                              showId
                                ? i18n.t("enrollmentTokens.revokeNamedWithId", {
                                    prefix: t.tokenPrefix,
                                    id: t.enrollmentTokenId,
                                  })
                                : i18n.t("enrollmentTokens.revokeNamed", {
                                    prefix: t.tokenPrefix,
                                  })
                            }
                            onClick={(event) => {
                              setRevokeOpener(event.currentTarget);
                              setRevoking(t);
                            }}
                          >
                            {i18n.t("enrollmentTokens.revoke")}
                          </Button>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
              ) : null}
              <MorePagesNotice noun={ListNoun.EnrollmentTokens} pages={pages} />
            </>
          )
        }
      </QueryBoundary>
      <ConfirmDialog
        open={revoking !== undefined}
        onOpenChange={(open) => !open && setRevoking(undefined)}
        title={t("enrollmentTokens.revokeDialog.title", {
          token: revoking ? `${revoking.tokenPrefix}…${revokingId}` : "",
        })}
        description={t("enrollmentTokens.revokeDialog.description")}
        confirmLabel={t("enrollmentTokens.revokeDialog.confirm")}
        onClosed={openerRemovalFocus.closed}
        onConfirm={async (opening) => {
          if (!revoking) return false;
          // A list response can update the cache before this handler re-renders.
          // A terminal error, an inactive token or a complete list that omits
          // it closes the confirmation and drops the selection.
          const current = queryClient.getQueryState<EnrollmentTokenListData>(
            listOptions(organizationId).queryKey,
          );
          if (
            isTerminalError(current?.error) ||
            (current !== undefined &&
              isTokenInactive(
                tokenRows(current.data),
                revoking.enrollmentTokenId,
                Date.now(),
                isCompleteTokenList(current),
              ))
          ) {
            setRevoking(undefined);
            return false;
          }
          await revokeToken({
            organizationId,
            enrollmentTokenId: revoking.enrollmentTokenId,
          });
          // A request of a dismissed opening leaves the focus where the SDK
          // returned it.
          if (opening.isCurrent()) openerRemovalFocus.watch(revokeOpener);
          toast.success(latestT("enrollmentTokens.revoked"));
        }}
      />
      <FormDialog
        open={creating}
        onOpenChange={setCreating}
        title={t("enrollmentTokens.createDialog.title")}
        submitLabel={t("enrollmentTokens.create")}
        onSubmit={async (opening) => {
          const issuedToken = await create.mutateAsync({
            organizationId,
            ttl: { seconds: BigInt(Number(ttl) * 3600) },
          });
          // The list refreshes either way (`onSuccess`). A request of a
          // dismissed opening neither closes the form of a later opening nor
          // shows its token; the token stays listed and can be revoked.
          if (!opening.isCurrent()) return;
          setCreating(false);
          setToken(issuedToken);
        }}
      >
        {({ pending }) => (
          <Select
            label={t("enrollmentTokens.createDialog.expiresAfter")}
            value={ttl}
            disabled={pending}
            onValueChange={(v) => v && setTtl(v)}
          >
            {TTL_HOURS.map((h) => (
              <SelectOption key={h} value={String(h)}>
                {i18n.plural("enrollmentTokens.createDialog.hours", h)}
              </SelectOption>
            ))}
          </Select>
        )}
      </FormDialog>
      <SecretDialog
        title={t("enrollmentTokens.secret.title")}
        label={t("enrollmentTokens.secret.label")}
        secret={token}
        hint={t("enrollmentTokens.secret.hint", {
          command: ENROLL_COMMAND + " --token-stdin",
        })}
        onClose={() => setToken(undefined)}
      />
    </>
  );
}
