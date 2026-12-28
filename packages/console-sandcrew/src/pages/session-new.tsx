// SPDX-License-Identifier: Apache-2.0
import { useMutation, useQuery } from "@connectrpc/connect-query";
import { ConfigOptionCategory } from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
} from "@delino/sandcrew-protos/v1/common_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { Textarea } from "delino-ui/textarea";
import { type FormEvent, useState } from "react";
import { invalidateServices } from "../api.ts";
import { useCreationRequestIds } from "../creation-request.ts";
import {
  useRunnerProfiles,
  useSessionSecrets,
  useVendorCredentials,
} from "../queries.ts";
import { canManageOrganization, useOrg } from "../components/shell.tsx";
import {
  ErrorNotice,
  IncompleteSessionReplyNotice,
  Loading,
  PageHeader,
  QueryBoundary,
  useLeaveOnOrganizationLoss,
} from "../components/ui.tsx";
import { profileSummary, VENDORS, vendorName } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { Link, orgPath, RouteId, sessionPath, useRouter } from "../router.tsx";
import { shouldAutoFocus } from "../viewport.ts";

/** The longest session label. */
export const LABEL_LIMIT = 100;

/** The select value for "use the agent's default". */
const AGENT_DEFAULT = "";

/** Route `SESSION_NEW`: the new-session form. */
export function SessionNewPage() {
  const { organizationId, role, userId } = useOrg();
  const { navigate, isCurrentVisit } = useRouter();
  const i18n = useI18n();
  const { t } = i18n;
  const queryClient = useQueryClient();
  const profiles = useRunnerProfiles(organizationId);
  const credentials = useVendorCredentials(organizationId);
  const secrets = useSessionSecrets(organizationId);
  // These reads run even when the form does not render, so the page, not the
  // form, watches them for a lost organization.
  useLeaveOnOrganizationLoss(credentials.error);
  useLeaveOnOrganizationLoss(secrets.error);

  const [vendor, setVendor] = useState(AgentVendor.CLAUDE_CODE);
  const [explicitProfileId, setExplicitProfileId] = useState<string>();
  const [message, setMessage] = useState("");
  const [label, setLabel] = useState("");
  const [secretIds, setSecretIds] = useState<ReadonlySet<string>>(new Set());
  const [modeId, setModeId] = useState(AGENT_DEFAULT);
  const [optionValues, setOptionValues] = useState(
    () => new Map<string, string>(),
  );
  const [errors, setErrors] = useState<{
    message?: MessageKey;
    label?: MessageKey;
  }>({});
  // A reply without a session id is not a request error, so the mutation
  // has no error to show for it.
  const [incompleteReply, setIncompleteReply] = useState(false);
  const options = useQuery(SessionService.method.getAgentOptions, {
    organizationId,
    vendor,
  });
  useLeaveOnOrganizationLoss(options.error);
  const create = useMutation(SessionService.method.createSession, {
    onSuccess: () => invalidateServices(queryClient, SessionService),
  });
  const requestIds = useCreationRequestIds();

  const selectable = (profiles.data ?? []).filter(
    (p) => p.allowed && p.selectable,
  );
  const selectedProfile =
    explicitProfileId === undefined
      ? selectable[0]
      : selectable.find((p) => p.runnerProfileId === explicitProfileId);
  const hasCredential = (credentials.data ?? []).some(
    (c) =>
      c.vendor === vendor &&
      (c.scope === CredentialScope.ORGANIZATION ||
        (c.scope === CredentialScope.USER && c.ownerUserId === userId)),
  );
  const modelOptions = (options.data?.configOptions ?? []).filter(
    (o) => o.category === ConfigOptionCategory.MODEL,
  );
  const modes = options.data?.availableModes ?? [];
  const selectedModeId = modes.some((mode) => mode.modeId === modeId)
    ? modeId
    : AGENT_DEFAULT;
  const selectedOptionValues = new Map(
    modelOptions.flatMap(({ configOptionId, values }) => {
      const valueId = optionValues.get(configOptionId);
      return valueId !== undefined &&
        values.some((value) => value.valueId === valueId)
        ? [[configOptionId, valueId] as const]
        : [];
    }),
  );
  // React Query keeps the last successful response during a failed refresh.
  // Clear removed choices so they stay cleared if the agent offers them again.
  if (options.data !== undefined) {
    if (selectedModeId !== modeId) setModeId(selectedModeId);
    if (selectedOptionValues.size !== optionValues.size) {
      setOptionValues(selectedOptionValues);
    }
  }

  const availableSecretIds = new Set(
    secrets.data?.map((secret) => secret.sessionSecretId),
  );
  const selectedSecretIds = [...secretIds].filter((id) =>
    availableSecretIds.has(id),
  );
  // React Query retains the last successful list during a failed refresh.
  if (
    secrets.data !== undefined &&
    selectedSecretIds.length !== secretIds.size
  ) {
    setSecretIds(new Set(selectedSecretIds));
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (create.isPending || selectedProfile === undefined) return;
    const text = message.trim();
    const trimmedLabel = label.trim();
    const nextErrors: typeof errors = {};
    if (text === "") nextErrors.message = "newSession.error.message";
    if ([...trimmedLabel].length > LABEL_LIMIT) {
      nextErrors.label = "newSession.error.label";
    }
    setErrors(nextErrors);
    if (nextErrors.message || nextErrors.label) return;
    setIncompleteReply(false);
    // The user can leave the form while the session starts; the redirect
    // then must not pull them away from the page they went to.
    const stillHere = isCurrentVisit;
    const request = {
      organizationId,
      vendor,
      runnerProfileId: selectedProfile.runnerProfileId,
      firstMessage: text,
      label: trimmedLabel,
      // Sorted, so that the order of the choices does not make a retry of the
      // same selection a different request.
      sessionSecretIds: [...selectedSecretIds].sort(),
      modeId: selectedModeId,
      configOptions: Array.from(
        selectedOptionValues,
        ([configOptionId, valueId]) => ({
          configOptionId,
          valueId,
        }),
      ),
    };
    try {
      const res = await create.mutateAsync({
        ...request,
        clientRequestId: requestIds.idFor(request),
      });
      if (!stillHere()) return;
      const sessionId = res.session?.sessionId;
      if (sessionId === undefined || sessionId === "") {
        // Keep the form and its draft; the user can try again.
        setIncompleteReply(true);
        return;
      }
      navigate(sessionPath(organizationId, sessionId));
    } catch {
      // The form shows the mutation error.
    }
  };

  return (
    <>
      <PageHeader
        title={t("nav.newSession")}
        description={t("newSession.description")}
      />
      <QueryBoundary
        query={profiles}
        loading={t("profiles.loading")}
        organizationScoped
      >
        {() =>
          selectable.length === 0 ? (
            <NoProfileNotice
              canManage={canManageOrganization(role)}
              organizationId={organizationId}
            />
          ) : (
            <form
              className="form new-session-form"
              onSubmit={submit}
              noValidate
            >
              <section className="section form-card">
                <Textarea
                  label={t("newSession.firstMessage")}
                  description={t("newSession.firstMessageHelp")}
                  value={message}
                  onValueChange={(v: string) => {
                    setMessage(v);
                    setErrors((e) => ({ ...e, message: undefined }));
                  }}
                  error={
                    errors.message === undefined ? undefined : t(errors.message)
                  }
                  autoFocus={shouldAutoFocus()}
                  autoResize
                  rows={4}
                />
                <TextField
                  label={t("newSession.label")}
                  description={t("newSession.labelHelp")}
                  value={label}
                  onValueChange={(v: string) => {
                    setLabel(v);
                    setErrors((e) => ({ ...e, label: undefined }));
                  }}
                  error={
                    errors.label === undefined
                      ? undefined
                      : t(errors.label, { limit: LABEL_LIMIT })
                  }
                  autoComplete="off"
                />
              </section>
              <section className="section form-card">
                <div className="field-row">
                  <Select
                    label={t("newSession.agent")}
                    value={String(vendor)}
                    onValueChange={(v) => {
                      if (v === null) return;
                      setVendor(Number(v) as AgentVendor);
                      setModeId(AGENT_DEFAULT);
                      setOptionValues(new Map());
                    }}
                  >
                    {VENDORS.map((v) => (
                      <SelectOption key={v} value={String(v)}>
                        {vendorName(v, t)}
                      </SelectOption>
                    ))}
                  </Select>
                  <Select
                    label={t("newSession.runnerProfile")}
                    description={
                      selectedProfile === undefined
                        ? undefined
                        : profileSummary(selectedProfile, i18n)
                    }
                    value={selectedProfile?.runnerProfileId ?? null}
                    error={
                      selectedProfile === undefined
                        ? t("newSession.error.runnerProfile")
                        : undefined
                    }
                    onValueChange={(v) => {
                      if (v !== null) setExplicitProfileId(v);
                    }}
                    onOpenChange={(open, details) => {
                      if (!open && details.reason === "item-press") {
                        // Selecting the displayed default does not change the value.
                        setExplicitProfileId(
                          (current) =>
                            current ?? selectedProfile?.runnerProfileId,
                        );
                      }
                    }}
                  >
                    {selectable.map((p) => (
                      <SelectOption
                        key={p.runnerProfileId}
                        value={p.runnerProfileId}
                      >
                        {p.name}
                      </SelectOption>
                    ))}
                  </Select>
                </div>
                {/* A failed credential read is not a missing credential: show
                    the failure and its retry instead of the notice. */}
                <QueryBoundary
                  query={credentials}
                  loading={t("credentials.loading")}
                >
                  {() =>
                    hasCredential ? null : (
                      <div className="notice notice-warning" role="alert">
                        <p>
                          {t("newSession.noCredential", {
                            vendor: vendorName(vendor, t),
                          })}
                        </p>
                        <Link
                          to={orgPath(RouteId.SettingsUser, organizationId)}
                        >
                          {t("newSession.addCredential")}
                        </Link>
                      </div>
                    )
                  }
                </QueryBoundary>
                {options.isPending ? (
                  <Loading label={t("newSession.loadingOptions")} />
                ) : null}
                {options.isError ? (
                  <ErrorNotice
                    title={t("newSession.error.options")}
                    error={options.error}
                    onRetry={() =>
                      void options.refetch({ cancelRefetch: false })
                    }
                  />
                ) : null}
                {modes.length > 0 || modelOptions.length > 0 ? (
                  <div className="field-row">
                    {modes.length > 0 ? (
                      <Select
                        label={t("newSession.mode")}
                        value={selectedModeId}
                        onValueChange={(v) => setModeId(v ?? AGENT_DEFAULT)}
                      >
                        <SelectOption value={AGENT_DEFAULT}>
                          {t("chat.agentDefaultMode")}
                        </SelectOption>
                        {modes.map((m) => (
                          <SelectOption key={m.modeId} value={m.modeId}>
                            {m.name}
                          </SelectOption>
                        ))}
                      </Select>
                    ) : null}
                    {modelOptions.map((o) => (
                      <Select
                        key={o.configOptionId}
                        label={o.name}
                        value={
                          selectedOptionValues.get(o.configOptionId) ??
                          AGENT_DEFAULT
                        }
                        onValueChange={(v) =>
                          setOptionValues((current) => {
                            const next = new Map(current);
                            if (v === null || v === AGENT_DEFAULT) {
                              next.delete(o.configOptionId);
                            } else {
                              next.set(o.configOptionId, v);
                            }
                            return next;
                          })
                        }
                      >
                        <SelectOption value={AGENT_DEFAULT}>
                          {t("chat.agentDefaultMode")}
                        </SelectOption>
                        {o.values.map((value) => (
                          <SelectOption
                            key={value.valueId}
                            value={value.valueId}
                          >
                            {value.name}
                          </SelectOption>
                        ))}
                      </Select>
                    ))}
                  </div>
                ) : null}
                <fieldset className="fieldset secrets-fieldset">
                  <legend>{t("secrets.title")}</legend>
                  <p className="muted">{t("newSession.secretsHelp")}</p>
                  <QueryBoundary query={secrets} loading={t("secrets.loading")}>
                    {(list) =>
                      list.length === 0 ? (
                        <p className="muted">
                          {t("newSession.noSecrets")}{" "}
                          <Link
                            to={`${orgPath(RouteId.SettingsUser, organizationId)}?tab=secrets`}
                          >
                            {t("newSession.addSecret")}
                          </Link>
                        </p>
                      ) : (
                        <div className="checkbox-list checkbox-inset">
                          {list.map((s) => (
                            <Checkbox
                              key={s.sessionSecretId}
                              label={s.name}
                              checked={secretIds.has(s.sessionSecretId)}
                              onCheckedChange={(checked) =>
                                setSecretIds((current) => {
                                  const next = new Set(current);
                                  if (checked === true) {
                                    next.add(s.sessionSecretId);
                                  } else {
                                    next.delete(s.sessionSecretId);
                                  }
                                  return next;
                                })
                              }
                            />
                          ))}
                        </div>
                      )
                    }
                  </QueryBoundary>
                </fieldset>
              </section>
              {create.error ? <ErrorNotice error={create.error} /> : null}
              {incompleteReply ? <IncompleteSessionReplyNotice /> : null}
              <div className="form-actions">
                <Button
                  type="submit"
                  disabled={
                    create.isPending ||
                    !hasCredential ||
                    selectedProfile === undefined
                  }
                >
                  {t("newSession.start")}
                </Button>
              </div>
            </form>
          )
        }
      </QueryBoundary>
    </>
  );
}

function NoProfileNotice({
  canManage,
  organizationId,
}: {
  canManage: boolean;
  organizationId: string;
}) {
  const { t } = useI18n();
  return (
    <div className="empty">
      <p className="empty-title">{t("newSession.noProfile.title")}</p>
      {canManage ? (
        <p className="muted">
          {t("newSession.noProfile.manager")}{" "}
          <Link to={orgPath(RouteId.SettingsOrg, organizationId)}>
            {t("newSession.noProfile.goToSettings")}
          </Link>
        </p>
      ) : (
        <p className="muted">{t("newSession.noProfile.member")}</p>
      )}
    </div>
  );
}
