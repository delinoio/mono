// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  callUnaryMethod,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import { CredentialScope } from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  type SessionSecret,
  SessionSecretWriteMode,
} from "@delino/sandcrew-protos/v1/credential_pb";
import {
  NotificationService,
  type PushSubscription,
} from "@delino/sandcrew-protos/v1/notification_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { PasswordInput } from "delino-ui/password-input";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { ShortId, shortIdText } from "delino-ui/short-id";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  allPagesKey,
  invalidateMethods,
  invalidateServices,
  updateCachedList,
} from "../api.ts";
import { VendorCredentialSection } from "../components/credentials.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  FormDialog,
  PageHeader,
  QueryBoundary,
  showsFullError,
} from "../components/ui.tsx";
import { formatTime } from "../format.ts";
import {
  type MessageKey,
  type Translate,
  useI18n,
  useLatestTranslate,
} from "../i18n.ts";
import { usePushSubscriptions, useSessionSecrets } from "../queries.ts";
import { useRouter } from "../router.tsx";
import { secretNameError } from "../session-secret.ts";
import { shouldAutoFocus } from "../viewport.ts";
import {
  browserLabel,
  type PushEnvironment,
  PushOptInError,
  PushOptInFailure,
  PushSupport,
  browserPushEnvironment,
  pushSupport,
  subscribeToPush,
  subscribeToPushSupport,
} from "../web-push.ts";

/** The largest session secret value, in bytes. */
const MAX_SECRET_VALUE_BYTES = 32 * 1024;
/** The control plane accepts at most this many session secrets per user. */
const MAX_SESSION_SECRETS = 100;

/** Catalog keys of the opt-in failures that the user can act on. */
const PUSH_OPT_IN_MESSAGES: Record<PushOptInFailure, MessageKey> = {
  [PushOptInFailure.Unsupported]: "notifications.unsupported",
  [PushOptInFailure.PermissionNotGranted]: "notifications.notGranted",
  [PushOptInFailure.PermissionDenied]: "notifications.blocked",
};

/**
 * The opt-in failure that describes the current browser state, or undefined
 * when notifications can be delivered. A stored registration is not enough:
 * the current permission decides whether a notification can be delivered.
 */
function pushOptInPermissionFailure(
  env: PushEnvironment,
): PushOptInFailure | undefined {
  if (pushSupport(env) === PushSupport.Unsupported) {
    return PushOptInFailure.Unsupported;
  }
  const permission = env.notification?.permission;
  if (permission === "granted") return undefined;
  return permission === "denied"
    ? PushOptInFailure.PermissionDenied
    : PushOptInFailure.PermissionNotGranted;
}

/** Whether an opt-in failure notice still describes the current permission. */
function optInFailureApplies(
  failure: PushOptInFailure,
  support: PushSupport,
  permission: NotificationPermission | undefined,
): boolean {
  switch (failure) {
    case PushOptInFailure.Unsupported:
      return support === PushSupport.Unsupported;
    case PushOptInFailure.PermissionNotGranted:
    case PushOptInFailure.PermissionDenied:
      // The blocked notice replaces the warning when the browser reports the
      // denied permission, and a granted permission makes the warning obsolete.
      return support === PushSupport.Available && permission === "default";
  }
}

/** The display name of a push subscription, with its short registration ID. */
function pushSubscriptionName(
  subscription: Pick<PushSubscription, "label" | "pushSubscriptionId">,
  t: Translate,
): string {
  const browser = subscription.label || t("notifications.browser");
  return `${browser} (${shortIdText(subscription.pushSubscriptionId)})`;
}

/** Whether an element holds focus that the notification section must keep. */
function holdsFocus(active: Element | null): boolean {
  if (active === null || active === document.body || !active.isConnected) {
    return false;
  }
  const popup = active.closest('[role="dialog"], [role="alertdialog"]');
  return popup === null || popup.hasAttribute("data-open");
}

/**
 * Moves keyboard focus within the notification section after a successful
 * removal. The removed row action cannot receive focus back from the closed
 * dialog, so focus goes to a surviving adjacent row action, then another
 * row, then the section's stable control or heading.
 */
