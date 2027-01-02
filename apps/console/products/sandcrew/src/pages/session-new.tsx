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
import {
  type FormEvent,
  type KeyboardEvent,
  useEffect,
  useRef,
  useState,
} from "react";
import { MAX_CHOICE_ID_CHARACTERS, validChoiceId } from "../agent-choice-id.ts";
import { agentChoiceLabels, agentOptionLabel } from "../agent-choice-labels.ts";
import { invalidateServices } from "../api.ts";
import { useCreationRequestIds } from "../creation-request.ts";
import {
  AGENT_DEFAULT,
  newSessionDraftKey,
  useNewSessionDraft,
} from "../new-session-draft.tsx";
import {
  useRunnerProfiles,
  useSessionSecrets,
  useVendorCredentials,
} from "../queries.ts";
import { credentialFor } from "../components/credentials.tsx";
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
const LABEL_LIMIT = 100;

/**
 * An option value for an advertised choice whose ID is empty. The pickers
 * reserve AGENT_DEFAULT for the agent default, so an empty-ID choice gets an
 * internal value and stays disabled instead of acting as the default.
 */
function unavailableChoiceValue(
  kind: "mode" | "model",
  index: number,
  usedIds: ReadonlySet<string>,
): string {
  let value = `__sandcrew_unavailable_${kind}_${index}__`;
  while (usedIds.has(value)) value = `_${value}`;
  return value;
}

/**
 * Whether the first-message field takes focus after the form opens. This runs
 * after the shell's layout effect has moved focus to the page heading for an
 * in-console navigation, so a cached navigation yields the heading and gets
 * the field focus. A runner-profile refresh can open the form while the user
 * holds focus in another control, such as an open organization switcher menu,
 * and must not move the keyboard away from it.
 */
function shouldFocusFirstMessage(): boolean {
  if (!shouldAutoFocus()) return false;
  const active = document.activeElement;
  if (active === null || active === document.body) return true;
  return active.isConnected && active.matches("main h1");
}

/** Whether a printable key starts the label in the picker's typeahead. */
function typeaheadMatchesLabel(label: string, key: string): boolean {
  return label.trim().toLocaleLowerCase().startsWith(key.toLocaleLowerCase());
}

/** Route `SESSION_NEW`: the new-session form. */
export function SessionNewPage() {
  const { organizationId, userId } = useOrg();
  const draftKey = newSessionDraftKey(organizationId, userId);
  // Each organization and user has its own form, so no field, error or request
  // ID carries over to another one.
  return <NewSessionForm key={draftKey} draftKey={draftKey} />;
}

