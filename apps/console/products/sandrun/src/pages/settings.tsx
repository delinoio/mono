// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { FieldMaskSchema } from "@bufbuild/protobuf/wkt";
import {
  createConnectQueryKey,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type QueryClient,
  useIsMutating,
  useQueryClient,
} from "@tanstack/react-query";
import { toast } from "delino-ui/toast";
import { Button, ButtonVariant } from "delino-ui/button";
import { NumberInput, type NumberInputDraft } from "delino-ui/number-input";
import { Select, SelectOption } from "delino-ui/select";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import {
  type FormEvent,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { invalidateServices, refreshAuditEventsAfterWrite } from "../api.ts";
import { MemberListStatus } from "../components/member-list-status.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  ErrorNotice,
  PageHeader,
  showsFullError,
} from "../components/ui.tsx";
import {
  DEV_SESSION_LIMIT_MAX,
  type DevSessionLimitError,
  devSessionLimitError,
  localizeDevSessionLimitError,
} from "../forms.ts";
import { errorMessage } from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import { currentRoster, memberIdentity, useMembers } from "../members.ts";
import { can, Permission } from "../roles.ts";
import { isNewerSettings } from "../organization-settings-revision.ts";
import { useRouter } from "../router.tsx";

/**
 * Route `settings`: the per-user dev session limit (`admin`), ownership
 * transfer and organization deletion (`owner`).
 */
export function SettingsPage() {
  const { t } = useI18n();
  const { role } = useOrg();
  const { mount } = useRouter();
  return (
    <>
      <PageHeader title={t("settings.title")} />
      <DevSessionLimit />
      {!mount && can(role, Permission.TransferOwnership) ? (
        <OwnerActions />
      ) : null}
    </>
  );
}

/**
 * A rejected dev session limit save whose edit the user can recover. The query
 * client keeps it until a Settings page shows it, so a failure that arrives
 * on another page is not lost.
 */
interface FailedDevSessionLimitSave {
  generation: number;
  value: number | null;
  error: unknown;
}

interface FailedDevSessionLimitStore {
  failures: Map<string, FailedDevSessionLimitSave>;
  listeners: Map<string, Set<() => void>>;
  generations: Map<string, number>;
  succeeded: Map<string, number>;
}

const failedDevSessionLimitStores = new WeakMap<
  QueryClient,
  FailedDevSessionLimitStore
>();

function failedDevSessionLimitStore(
  queryClient: QueryClient,
): FailedDevSessionLimitStore {
  let store = failedDevSessionLimitStores.get(queryClient);
  if (store === undefined) {
    store = {
      failures: new Map(),
      listeners: new Map(),
      generations: new Map(),
      succeeded: new Map(),
    };
    failedDevSessionLimitStores.set(queryClient, store);
  }
  return store;
}