function focusAfterSubscriptionRemoval(
  section: HTMLElement | null,
  heading: HTMLElement | null,
  neighbors: { nextId?: string; previousId?: string },
): void {
  if (section === null || holdsFocus(document.activeElement)) return;
  const rowAction = (id: string | undefined) => {
    if (id === undefined) return undefined;
    for (const row of section.querySelectorAll<HTMLElement>(
      "[data-push-subscription-id]",
    )) {
      if (row.dataset.pushSubscriptionId === id) {
        return row.querySelector<HTMLButtonElement>("button") ?? undefined;
      }
    }
    return undefined;
  };
  const stable =
    [...section.querySelectorAll<HTMLButtonElement>("button")].find(
      (button) =>
        button.closest("[data-push-subscription-id]") === null &&
        button.closest('[role="dialog"], [role="alertdialog"]') === null,
    ) ?? heading;
  (
    rowAction(neighbors.nextId) ??
    rowAction(neighbors.previousId) ??
    section.querySelector<HTMLButtonElement>(
      "[data-push-subscription-id] button",
    ) ??
    stable
  )?.focus();
}

enum UserSettingsTab {
  All = "all",
  Credentials = "credentials",
  Secrets = "secrets",
  Notifications = "notifications",
}

function readUserSettingsTab(search: string): UserSettingsTab {
  const value = new URLSearchParams(search).get("tab");
  if (
    value === UserSettingsTab.Credentials ||
    value === UserSettingsTab.Secrets ||
    value === UserSettingsTab.Notifications
  ) {
    return value;
  }
  return UserSettingsTab.All;
}

/** State of the most recent failed Web Push opt-in on this page. */
interface PushOptInFailureState {
  failure: PushOptInFailure;
  permission: NotificationPermission | undefined;
}

/**
 * Runs the Web Push opt-in for the settings page. The state lives on the page
 * rather than the Notifications category so that switching categories keeps
 * an opt-in pending and blocks a second permission and subscription flow.
 */
function usePushOptIn(
  env: PushEnvironment,
  permission: NotificationPermission | undefined,
) {
  const transport = useTransport();
  const queryClient = useQueryClient();
  const latestT = useLatestTranslate();
  const listKey = allPagesKey(
    NotificationService.method.listPushSubscriptions,
    {},
    transport,
  );
  const refresh = () => invalidateServices(queryClient, NotificationService);
  const register = useMutation(
    NotificationService.method.registerPushSubscription,
    {
      onSuccess: ({ subscription }) => {
        if (subscription !== undefined) {
          updateCachedList<PushSubscription>(queryClient, listKey, (list) => {
            const index = list.findIndex(
              (item) =>
                item.pushSubscriptionId === subscription.pushSubscriptionId,
            );
            if (index < 0) return [...list, subscription];
            const next = list.slice();
            next[index] = subscription;
            return next;
          });
        }
        return refresh();
      },
    },
  );
  const [error, setError] = useState<unknown>();
  const [optIn, setOptIn] = useState<PushOptInFailureState>();
  const [pending, setPending] = useState(false);
  const inFlight = useRef<Promise<void> | undefined>(undefined);

  // A permission change makes a previous opt-in warning obsolete. Clear it
  // during this render so the warning and the button or blocked notice
  // change together.
  if (optIn !== undefined && optIn.permission !== permission) {
    setOptIn(undefined);
  }

  const turnOn = (): Promise<void> => {
    if (inFlight.current !== undefined) return inFlight.current;
    setPending(true);
    setError(undefined);
    setOptIn(undefined);
    const flow = (async () => {
      try {
        const keys = await subscribeToPush(async () => {
          const config = await callUnaryMethod(
            transport,
            NotificationService.method.getWebPushConfig,
            {},
          );
          return config.vapidPublicKey;
        }, env);
        await register.mutateAsync({
          ...keys,
          label: browserLabel(navigator.userAgent).slice(0, 100),
        });
        const failure = pushOptInPermissionFailure(env);
        if (failure !== undefined) {
          setOptIn({
            failure,
            permission: env.notification?.permission,
          });
          return;
        }
        toast.success(latestT("notifications.turnedOn"));
      } catch (e) {
        if (e instanceof PushOptInError) {
          setOptIn({
            failure: e.failure,
            permission: env.notification?.permission,
          });
        } else {
          setError(e);
        }
      } finally {
        setPending(false);
        inFlight.current = undefined;
      }
    })();
    inFlight.current = flow;
    return flow;
  };

  return { pending, optIn, error, turnOn };
}