function NewSessionForm({ draftKey }: { draftKey: string }) {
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

  const { draft, setDraft, beginCreation } = useNewSessionDraft(draftKey);
  const {
    vendor,
    explicitProfileId,
    message,
    label,
    secretIds,
    modeId,
    optionValues,
  } = draft;
  const [errors, setErrors] = useState<{
    message?: MessageKey;
    label?: MessageKey;
  }>({});
  const [validationAttempt, setValidationAttempt] = useState(0);
  const [clearedAgentChoices, setClearedAgentChoices] = useState<{
    mode: boolean;
    model: boolean;
  }>({ mode: false, model: false });
  const firstMessageRef = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (validationAttempt === 0) return;
    const firstInvalid = document.querySelector<HTMLElement>(
      ".new-session-form [aria-invalid='true']",
    );
    firstInvalid?.scrollIntoView({ block: "center" });
    firstInvalid?.focus();
  }, [validationAttempt]);
  // A reply without a session id is not a request error, so the mutation
  // has no error to show for it. The vendor keeps the notice with its attempt.
  const [incompleteReplyVendor, setIncompleteReplyVendor] =
    useState<AgentVendor>();
  const options = useQuery(SessionService.method.getAgentOptions, {
    organizationId,
    vendor,
  });
  useLeaveOnOrganizationLoss(options.error);
  const create = useMutation(SessionService.method.createSession, {
    onSuccess: () => {
      // Start the cache refresh without awaiting it. Invalidating the service
      // refetches the active agent options read; awaiting it keeps the form
      // busy and delays the returned session or the incomplete-reply notice
      // until that read settles.
      void invalidateServices(queryClient, SessionService);
    },
  });
  const requestIds = useCreationRequestIds();
  // A response can settle after the user changed the agent. Show the request
  // error only for the vendor it was submitted with.
  const creationError =
    create.error !== undefined && create.variables?.vendor === vendor
      ? create.error
      : undefined;
  const pending = create.isPending;

  const selectable = (profiles.data ?? []).filter(
    (p) => p.allowed && p.selectable,
  );
  const selectedProfile =
    explicitProfileId === undefined
      ? selectable[0]
      : selectable.find((p) => p.runnerProfileId === explicitProfileId);
  const formOpen = selectable.length > 0;
  // The picker error can be offscreen when a refresh removes the chosen
  // profile while the user types. Announce the blocking change in a live
  // region that is present before it happens, without moving focus.
  const chosenProfileUnavailable =
    formOpen &&
    explicitProfileId !== undefined &&
    selectedProfile === undefined;
  // Focus after the shell's layout effect moves focus to the page heading for
  // an in-console navigation. With cached profiles the form mounts in that
  // same commit, so focusing during commit would still see the activated
  // sidebar link. A background profile refresh leaves the user's focus in an
  // open menu or another control, and the predicate keeps it there.
  useEffect(() => {
    if (!formOpen || !shouldFocusFirstMessage()) return;
    firstMessageRef.current?.focus();
  }, [formOpen]);
  const listedCredentials = credentials.data ?? [];
  const personal = credentialFor(
    listedCredentials,
    CredentialScope.USER,
    vendor,
    userId,
  );
  const organization = credentialFor(
    listedCredentials,
    CredentialScope.ORGANIZATION,
    vendor,
    userId,
  );
  const hasCredential = personal !== undefined || organization !== undefined;
  // React Query keeps the last successful response during a failed refresh.
  // A failed read confirms no choices, so the form uses the agent defaults.
  const confirmedOptions = options.isError ? undefined : options.data;
  const modelOptions = (confirmedOptions?.configOptions ?? []).filter(
    (o) => o.category === ConfigOptionCategory.MODEL,
  );
  const modes = confirmedOptions?.availableModes ?? [];
  const modeLabels = agentChoiceLabels(
    modes.map((m) => ({
      id: m.modeId,
      name: m.name,
      description: m.description,
    })),
    [t("chat.agentDefaultMode")],
  );
  const modeIds = new Set(modes.map((mode) => mode.modeId));
  const modeChoices = modes.map((mode, index) => ({
    mode,
    value:
      mode.modeId === ""
        ? unavailableChoiceValue("mode", index, modeIds)
        : mode.modeId,
    disabled: mode.modeId === "",
  }));
  const selectedModeId = modes.some((mode) => mode.modeId === modeId)
    ? modeId
    : AGENT_DEFAULT;
  // CreateSession rejects a mode or configuration choice whose ID the control
  // plane does not accept. Mark the selection instead of sending that request.
  const selectedMode = modes.find((mode) => mode.modeId === selectedModeId);
  const modeError =
    selectedModeId !== AGENT_DEFAULT &&
    selectedMode !== undefined &&
    !validChoiceId(selectedModeId)
      ? t("newSession.error.choice", {
          choice: modeLabels.get(selectedMode.modeId) ?? selectedMode.name,
          limit: MAX_CHOICE_ID_CHARACTERS,
        })
      : undefined;
  const selectedOptionValues = new Map(
    modelOptions.flatMap(({ configOptionId, values }) => {
      const valueId = optionValues.get(configOptionId);
      return valueId !== undefined &&
        values.some((value) => value.valueId === valueId)
        ? [[configOptionId, valueId] as const]
        : [];
    }),
  );
  const modelFields = modelOptions.map((option) => {
    const labels = agentChoiceLabels(
      option.values.map((value) => ({
        id: value.valueId,
        name: value.name,
        description: value.description,
      })),
      [t("chat.agentDefaultModel")],
    );
    const label =
      agentOptionLabel({
        id: option.configOptionId,
        name: option.name,
        description: option.description,
      }) || t("chat.options.category.model");
    const valueIds = new Set(option.values.map((value) => value.valueId));
    const valueChoices = option.values.map((value, index) => ({
      value,
      optionValue:
        value.valueId === ""
          ? unavailableChoiceValue("model", index, valueIds)
          : value.valueId,
      disabled: value.valueId === "",
    }));
    const selectedValueId = selectedOptionValues.get(option.configOptionId);
    let error: string | undefined;
    if (selectedValueId !== undefined) {
      if (!validChoiceId(option.configOptionId)) {
        error = t("newSession.error.optionSetting", {
          limit: MAX_CHOICE_ID_CHARACTERS,
        });
      } else if (!validChoiceId(selectedValueId)) {
        const selectedValue = option.values.find(
          (value) => value.valueId === selectedValueId,
        );
        error = t("newSession.error.choice", {
          choice:
            labels.get(selectedValueId) ??
            selectedValue?.name ??
            selectedValueId,
          limit: MAX_CHOICE_ID_CHARACTERS,
        });
      }
    }
    return { option, labels, label, error, valueChoices };
  });
  const invalidChoice =
    modeError !== undefined ||
    modelFields.some((field) => field.error !== undefined);
  // Clear choices that the agent no longer advertises, and the unconfirmed
  // choices of a failed read, so they stay cleared if the agent offers them
  // again. A successful refresh that clears a selection announces it through
  // the persistent polite status region, without moving focus.
  const reconcileOptions = options.data !== undefined || options.isError;
  const clearedMode = reconcileOptions && selectedModeId !== modeId;
  const clearedModel =
    reconcileOptions && selectedOptionValues.size !== optionValues.size;
  if (clearedMode || clearedModel) {
    setDraft((d) => ({
      ...d,
      modeId: selectedModeId,
      optionValues: selectedOptionValues,
    }));
    if (confirmedOptions !== undefined) {
      setClearedAgentChoices((choices) => ({
        mode: choices.mode || clearedMode,
        model: choices.model || clearedModel,
      }));
    }
  }
  const agentDefaultsAnnouncement =
    clearedAgentChoices.mode && clearedAgentChoices.model
      ? "newSession.announce.agentDefaults.both"
      : clearedAgentChoices.mode
        ? "newSession.announce.agentDefaults.mode"
        : clearedAgentChoices.model
          ? "newSession.announce.agentDefaults.model"
          : undefined;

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
    setDraft((d) => ({ ...d, secretIds: new Set(selectedSecretIds) }));
  }
  // A cached list can still include a choice that the refresh will remove.
  const restoring =
    (secretIds.size > 0 &&
      (secrets.data === undefined || secrets.isFetching)) ||
    ((options.isPending || options.isFetching) &&
      (modeId !== AGENT_DEFAULT || optionValues.size > 0));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (create.isPending || restoring || selectedProfile === undefined) return;
    // Keep the entered first message unchanged so indentation and trailing
    // whitespace reach the agent; only whitespace-only text is rejected.
    const text = message;
    const trimmedLabel = label.trim();
    const nextErrors: typeof errors = {};
    if (text.trim() === "") nextErrors.message = "newSession.error.message";
    if (
      [...trimmedLabel].length > LABEL_LIMIT ||
      /\p{Cc}/u.test(trimmedLabel)
    ) {
      nextErrors.label = "newSession.error.label";
    }
    setErrors(nextErrors);
    if (nextErrors.message || nextErrors.label || invalidChoice) {
      setValidationAttempt((attempt) => attempt + 1);
      return;
    }
    setIncompleteReplyVendor(undefined);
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
      // Sorted by option ID, so that a refresh that reorders the agent's
      // fields does not make a retry of the same selection a different
      // request.
      configOptions: Array.from(
        selectedOptionValues,
        ([configOptionId, valueId]) => ({
          configOptionId,
          valueId,
        }),
      ).sort((a, b) =>
        a.configOptionId < b.configOptionId
          ? -1
          : a.configOptionId > b.configOptionId
            ? 1
            : 0,
      ),
    };
    const creation = beginCreation();
    try {
      const res = await create.mutateAsync({
        ...request,
        clientRequestId: requestIds.idFor(request),
      });
      const sessionId = res.session?.sessionId;
      if (sessionId === undefined || sessionId === "") {
        // Keep the form and its draft; the user can try again.
        creation.failed();
        if (stillHere()) setIncompleteReplyVendor(request.vendor);
        return;
      }
      creation.created();
      if (stillHere()) navigate(sessionPath(organizationId, sessionId));
    } catch {
      // The form shows the mutation error.
      creation.failed();
    }
  };

  // Workaround: the picker reports only value changes, so typing a printable
  // key that selects the displayed default leaves explicitProfileId unset. The
  // closed picker does not open its list either, so onOpenChange cannot record
  // that choice. Record it before the picker handles the key, and let a key
  // that selects another profile record that profile through onValueChange.
  // Scope: the Runner profile picker. Remove it when the picker reports
  // choosing the current value from typeahead.
  const rememberTypedRunnerProfile = (
    event: KeyboardEvent<HTMLFormElement>,
  ) => {
    if (
      explicitProfileId !== undefined ||
      selectedProfile === undefined ||
      event.ctrlKey ||
      event.metaKey ||
      event.altKey ||
      event.key.length !== 1 ||
      event.key === " "
    ) {
      return;
    }
    const target = event.target;
    if (
      !(target instanceof HTMLElement) ||
      target.getAttribute("role") !== "combobox" ||
      target.getAttribute("aria-expanded") !== "false"
    ) {
      return;
    }
    const labelIds = target.getAttribute("aria-labelledby");
    if (
      labelIds === null ||
      !labelIds.split(" ").some((id) => {
        const label = document.getElementById(id);
        return (
          label !== null &&
          label.querySelector("[data-runner-profile-label]") !== null
        );
      })
    ) {
      return;
    }
    if (!typeaheadMatchesLabel(selectedProfile.name, event.key)) return;
    setDraft((d) =>
      d.explicitProfileId === undefined
        ? { ...d, explicitProfileId: selectedProfile.runnerProfileId }
        : d,
    );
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
          !formOpen ? (
            <NoProfileNotice
              canManage={canManageOrganization(role)}
              organizationId={organizationId}
            />
          ) : (
            <form
              className="form new-session-form"
              onSubmit={submit}
              onKeyDownCapture={rememberTypedRunnerProfile}
              noValidate
            >
              <div
                className="dui-sr-only"
                role="alert"
                aria-live="assertive"
                aria-atomic="true"
              >
                {chosenProfileUnavailable ? (
                  <span>{t("newSession.announce.runnerProfile")}</span>
                ) : null}
              </div>
              <section className="section form-card">
                <Textarea
                  ref={firstMessageRef}
                  label={t("newSession.firstMessage")}
                  description={t("newSession.firstMessageHelp")}
                  value={message}
                  onValueChange={(v: string) => {
                    setDraft((d) => ({ ...d, message: v }));
                    setErrors((e) => ({ ...e, message: undefined }));
                  }}
                  error={
                    errors.message === undefined ? undefined : t(errors.message)
                  }
                  autoResize
                  rows={4}
                />
                <TextField
                  label={t("newSession.label")}
                  description={t("newSession.labelHelp")}
                  value={label}
                  onValueChange={(v: string) => {
                    setDraft((d) => ({ ...d, label: v }));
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
                      // A failure from the previous agent does not belong to
                      // the new one. Do not reset a pending mutation, or Start
                      // session would accept a second request while it runs.
                      if (!create.isPending) create.reset();
                      setIncompleteReplyVendor(undefined);
                      setClearedAgentChoices({ mode: false, model: false });
                      setDraft((d) => ({
                        ...d,
                        vendor: Number(v) as AgentVendor,
                        modeId: AGENT_DEFAULT,
                        optionValues: new Map(),
                      }));
                    }}
                  >
                    {VENDORS.map((v) => (
                      <SelectOption key={v} value={String(v)}>
                        {vendorName(v, t)}
                      </SelectOption>
                    ))}
                  </Select>
                  <Select
                    label={
                      <span data-runner-profile-label="">
                        {t("newSession.runnerProfile")}
                      </span>
                    }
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
                      if (v !== null) {
                        setDraft((d) => ({ ...d, explicitProfileId: v }));
                      }
                    }}
                    onOpenChange={(open, details) => {
                      if (!open && details.reason === "item-press") {
                        // Selecting the displayed default does not change the value.
                        setDraft((d) => ({
                          ...d,
                          explicitProfileId:
                            d.explicitProfileId ??
                            selectedProfile?.runnerProfileId,
                        }));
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
                {/* A failed credential read is not a missing credential: name
                    the failed dependency and its retry instead of the notice. */}
                <QueryBoundary
                  query={credentials}
                  loading={t("credentials.loading")}
                  errorTitle={t("newSession.error.credentials")}
                  retryLabel={t("newSession.retry.credentials")}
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
                        error={modeError}
                        onValueChange={(v) => {
                          if (
                            v !== null &&
                            v !== AGENT_DEFAULT &&
                            !modes.some((mode) => mode.modeId === v)
                          ) {
                            return;
                          }
                          setClearedAgentChoices((choices) => ({
                            ...choices,
                            mode: false,
                          }));
                          setDraft((d) => ({
                            ...d,
                            modeId: v ?? AGENT_DEFAULT,
                          }));
                        }}
                      >
                        <SelectOption value={AGENT_DEFAULT}>
                          {t("chat.agentDefaultMode")}
                        </SelectOption>
                        {modeChoices.map(({ mode, value, disabled }, index) => (
                          <SelectOption
                            key={`${index}:${value}`}
                            value={value}
                            disabled={disabled}
                          >
                            {modeLabels.get(mode.modeId) ?? mode.name}
                          </SelectOption>
                        ))}
                      </Select>
                    ) : null}
                    {modelFields.map(
                      ({ option: o, labels, label, error, valueChoices }) => (
                        <Select
                          key={o.configOptionId}
                          label={label}
                          value={
                            selectedOptionValues.get(o.configOptionId) ??
                            AGENT_DEFAULT
                          }
                          error={error}
                          onValueChange={(v) => {
                            if (
                              v !== null &&
                              v !== AGENT_DEFAULT &&
                              !o.values.some((value) => value.valueId === v)
                            ) {
                              return;
                            }
                            setClearedAgentChoices((choices) => ({
                              ...choices,
                              model: false,
                            }));
                            setDraft((d) => {
                              const next = new Map(d.optionValues);
                              if (v === null || v === AGENT_DEFAULT) {
                                next.delete(o.configOptionId);
                              } else {
                                next.set(o.configOptionId, v);
                              }
                              return { ...d, optionValues: next };
                            });
                          }}
                        >
                          <SelectOption value={AGENT_DEFAULT}>
                            {t("chat.agentDefaultModel")}
                          </SelectOption>
                          {valueChoices.map(
                            ({ value, optionValue, disabled }, index) => (
                              <SelectOption
                                key={`${index}:${optionValue}`}
                                value={optionValue}
                                disabled={disabled}
                              >
                                {labels.get(value.valueId) ?? value.name}
                              </SelectOption>
                            ),
                          )}
                        </Select>
                      ),
                    )}
                  </div>
                ) : null}
                <fieldset className="fieldset secrets-fieldset">
                  <legend>{t("secrets.title")}</legend>
                  <p className="muted">{t("newSession.secretsHelp")}</p>
                  <QueryBoundary
                    query={secrets}
                    loading={t("secrets.loading")}
                    errorTitle={t("newSession.error.secrets")}
                    retryLabel={t("newSession.retry.secrets")}
                  >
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
                                setDraft((d) => {
                                  const next = new Set(d.secretIds);
                                  if (checked === true) {
                                    next.add(s.sessionSecretId);
                                  } else {
                                    next.delete(s.sessionSecretId);
                                  }
                                  return { ...d, secretIds: next };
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
              {creationError ? <ErrorNotice error={creationError} /> : null}
              {incompleteReplyVendor === vendor ? (
                <IncompleteSessionReplyNotice />
              ) : null}
              <div
                className="dui-sr-only"
                role="status"
                aria-live="polite"
                aria-atomic="true"
              >
                {pending
                  ? t("newSession.starting")
                  : agentDefaultsAnnouncement === undefined
                    ? null
                    : t(agentDefaultsAnnouncement)}
              </div>
              <div className="form-actions">
                <Button
                  type="submit"
                  disabled={
                    pending ||
                    restoring ||
                    !hasCredential ||
                    selectedProfile === undefined
                  }
                  focusableWhenDisabled={pending}
                  aria-busy={pending ? "true" : undefined}
                  data-pending={pending ? "" : undefined}
                >
                  {pending ? t("newSession.starting") : t("newSession.start")}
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