function DevSessionLimit() {
  const i18n = useI18n();
  const { lang, t } = i18n;
  // The save can finish after the user left this page and changed the
  // language, so the provider holds the translator, not this component.
  const translateOnCompletion = useLatestTranslate();
  const { organizationId, organization } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const stored = organization.settings?.maxDevSessionsPerUser ?? null;
  const inputDraft = useRef<NumberInputDraft>(null);
  const [retainedFailure] = useState(() =>
    failedDevSessionLimitStore(queryClient).failures.get(organizationId),
  );
  const [draft, setDraft] = useState<
    { value: number | null; invalid: boolean } | undefined
  >(
    retainedFailure === undefined
      ? undefined
      : { value: retainedFailure.value, invalid: false },
  );
  const value = draft ? draft.value : stored;
  const hasChanges = draft !== undefined && (draft.invalid || value !== stored);
  const [error, setError] = useState<DevSessionLimitError>();
  const [failure, setFailure] = useState<unknown>(retainedFailure?.error);
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  // A save that failed on another page is shown eagerly when Settings opens
  // or reopens, and only restores the edit while the field is untouched.
  useLayoutEffect(() => {
    const store = failedDevSessionLimitStore(queryClient);
    const showFailure = () => {
      const failed = store.failures.get(organizationId);
      if (failed === undefined) return;
      store.failures.delete(organizationId);
      setDraft((current) =>
        current === undefined
          ? { value: failed.value, invalid: false }
          : current,
      );
      setFailure(failed.error);
    };
    let listeners = store.listeners.get(organizationId);
    if (listeners === undefined) {
      listeners = new Set();
      store.listeners.set(organizationId, listeners);
    }
    listeners.add(showFailure);
    // A retained failure shown by the initial state is consumed by this visit.
    store.failures.delete(organizationId);
    showFailure();
    return () => {
      listeners.delete(showFailure);
      if (listeners.size === 0) store.listeners.delete(organizationId);
    };
  }, [queryClient, organizationId]);
  const organizationQueryKey = () =>
    createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId },
      transport,
      cardinality: "finite",
    });
  // The mutation cache outlives a Settings visit. Match only saves for this
  // organization on the current transport, regardless of the submitted value.
  const mutationKey = createConnectQueryKey({
    schema: OrganizationService.method.updateOrganizationSettings,
    input: { organizationId },
    transport,
    cardinality: "finite",
  });
  const saveFilter = { mutationKey, exact: true };
  const saving = useIsMutating(saveFilter) > 0;
  const update = useMutation(
    OrganizationService.method.updateOrganizationSettings,
    {
      mutationKey,
      // Without a settings revision (a control plane that reports none), a
      // save reply is applied only while the cached organization is the one
      // that the save started from. Remember that organization.
      onMutate: () => {
        const query = queryClient
          .getQueryCache()
          .find({ queryKey: organizationQueryKey(), exact: true });
        return query
          ? { query, dataUpdateCount: query.state.dataUpdateCount }
          : undefined;
      },
      onSuccess: async (saved, request, started) => {
        const confirmed = saved.organization;
        if (confirmed) {
          const queryKey = organizationQueryKey();
          const query = queryClient
            .getQueryCache()
            .find({ queryKey, exact: true });
          // Keep the confirmed settings available if the follow-up read fails.
          // With a revision, apply them unless the cache already holds the
          // same or a newer revision, in whichever order the replies arrived.
          const apply =
            confirmed.settingsRevision > 0n
              ? query !== undefined
              : started !== undefined &&
                query === started.query &&
                query.state.dataUpdateCount === started.dataUpdateCount;
          if (apply) {
            queryClient.setQueryData(queryKey, (current) =>
              current?.organization &&
              (confirmed.settingsRevision > 0n
                ? isNewerSettings(confirmed, current.organization)
                : true)
                ? {
                    ...current,
                    organization: {
                      ...current.organization,
                      settings: confirmed.settings,
                      settingsRevision: confirmed.settingsRevision,
                    },
                  }
                : current,
            );
          }
        }
        // The settings change records an audit event, so refresh the audit
        // events of the organization that the request named.
        await Promise.all([
          invalidateServices(queryClient, OrganizationService),
          refreshAuditEventsAfterWrite(
            queryClient,
            transport,
            request.organizationId!,
          ),
        ]);
      },
    },
  );
  useEffect(() => {
    const input = inputDraft.current;
    if (!input) return;
    const parsed = input.parsedValue();
    const invalid = input.isInvalid();
    setDraft((current) =>
      current && (current.value !== parsed || current.invalid !== invalid)
        ? { value: parsed, invalid }
        : current,
    );
    setError((shown) => (invalid ? shown : undefined));
  }, [lang]);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!hasChanges || queryClient.isMutating(saveFilter) > 0) return;
    const input = inputDraft.current;
    const submitted = input ? input.parsedValue() : value;
    const found = devSessionLimitError(
      input?.isInvalid() ? Number.NaN : submitted,
    );
    if (found !== undefined) {
      setError(found);
      return;
    }
    if (submitted === stored) return;
    const store = failedDevSessionLimitStore(queryClient);
    setFailure(undefined);
    store.failures.delete(organizationId);
    const generation = (store.generations.get(organizationId) ?? 0) + 1;
    store.generations.set(organizationId, generation);
    try {
      await update.mutateAsync({
        organizationId,
        settings:
          submitted === null ? {} : { maxDevSessionsPerUser: submitted },
        updateMask: create(FieldMaskSchema, {
          paths: ["max_dev_sessions_per_user"],
        }),
      });
      const succeeded = store.succeeded.get(organizationId) ?? 0;
      if (generation > succeeded) {
        store.succeeded.set(organizationId, generation);
      }
      const failed = store.failures.get(organizationId);
      if (failed !== undefined && failed.generation < generation) {
        store.failures.delete(organizationId);
      }
      // Each edit creates a new draft, even if it returns to the submitted value.
      setDraft((current) => (current === draft ? undefined : current));
      setError(undefined);
      setFailure(undefined);
      toast.success(
        translateOnCompletion(
          submitted === null
            ? "settings.devSessionLimit.removed"
            : "settings.devSessionLimit.saved",
        ),
      );
    } catch (saveError) {
      if ((store.succeeded.get(organizationId) ?? 0) > generation) return;
      if (mounted.current) {
        setFailure(saveError);
        return;
      }
      store.failures.set(organizationId, {
        generation,
        value: submitted,
        error: saveError,
      });
      const listeners = [...(store.listeners.get(organizationId) ?? [])];
      // A page that is not Settings needs a toast; a mounted Settings page
      // shows the inline notice and restored edit below.
      if (listeners.length === 0) {
        toast.error(errorMessage(saveError, translateOnCompletion));
      }
      for (const listener of listeners) listener();
    }
  };
  return (
    <section className="section" aria-labelledby="limit-title">
      <h2 id="limit-title">{t("settings.devSessionLimit.title")}</h2>
      <p className="muted">{t("settings.devSessionLimit.description")}</p>
      <form className="inline-form" onSubmit={submit} noValidate>
        <NumberInput
          label={t("settings.devSessionLimit.label")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          locale={lang}
          value={value}
          onValueChange={(v) => {
            setDraft({ value: v, invalid: false });
            setError(undefined);
          }}
          onDraftChange={(invalid) => {
            // The SDK emits no numeric change for text outside the bounds.
            setDraft((current) =>
              invalid || current?.invalid
                ? { value: current ? current.value : stored, invalid }
                : current,
            );
            setError(undefined);
          }}
          min={1}
          max={DEV_SESSION_LIMIT_MAX}
          draftRef={inputDraft}
          validateDraftBounds
          error={error && localizeDevSessionLimitError(error, i18n)}
          autoFocus
        />
        <Button type="submit" disabled={!hasChanges || saving}>
          {t("settings.devSessionLimit.save")}
        </Button>
      </form>
      {failure !== undefined ? <ErrorNotice error={failure} /> : null}
    </section>
  );
}