/** Route `SETTINGS_USER`. */
export function UserSettingsPage({
  pushEnvironment,
}: {
  /** Tests pass fake browser APIs. */
  pushEnvironment?: PushEnvironment;
}) {
  const { t, lang } = useI18n();
  const { search, navigate } = useRouter();
  const tab = readUserSettingsTab(search);
  const categoryStrip = useRef<HTMLDivElement>(null);
  const [env] = useState(() => pushEnvironment ?? browserPushEnvironment());
  // Re-read the permission when the user changes it in the browser settings
  // while this page is open. The raw permission is part of the snapshot so
  // that a change between "default" and "granted" also re-renders the page,
  // because both values keep push support available.
  const permission = useSyncExternalStore(
    (onChange) => subscribeToPushSupport(env, onChange),
    () => env.notification?.permission,
  );
  const pushOptIn = usePushOptIn(env, permission);

  // A compact strip scrolls and hides its scrollbar, so a deep link can open
  // with the selected category outside it. Run again after a language change,
  // which changes the label widths, and after the strip width changes, which
  // moves the categories within the available width.
  useLayoutEffect(() => {
    const strip = categoryStrip.current;
    if (!strip) return;
    const revealSelected = () => {
      const selected = strip.querySelector('[aria-checked="true"]');
      if (!selected) return;
      const view = strip.getBoundingClientRect();
      const item = selected.getBoundingClientRect();
      // Scroll only the strip, because scrollIntoView would also move the page.
      // Cover the overflow on the right without passing the item's left edge. A
      // negative distance brings back an item that is left of the strip.
      strip.scrollLeft += Math.min(
        item.left - view.left,
        Math.max(0, item.right - view.right),
      );
    };
    revealSelected();
    if (typeof ResizeObserver === "undefined") return;
    const resize = new ResizeObserver(revealSelected);
    resize.observe(strip);
    return () => resize.disconnect();
  }, [tab, lang]);

  const selectTab = (next: UserSettingsTab) => {
    const url = new URL(window.location.href);
    if (next === UserSettingsTab.All) {
      url.searchParams.delete("tab");
    } else {
      url.searchParams.set("tab", next);
    }
    navigate(url.pathname + url.search + url.hash, {
      scroll: false,
    });
  };

  return (
    <>
      <PageHeader
        title={t("nav.settings")}
        description={t("userSettings.description")}
      />
      <div className="tabs-toolbar" ref={categoryStrip}>
        <SegmentedControl
          aria-label={t("userSettings.tabs.label")}
          value={tab}
          onValueChange={(value) => {
            if (value) selectTab(value as UserSettingsTab);
          }}
        >
          <SegmentedControlItem value={UserSettingsTab.All}>
            {t("userSettings.tabs.all")}
          </SegmentedControlItem>
          <SegmentedControlItem value={UserSettingsTab.Credentials}>
            {t("userSettings.tabs.credentials")}
          </SegmentedControlItem>
          <SegmentedControlItem value={UserSettingsTab.Secrets}>
            {t("secrets.title")}
          </SegmentedControlItem>
          <SegmentedControlItem value={UserSettingsTab.Notifications}>
            {t("notifications.title")}
          </SegmentedControlItem>
        </SegmentedControl>
      </div>
      {tab === UserSettingsTab.All || tab === UserSettingsTab.Credentials ? (
        <section className="section" aria-labelledby="credentials-heading">
          <h2 id="credentials-heading">{t("credentials.userList")}</h2>
          <p className="muted">{t("userSettings.credentialsHelp")}</p>
          <VendorCredentialSection scope={CredentialScope.USER} />
        </section>
      ) : null}
      {tab === UserSettingsTab.All || tab === UserSettingsTab.Secrets ? (
        <SessionSecretsSection />
      ) : null}
      {tab === UserSettingsTab.All || tab === UserSettingsTab.Notifications ? (
        <NotificationsSection
          env={env}
          permission={permission}
          pending={pushOptIn.pending}
          optIn={pushOptIn.optIn}
          error={pushOptIn.error}
          turnOn={pushOptIn.turnOn}
        />
      ) : null}
    </>
  );
}