function OwnerActions() {
  const { t } = useI18n();
  const { organizationId, name } = useOrg();
  const { navigate } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const roster = useMembers(organizationId);
  const transfer = useMutation(OrganizationService.method.transferOwnership, {
    // The former owner stays an admin and can open Audit at once, so refresh
    // the audit events of the organization that the request named.
    onSuccess: async (_response, request) => {
      await Promise.all([
        invalidateServices(queryClient, OrganizationService, MemberService),
        refreshAuditEventsAfterWrite(
          queryClient,
          transport,
          request.organizationId!,
        ),
      ]);
    },
  });
  const remove = useMutation(OrganizationService.method.deleteOrganization);
  const [target, setTarget] = useState<string | null>(null);
  const [transferTarget, setTransferTarget] = useState<string | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const hasRoster = roster.hasData && !showsFullError(roster.query);
  const candidates = hasRoster
    ? roster.members.filter((m) => m.role !== Role.OWNER)
    : [];
  const candidate = candidates.find((m) => m.userId === target);
  const transferCandidate =
    candidate?.userId === transferTarget ? candidate : undefined;
  if (transferTarget !== null && transferCandidate === undefined) {
    setTransferTarget(null);
  }

  return (
    <>
      <section className="section" aria-labelledby="transfer-title">
        <h2 id="transfer-title">{t("settings.transfer.title")}</h2>
        <p className="muted">{t("settings.transfer.description")}</p>
        <MemberListStatus roster={roster} />
        <div className="inline-form">
          <Select
            className="ownership-transfer-picker"
            disabled={!hasRoster}
            label={t("settings.transfer.newOwner")}
            placeholder={t("settings.transfer.placeholder")}
            value={candidate?.userId ?? null}
            onValueChange={setTarget}
          >
            {candidates.map((m) => (
              <SelectOption key={m.userId} value={m.userId}>
                {memberIdentity(m)}
              </SelectOption>
            ))}
          </Select>
          <Button
            variant={ButtonVariant.Secondary}
            disabled={candidate === undefined}
            onClick={() => setTransferTarget(candidate?.userId ?? null)}
          >
            {t("settings.transfer.action")}
          </Button>
        </div>
      </section>
      <section className="section danger-zone" aria-labelledby="delete-title">
        <h2 id="delete-title">{t("settings.delete.title")}</h2>
        <p className="muted">{t("settings.delete.description")}</p>
        <Button
          variant={ButtonVariant.Danger}
          onClick={() => setConfirmDelete(true)}
        >
          {t("settings.delete.title")}
        </Button>
      </section>
      <ConfirmDialog
        open={transferCandidate !== undefined}
        onOpenChange={(open) => {
          if (!open) setTransferTarget(null);
        }}
        title={t("settings.transferDialog.title", {
          name: candidate ? memberIdentity(candidate) : "",
        })}
        description={t("settings.transferDialog.description")}
        confirmLabel={t("settings.transfer.title")}
        onConfirm={async () => {
          if (transferCandidate === undefined) return;
          // The render that created this callback can be older than the
          // roster in the cache. Check the target against the cache again.
          const current = currentRoster(
            queryClient,
            roster.queryKey,
          )?.members.find((m) => m.userId === transferCandidate.userId);
          if (current === undefined || current.role === Role.OWNER) {
            setTransferTarget(null);
            return;
          }
          await transfer.mutateAsync({
            organizationId,
            userId: current.userId,
          });
        }}
      />
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t("settings.deleteDialog.title", { name })}
        description={t("settings.deleteDialog.description")}
        confirmLabel={t("settings.delete.title")}
        onConfirm={async (opening) => {
          await remove.mutateAsync({ organizationId });
          // Refreshing the old route can unmount the confirmation.
          if (opening.isCurrent()) navigate("/");
          await invalidateServices(queryClient, OrganizationService);
        }}
      />
    </>
  );
}