function SessionSecretsSection() {
  const { organizationId } = useOrg();
  const { t, lang } = useI18n();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const secrets = useSessionSecrets(organizationId);
  const listKey = allPagesKey(
    CredentialService.method.listSessionSecrets,
    { organizationId },
    transport,
  );
  // A session secret write changes only the session secret list. Refreshing
  // the whole service would also wait for the unrelated vendor credential
  // list before the dialog can close.
  const refresh = () =>
    invalidateMethods(queryClient, CredentialService.method.listSessionSecrets);
  const listRevision = () =>
    queryClient.getQueryCache().find({ queryKey: listKey, exact: true })?.state
      .dataUpdateCount ?? 0;
  const currentListRevision = listRevision();
  const set = useMutation(CredentialService.method.setSessionSecret, {
    onSuccess: ({ secret }) => {
      if (secret !== undefined) {
        updateCachedList<SessionSecret>(queryClient, listKey, (list) => {
          const index = list.findIndex(
            (item) =>
              item.sessionSecretId === secret.sessionSecretId ||
              item.name === secret.name,
          );
          if (index < 0) return [...list, secret];
          const next = list.slice();
          next[index] = secret;
          return next;
        });
      }
      return refresh();
    },
  });
  const remove = useMutation(CredentialService.method.deleteSessionSecret, {
    onSuccess: (_response, { sessionSecretId }) => {
      updateCachedList<SessionSecret>(queryClient, listKey, (list) => {
        const next = list.filter(
          (item) => item.sessionSecretId !== sessionSecretId,
        );
        return next.length === list.length ? list : next;
      });
      return refresh();
    },
  });
  /** Undefined: closed. A secret: replace its value. Null: add a secret. */
  const [editing, setEditing] = useState<SessionSecret | null>();
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [errors, setErrors] = useState<{
    name?: MessageKey;
    value?: MessageKey;
    missing?: MessageKey;
  }>({});
  const [deleting, setDeleting] = useState<SessionSecret>();
  // The list update count when the current duplicate-name error was set. Only
  // a successful list fetch newer than the conflict can revalidate the error.
  const duplicateNameConflict = useRef<number | undefined>(undefined);
  // Follow the selected secret in the current list. A failed list or a
  // successful refresh that no longer lists the secret clears the target, so
  // the confirmation closes and a later refetch does not reopen it.
  const listUnavailable = showsFullError(secrets);
  const deletingEntry =
    deleting === undefined || listUnavailable
      ? undefined
      : secrets.data?.find(
          (secret) => secret.sessionSecretId === deleting.sessionSecretId,
        );
  if (deleting !== undefined && deletingEntry === undefined) {
    setDeleting(undefined);
  }

  const close = () => {
    setEditing(undefined);
    setName("");
    setValue("");
    setErrors({});
    duplicateNameConflict.current = undefined;
  };

  // A duplicate-name error can become stale when a list refresh removes the
  // matching secret. Revalidate it only after a successful list fetch newer
  // than the conflict, so a failed or pending refresh keeps a server conflict
  // error visible instead of clearing it against the old cached list.
  useEffect(() => {
    if (editing !== null || errors.name !== "secrets.error.nameExists") {
      return;
    }
    if (secrets.data === undefined || secrets.fetchStatus !== "idle") return;
    const conflictRevision = duplicateNameConflict.current;
    if (
      conflictRevision === undefined ||
      currentListRevision <= conflictRevision
    ) {
      return;
    }
    const trimmedName = name.trim();
    if (!secrets.data.some((s) => s.name === trimmedName)) {
      setErrors((current) =>
        current.name === "secrets.error.nameExists"
          ? { ...current, name: undefined }
          : current,
      );
    }
  }, [
    currentListRevision,
    editing,
    errors.name,
    name,
    secrets.data,
    secrets.fetchStatus,
  ]);

  return (
    <section className="section" aria-labelledby="secrets-heading">
      <div className="section-header">
        <div>
          <h2 id="secrets-heading">{t("secrets.title")}</h2>
          <p className="muted">{t("secrets.description")}</p>
        </div>
        <Button
          variant={ButtonVariant.Secondary}
          // Add checks the new name against the listed names, so it waits
          // for a complete first list. The list below shows the loading or
          // retry state; a refresh keeps the last complete list. The service
          // rejects every new secret at the count limit.
          disabled={
            secrets.data === undefined ||
            secrets.data.length >= MAX_SESSION_SECRETS
          }
          onClick={() => setEditing(null)}
        >
          {t("secrets.add")}
        </Button>
      </div>
      {secrets.data && secrets.data.length >= MAX_SESSION_SECRETS ? (
        <p className="muted" role="status">
          {t("secrets.limitReached", { count: MAX_SESSION_SECRETS })}
        </p>
      ) : null}
      <QueryBoundary
        query={secrets}
        loading={t("secrets.loading")}
        organizationScoped
      >
        {(list) =>
          list.length === 0 ? (
            <Empty title={t("secrets.empty")} />
          ) : (
            <ul className="list" aria-label={t("secrets.title")}>
              {list.map((s) => (
                <li key={s.sessionSecretId} className="list-row">
                  <div className="list-main">
                    <code className="list-title">{s.name}</code>
                    <span className="muted">
                      {t("secrets.valueSet", {
                        time: formatTime(s.valueSetAt, lang),
                      })}
                    </span>
                  </div>
                  <div className="row-actions">
                    <Button
                      size={ButtonSize.Small}
                      variant={ButtonVariant.Secondary}
                      onClick={() => {
                        setEditing(s);
                        setName(s.name);
                      }}
                      aria-label={t("secrets.replaceLabel", { name: s.name })}
                    >
                      {t("credentials.replaceButton")}
                    </Button>
                    <Button
                      size={ButtonSize.Small}
                      variant={ButtonVariant.Danger}
                      onClick={() => setDeleting(s)}
                      aria-label={t("secrets.deleteLabel", { name: s.name })}
                    >
                      {t("credentials.deleteButton")}
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      <FormDialog
        open={editing !== undefined}
        onOpenChange={(open) => !open && close()}
        title={
          editing
            ? t("secrets.replaceTitle", { name: editing.name })
            : t("secrets.addTitle")
        }
        description={t("secrets.dialogDescription")}
        submitLabel={t("secrets.save")}
        onSubmit={async (opening) => {
          // The list can be gone while an Add dialog is open (for example
          // after an organization change). Without it the duplicate check
          // cannot run and the service would replace an existing secret.
          if (editing === null && secrets.data === undefined) return;
          const trimmedName = name.trim();
          const nextErrors: {
            name?: MessageKey;
            value?: MessageKey;
            missing?: MessageKey;
          } = {
            name: secretNameError(trimmedName),
            value:
              value === ""
                ? "credentials.error.enterValue"
                : new TextEncoder().encode(value).byteLength >
                    MAX_SECRET_VALUE_BYTES
                  ? "secrets.error.valueTooLarge"
                  : undefined,
          };
          // Add must not overwrite a secret: the service matches names
          // exactly and case-sensitively, so Replace is the only path that
          // changes an existing value. This check catches a listed name
          // before a request; the CREATE write mode covers a stale list.
          if (
            editing === null &&
            !nextErrors.name &&
            secrets.data!.some((s) => s.name === trimmedName)
          ) {
            nextErrors.name = "secrets.error.nameExists";
            duplicateNameConflict.current = currentListRevision;
          }
          // Replace must not recreate a row that another view already
          // removed: with the default write mode, the service creates a new
          // secret when the name is gone.
          if (editing !== null && editing !== undefined) {
            const originalId = editing.sessionSecretId;
            if (
              secrets.data === undefined ||
              !secrets.data.some((s) => s.sessionSecretId === originalId)
            ) {
              nextErrors.missing = "secrets.error.notListed";
            }
          }
          setErrors(nextErrors);
          if (nextErrors.name || nextErrors.value || nextErrors.missing) return;
          try {
            await set.mutateAsync({
              organizationId,
              name: trimmedName,
              value,
              writeMode:
                editing === null
                  ? SessionSecretWriteMode.CREATE
                  : SessionSecretWriteMode.UNSPECIFIED,
            });
          } catch (error) {
            if (
              editing !== null ||
              !(error instanceof ConnectError) ||
              error.code !== Code.AlreadyExists
            ) {
              throw error;
            }
            // Another view created the name. Show that secret in the list so
            // that the user can replace it there.
            // A visibility refresh may have completed while the save was pending.
            const conflictRevision = listRevision();
            void refresh();
            if (opening.isCurrent()) {
              duplicateNameConflict.current = conflictRevision;
              setErrors({ name: "secrets.error.nameExists" });
            }
            return;
          }
          // The value never stays in the form after it is saved. A dismissal
          // already cleared it, and a later opening keeps its own draft.
          if (opening.isCurrent()) close();
        }}
      >
        {editing ? null : (
          <TextField
            label={t("secrets.name")}
            description={t("secrets.nameHelp")}
            value={name}
            onValueChange={(v: string) => {
              setName(v);
              setErrors((e) => ({ ...e, name: undefined }));
            }}
            error={errors.name === undefined ? undefined : t(errors.name)}
            autoComplete="off"
            autoFocus={shouldAutoFocus()}
          />
        )}
        <PasswordInput
          multiline
          label={t("credentials.value")}
          toggleLabel={t("credentials.showValue")}
          value={value}
          onValueChange={(v: string) => {
            setValue(v);
            setErrors((e) => ({ ...e, value: undefined }));
          }}
          error={errors.value === undefined ? undefined : t(errors.value)}
          autoComplete="off"
          autoFocus={editing !== null && shouldAutoFocus()}
        />
        {errors.missing === undefined ? null : (
          <p className="field-error" role="alert">
            {t(errors.missing)}
          </p>
        )}
      </FormDialog>
      <ConfirmDialog
        open={deletingEntry !== undefined}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title={t("secrets.deleteTitle", {
          name: deletingEntry?.name ?? t("secrets.thisSecret"),
        })}
        description={t("secrets.deleteDescription")}
        confirmLabel={t("secrets.deleteConfirm")}
        onConfirm={async () => {
          if (deletingEntry === undefined || showsFullError(secrets)) {
            setDeleting(undefined);
            return;
          }
          await remove.mutateAsync({
            organizationId,
            sessionSecretId: deletingEntry.sessionSecretId,
          });
        }}
      />
    </section>
  );
}

function NotificationsSection({
  env,
  permission,
  pending,
  optIn,
  error,
  turnOn,
}: {
  env: PushEnvironment;
  permission: NotificationPermission | undefined;
  pending: boolean;
  optIn: PushOptInFailureState | undefined;
  error: unknown;
  turnOn: () => Promise<void>;
}) {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const support = pushSupport(env);
  const subscriptions = usePushSubscriptions();
  const listKey = allPagesKey(
    NotificationService.method.listPushSubscriptions,
    {},
    transport,
  );
  const refresh = () => invalidateServices(queryClient, NotificationService);
  const remove = useMutation(
    NotificationService.method.deletePushSubscription,
    {
      onSuccess: (_response, { pushSubscriptionId }) => {
        updateCachedList<PushSubscription>(queryClient, listKey, (list) => {
          const next = list.filter(
            (item) => item.pushSubscriptionId !== pushSubscriptionId,
          );
          return next.length === list.length ? list : next;
        });
        return refresh();
      },
    },
  );
  const [deletingId, setDeletingId] = useState<string>();
  const sectionRef = useRef<HTMLElement>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const removalNeighbors = useRef<{
    nextId?: string;
    previousId?: string;
  } | null>(null);
  const focusOnClose = useRef<{
    nextId?: string;
    previousId?: string;
  } | null>(null);
  const turnOnRef = useRef<HTMLButtonElement>(null);
  const retryAttempted = useRef(false);
  const pendingBefore = useRef(pending);

  const optInMessage =
    optIn !== undefined &&
    optIn.permission === permission &&
    optInFailureApplies(optIn.failure, support, permission)
      ? PUSH_OPT_IN_MESSAGES[optIn.failure]
      : undefined;
  // Follow the latest list entry for the selected registration so the prompt
  // shows its current label and details.
  const deleting =
    deletingId === undefined || subscriptions.data === undefined
      ? undefined
      : subscriptions.data.find(
          (subscription) => subscription.pushSubscriptionId === deletingId,
        );
  // A successful list refresh can remove the selected registration, for
  // example after another tab turns it off. Close the prompt during this
  // render so it cannot confirm a deletion for a registration that is gone.
  if (
    deletingId !== undefined &&
    subscriptions.data !== undefined &&
    deleting === undefined
  ) {
    focusOnClose.current = removalNeighbors.current;
    setDeletingId(undefined);
  }
  const deletingName =
    deleting === undefined ? "" : pushSubscriptionName(deleting, t);
  useLayoutEffect(() => {
    const wasPending = pendingBefore.current;
    pendingBefore.current = pending;
    if (!wasPending || pending || !retryAttempted.current) return;
    retryAttempted.current = false;
    const active = document.activeElement;
    const button = turnOnRef.current;
    // A browser moves the focus of a disabled button to the page body, while
    // happy-dom keeps it on the disabled button. Treat both as lost focus.
    const focusLost =
      active === null ||
      active === document.body ||
      active === document.documentElement ||
      active === button;
    if (!focusLost) return;
    if (button !== null && !button.disabled) {
      button.focus({ preventScroll: true });
    } else if (optInMessage !== undefined || error !== undefined) {
      headingRef.current?.focus({ preventScroll: true });
    }
  }, [pending, optInMessage, error]);

  const beginRemove = (subscription: PushSubscription) => {
    const list = subscriptions.data ?? [];
    const index = list.findIndex(
      (item) => item.pushSubscriptionId === subscription.pushSubscriptionId,
    );
    removalNeighbors.current = {
      nextId: index < 0 ? undefined : list[index + 1]?.pushSubscriptionId,
      previousId: index <= 0 ? undefined : list[index - 1]?.pushSubscriptionId,
    };
    focusOnClose.current = null;
    setDeletingId(subscription.pushSubscriptionId);
  };

  return (
    <section
      ref={sectionRef}
      className="section"
      aria-labelledby="notifications-heading"
    >
      <h2 id="notifications-heading" ref={headingRef} tabIndex={-1}>
        {t("notifications.title")}
      </h2>
      <p className="muted">{t("notifications.description")}</p>
      {support === PushSupport.Unsupported ? (
        <p className="notice" role="status">
          {t("notifications.unsupported")}
        </p>
      ) : support === PushSupport.Denied ? (
        <p className="notice" role="status">
          {t("notifications.blocked")}
        </p>
      ) : (
        <Button
          ref={turnOnRef}
          pendingAnnouncement={t("common.loading")}
          onClick={() => {
            retryAttempted.current = true;
            return turnOn();
          }}
          disabled={pending}
        >
          {t("notifications.turnOn")}
        </Button>
      )}
      {optInMessage !== undefined ? (
        <p className="notice notice-warning" role="alert">
          {t(optInMessage)}
        </p>
      ) : null}
      {error !== undefined ? <ErrorNotice error={error} /> : null}
      <h3>{t("notifications.browsers")}</h3>
      <QueryBoundary query={subscriptions} loading={t("notifications.loading")}>
        {(list) =>
          list.length === 0 ? (
            <Empty title={t("notifications.empty")} />
          ) : (
            <ul className="list" aria-label={t("notifications.list")}>
              {list.map((s) => (
                <li
                  key={s.pushSubscriptionId}
                  className="list-row"
                  data-push-subscription-id={s.pushSubscriptionId}
                >
                  <div className="list-main">
                    <span className="list-title">
                      {s.label || t("notifications.browser")}
                    </span>
                    <span className="muted">
                      {t("notifications.added", {
                        time: formatTime(s.createdAt, lang),
                      })}
                      {" · "}
                      <ShortId id={s.pushSubscriptionId} />
                    </span>
                    {s.endpointOrigin ? (
                      <span className="muted notification-origin">
                        {s.endpointOrigin}
                      </span>
                    ) : null}
                  </div>
                  <Button
                    size={ButtonSize.Small}
                    variant={ButtonVariant.Danger}
                    onClick={() => beginRemove(s)}
                    aria-label={t("notifications.turnOffLabel", {
                      browser: pushSubscriptionName(s, t),
                    })}
                  >
                    {t("notifications.turnOff")}
                  </Button>
                </li>
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      <ConfirmDialog
        open={deleting !== undefined}
        onOpenChange={(open) => !open && setDeletingId(undefined)}
        title={t("notifications.turnOffTitle", {
          browser: deletingName,
        })}
        description={
          deleting === undefined ? (
            t("notifications.turnOffDescription")
          ) : (
            <>
              {t("notifications.turnOffDescription")}
              <br />
              <span className="muted">
                {t("notifications.added", {
                  time: formatTime(deleting.createdAt, lang),
                })}
              </span>
              {deleting.endpointOrigin ? (
                <>
                  <br />
                  <span className="muted notification-origin">
                    {deleting.endpointOrigin}
                  </span>
                </>
              ) : null}
            </>
          )
        }
        confirmLabel={t("notifications.turnOff")}
        onConfirm={async (opening) => {
          if (deleting === undefined) return;
          await remove.mutateAsync({
            pushSubscriptionId: deleting.pushSubscriptionId,
          });
          if (opening.isCurrent()) {
            focusOnClose.current = removalNeighbors.current;
          }
        }}
        onClosed={() => {
          const neighbors = focusOnClose.current;
          focusOnClose.current = null;
          if (neighbors !== null) {
            focusAfterSubscriptionRemoval(
              sectionRef.current,
              headingRef.current,
              neighbors,
            );
          }
        }}
      />
    </section>
  );
}
