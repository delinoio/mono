// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { FieldMaskSchema } from "@bufbuild/protobuf/wkt";
import {
  callUnaryMethod,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import { type InfiniteData, useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { PasswordInput } from "delino-ui/password-input";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import {
  AgentCredential,
  type AgentIntegration,
  AgentIntegrationService,
  type CreateAgentIntegrationRequestSchema,
  type ListAgentIntegrationsResponse,
  type UpdateAgentIntegrationRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import { AgentVendor } from "@delino/sandrun-protos/v1/common_pb";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { useState } from "react";
import {
  invalidateServices,
  isAgentIntegrationAbsent,
  refreshWorkSource,
  useAgentIntegrations,
} from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  CopyValue,
  Empty,
  FormDialog,
  Loading,
  QueryBoundary,
  usableQueryData,
} from "../components/ui.tsx";
import { credentialText, enumLabel, labels, vendorName } from "../format.ts";
import { type MessageKey, type Translate, useI18n } from "../i18n.ts";
import {
  AGENT_INTEGRATION_NAME_LIMIT,
  DisplayNameError,
  trimDisplayName,
  validateDisplayName,
} from "../name.ts";
import { can, Permission } from "../roles.ts";
import { useOpenerFocus } from "../use-opener-focus.ts";

const VENDORS = [
  AgentVendor.CLAUDE_CODE,
  AgentVendor.CURSOR,
  AgentVendor.OPENAI_CODEX,
  AgentVendor.DEVIN,
];

/** The credential fields of each vendor, in the order of the protos contract. */
export const VENDOR_CREDENTIALS: Record<
  AgentVendor,
  readonly {
    key: CredentialKey;
    credential: AgentCredential;
    /** The catalog key of the field label; `{scope}` names an API scope. */
    label: MessageKey;
    /** The catalog key of the accessible name of the show toggle. */
    show: MessageKey;
    /** The catalog key of the error of an empty field. */
    required: MessageKey;
  }[]
> = {
  [AgentVendor.UNSPECIFIED]: [],
  [AgentVendor.CLAUDE_CODE]: [
    {
      key: "environmentKey",
      credential: AgentCredential.ENVIRONMENT_KEY,
      label: "enum.credential.environmentKey",
      show: "integrations.agent.credential.environmentKeyShow",
      required: "integrations.agent.credential.environmentKeyRequired",
    },
  ],
  [AgentVendor.CURSOR]: [
    {
      key: "serviceAccountApiKey",
      credential: AgentCredential.SERVICE_ACCOUNT_API_KEY,
      label: "integrations.agent.credential.serviceAccountApiKey",
      show: "integrations.agent.credential.serviceAccountApiKeyShow",
      required: "integrations.agent.credential.serviceAccountApiKeyRequired",
    },
  ],
  [AgentVendor.OPENAI_CODEX]: [
    {
      key: "environmentKey",
      credential: AgentCredential.ENVIRONMENT_KEY,
      label: "enum.credential.environmentKey",
      show: "integrations.agent.credential.environmentKeyShow",
      required: "integrations.agent.credential.environmentKeyRequired",
    },
    {
      key: "webhookSecret",
      credential: AgentCredential.WEBHOOK_SECRET,
      label: "enum.credential.webhookSecret",
      show: "integrations.agent.credential.webhookSecretShow",
      required: "integrations.agent.credential.webhookSecretRequired",
    },
    {
      key: "apiKey",
      credential: AgentCredential.API_KEY,
      label: "integrations.agent.credential.openAiApiKey",
      show: "integrations.agent.credential.openAiApiKeyShow",
      required: "integrations.agent.credential.openAiApiKeyRequired",
    },
  ],
  [AgentVendor.DEVIN]: [
    {
      key: "apiToken",
      credential: AgentCredential.API_TOKEN,
      label: "integrations.agent.credential.apiToken",
      show: "integrations.agent.credential.apiTokenShow",
      required: "integrations.agent.credential.apiTokenRequired",
    },
    {
      key: "outpostToken",
      credential: AgentCredential.OUTPOST_TOKEN,
      label: "integrations.agent.credential.outpostToken",
      show: "integrations.agent.credential.outpostTokenShow",
      required: "integrations.agent.credential.outpostTokenRequired",
    },
  ],
};

type CredentialKey =
  | "environmentKey"
  | "serviceAccountApiKey"
  | "webhookSecret"
  | "apiKey"
  | "apiToken"
  | "outpostToken";

type CredentialValues = Partial<Record<CredentialKey, string>>;

type Settings = MessageInitShape<
  typeof CreateAgentIntegrationRequestSchema
>["settings"];
type Credentials = MessageInitShape<
  typeof CreateAgentIntegrationRequestSchema
>["credentials"];

/** The settings oneof of a vendor. */
export function vendorSettings(
  vendor: AgentVendor,
  settingName: string,
): Settings {
  switch (vendor) {
    case AgentVendor.CLAUDE_CODE:
      return { case: "claudeCode", value: {} };
    case AgentVendor.CURSOR:
      return { case: "cursor", value: { poolName: settingName } };
    case AgentVendor.OPENAI_CODEX:
      return { case: "openaiCodex", value: {} };
    case AgentVendor.DEVIN:
      return { case: "devin", value: { outpostName: settingName } };
    default:
      return undefined;
  }
}

/** The credentials oneof of a vendor. Empty values stay empty. */
export function vendorCredentials(
  vendor: AgentVendor,
  values: CredentialValues,
): Credentials {
  switch (vendor) {
    case AgentVendor.CLAUDE_CODE:
      return {
        case: "claudeCodeCredentials",
        value: { environmentKey: values.environmentKey ?? "" },
      };
    case AgentVendor.CURSOR:
      return {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: values.serviceAccountApiKey ?? "" },
      };
    case AgentVendor.OPENAI_CODEX:
      return {
        case: "openaiCodexCredentials",
        value: {
          environmentKey: values.environmentKey ?? "",
          webhookSecret: values.webhookSecret ?? "",
          apiKey: values.apiKey ?? "",
        },
      };
    case AgentVendor.DEVIN:
      return {
        case: "devinCredentials",
        value: {
          apiToken: values.apiToken ?? "",
          outpostToken: values.outpostToken ?? "",
        },
      };
    default:
      return undefined;
  }
}

/**
 * The catalog key of the vendor setting (pool or outpost name) of a vendor,
 * if it has one.
 */
function settingLabel(vendor: AgentVendor): MessageKey | undefined {
  if (vendor === AgentVendor.CURSOR) return "integrations.agent.cursorPool";
  if (vendor === AgentVendor.DEVIN) return "integrations.agent.devinOutpost";
  return undefined;
}

/** The OpenAI API key scope that the Codex integration needs. */
const OPENAI_API_KEY_SCOPE = "api.agents.read";

function settingValue(i: AgentIntegration): string {
  if (i.settings.case === "cursor") return i.settings.value.poolName;
  if (i.settings.case === "devin") return i.settings.value.outpostName;
  return "";
}

export function AgentIntegrationsSection({ admin }: { admin: boolean }) {
  const i18n = useI18n();
  const { t, rich } = i18n;
  const { organizationId } = useOrg();
  const queryClient = useQueryClient();
  const {
    integrations,
    hasNextPage,
    hasTokenCycle,
    isLoadingMore,
    query,
    queryKey,
  } = useAgentIntegrations(organizationId);
  const remove = useMutation(
    AgentIntegrationService.method.deleteAgentIntegration,
    {
      onSuccess: () => invalidateServices(queryClient, AgentIntegrationService),
    },
  );
  const [editing, setEditing] = useState<AgentIntegration | "new">();
  const [deleting, setDeleting] = useState<AgentIntegration>();
  const listAvailable = usableQueryData(query) !== undefined;
  // A partial page, a page load in progress and a token cycle never prove that
  // a record is gone, so only a complete list may close a dialog by absence.
  const listComplete =
    listAvailable && !hasNextPage && !isLoadingMore && !hasTokenCycle;
  const isAbsent = (integration: AgentIntegration) =>
    listComplete &&
    !integrations.some(
      (current) =>
        current.agentIntegrationId === integration.agentIntegrationId,
    );
  const editOpen =
    admin &&
    editing !== undefined &&
    (editing === "new" || (listAvailable && !isAbsent(editing)));
  const deleteOpen =
    admin && deleting !== undefined && listAvailable && !isAbsent(deleting);
  if (editing !== undefined && !editOpen) {
    setEditing(undefined);
  }
  if (deleting !== undefined && !deleteOpen) {
    setDeleting(undefined);
  }
  const setFormOpener = useOpenerFocus(editOpen);
  const openForm = (target: AgentIntegration | "new", opener: HTMLElement) => {
    setFormOpener(opener);
    setEditing(target);
  };
  // Submit handlers read the query cache, not the render closure, so a refresh
  // that lands before React re-renders still stops a stale mutation.
  const canSubmitExisting = (integration: AgentIntegration) => {
    const data = usableQueryData(
      queryClient.getQueryState<InfiniteData<ListAgentIntegrationsResponse>>(
        queryKey,
      ),
    );
    return (
      data !== undefined &&
      !isAgentIntegrationAbsent(data, integration.agentIntegrationId)
    );
  };

  return (
    <section className="section" aria-labelledby="agents-title">
      <div className="section-header">
        <h2 id="agents-title">{t("integrations.agent.title")}</h2>
        {admin ? (
          <Button
            variant={ButtonVariant.Secondary}
            onClick={(event) => openForm("new", event.currentTarget)}
          >
            {t("integrations.agent.create")}
          </Button>
        ) : null}
      </div>
      <p className="muted">{t("integrations.agent.description")}</p>
      <QueryBoundary query={query} loading={t("profiles.loadingIntegrations")}>
        {() => (
          <>
            {isLoadingMore ? (
              <Loading label={t("profiles.loadingIntegrations")} />
            ) : null}
            {integrations.length === 0 && !hasNextPage && !hasTokenCycle ? (
              <Empty title={t("integrations.agent.empty.title")}>
                {admin
                  ? t("integrations.agent.empty.admin")
                  : t("integrations.agent.empty.member")}
              </Empty>
            ) : integrations.length > 0 ? (
              <ul className="list" aria-label={t("integrations.agent.title")}>
                {integrations.map((i) => {
                  const settingKey = settingLabel(i.vendor);
                  return (
                    <li key={i.agentIntegrationId} className="list-row">
                      <div className="list-main">
                        <span className="list-title agent-integration-title">
                          {i.name} · {vendorName(i.vendor, t)}
                        </span>
                        {settingKey !== undefined ? (
                          <span className="muted">
                            {t("integrations.agent.settingValue", {
                              label: t(settingKey),
                              value: settingValue(i),
                            })}
                          </span>
                        ) : null}
                        {i.credentials.map((c) => (
                          <span className="muted" key={c.credential}>
                            {t("integrations.agent.credentialState", {
                              credential: t(
                                enumLabel(labels.credential, c.credential),
                              ),
                              state: credentialText(
                                c.credentialSet,
                                c.credentialSetAt,
                                i18n,
                              ),
                            })}
                          </span>
                        ))}
                        {i.vendor === AgentVendor.OPENAI_CODEX &&
                        i.webhookUrl !== "" ? (
                          <span>
                            {rich("integrations.agent.webhookUrl", {
                              value: (
                                <CopyValue
                                  label={t(
                                    "integrations.agent.webhookUrlLabel",
                                    {
                                      name: i.name,
                                    },
                                  )}
                                  value={i.webhookUrl}
                                />
                              ),
                            })}
                          </span>
                        ) : null}
                      </div>
                      {admin ? (
                        <div className="list-actions">
                          {/* An unrecognized vendor has no credential form, so it can only be deleted. */}
                          {VENDORS.includes(i.vendor) ? (
                            <Button
                              variant={ButtonVariant.Secondary}
                              size={ButtonSize.Small}
                              onClick={(event) =>
                                openForm(i, event.currentTarget)
                              }
                            >
                              {t("profiles.edit")}
                            </Button>
                          ) : null}
                          <Button
                            variant={ButtonVariant.Danger}
                            size={ButtonSize.Small}
                            onClick={() => setDeleting(i)}
                          >
                            {t("common.delete")}
                          </Button>
                        </div>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            ) : null}
          </>
        )}
      </QueryBoundary>
      {editOpen ? (
        <IntegrationDialog
          integration={editing === "new" ? undefined : editing}
          canSubmitExisting={canSubmitExisting}
          onClose={() => setEditing(undefined)}
        />
      ) : null}
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title={
          deleting === undefined
            ? t("integrations.agent.deleteDialog.titleUnnamed")
            : t("integrations.agent.deleteDialog.title", {
                name: deleting.name,
              })
        }
        description={t("integrations.agent.deleteDialog.description")}
        confirmLabel={t("integrations.agent.deleteDialog.confirm")}
        onConfirm={async () => {
          if (!admin || deleting === undefined || !canSubmitExisting(deleting))
            return;
          await remove.mutateAsync({
            organizationId,
            agentIntegrationId: deleting.agentIntegrationId,
          });
        }}
      />
    </section>
  );
}

/**
 * A validation error of the agent integration form: a catalog key with its
 * values, untranslated, so the visible text follows the selected language
 * without another validation.
 */
type IntegrationFormError = Parameters<Translate>;

function IntegrationDialog({
  integration,
  canSubmitExisting,
  onClose,
}: {
  integration: AgentIntegration | undefined;
  canSubmitExisting: (integration: AgentIntegration) => boolean;
  onClose: () => void;
}) {
  const i18n = useI18n();
  const { t } = i18n;
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const creating = integration === undefined;
  const [vendor, setVendor] = useState(
    integration?.vendor ?? AgentVendor.CLAUDE_CODE,
  );
  const [name, setName] = useState(integration?.name ?? "");
  const initialSetting =
    integration === undefined ? "" : settingValue(integration);
  const [setting, setSetting] = useState(initialSetting);
  const [secrets, setSecrets] = useState<CredentialValues>({});
  const [failedReplacementFields, setFailedReplacementFields] = useState<
    CredentialKey[]
  >([]);
  const [errors, setErrors] = useState<
    Record<string, IntegrationFormError | undefined>
  >({});
  // Translate at render so an open form follows a language change.
  const errorText = (field: string): string | undefined => {
    const error = errors[field];
    return error === undefined ? undefined : t(...error);
  };
  const fields = VENDOR_CREDENTIALS[vendor];
  const missingReplacements = failedReplacementFields.filter(
    (key) => (secrets[key] ?? "") === "",
  );
  const label = settingLabel(vendor);

  return (
    <FormDialog
      open
      onOpenChange={(open) => {
        if (!open) {
          setSecrets({});
          onClose();
        }
      }}
      title={
        creating
          ? t("integrations.agent.dialog.createTitle")
          : t("profiles.dialog.editTitle", { name: integration.name })
      }
      description={
        creating
          ? t("integrations.agent.dialog.createDescription")
          : t("integrations.agent.dialog.editDescription")
      }
      submitLabel={
        creating
          ? t("integrations.agent.dialog.createSubmit")
          : t("common.saveChanges")
      }
      onSubmit={async (opening) => {
        if (
          !can(role, Permission.ManageIntegrations) ||
          (!creating && !canSubmitExisting(integration))
        )
          return;
        const found: Record<string, IntegrationFormError> = {};
        const trimmedName = trimDisplayName(name);
        const nameError = validateDisplayName(
          trimmedName,
          AGENT_INTEGRATION_NAME_LIMIT,
        );
        if (nameError !== undefined) {
          found.name =
            nameError === DisplayNameError.ControlCharacter
              ? ["common.nameControlCharacter"]
              : [
                  "integrations.agent.dialog.nameInvalid",
                  { max: AGENT_INTEGRATION_NAME_LIMIT },
                ];
        }
        if (label !== undefined && setting.trim() === "") {
          found.setting = [
            vendor === AgentVendor.CURSOR
              ? "integrations.agent.cursorPoolRequired"
              : "integrations.agent.devinOutpostRequired",
          ];
        }
        if (creating) {
          for (const f of fields) {
            if ((secrets[f.key] ?? "") === "") {
              found[f.key] = [f.required];
            }
          }
        }
        if (Object.keys(found).length > 0 || missingReplacements.length > 0) {
          setErrors(found);
          return;
        }
        const values = secrets;
        // Clear the inputs before the request: the values exist only in
        // this submission.
        setSecrets({});
        if (creating) {
          await callUnaryMethod(
            transport,
            AgentIntegrationService.method.createAgentIntegration,
            {
              organizationId,
              vendor,
              name: trimmedName,
              settings: vendorSettings(vendor, setting.trim()),
              credentials: vendorCredentials(vendor, values),
            },
          );
          await refreshWorkSource(
            queryClient,
            AgentIntegrationService.method.listAgentIntegrations,
            organizationId,
          );
        } else {
          const paths: string[] = [];
          if (trimmedName !== integration.name) paths.push("name");
          if (label !== undefined && setting.trim() !== initialSetting) {
            paths.push("settings");
          }
          const replacedFields = fields
            .map((field) => field.key)
            .filter((key) => (values[key] ?? "") !== "");
          const replaced = replacedFields.length > 0;
          if (replaced) paths.push("credentials");
          if (paths.length > 0) {
            const request: MessageInitShape<
              typeof UpdateAgentIntegrationRequestSchema
            > = {
              organizationId,
              agentIntegrationId: integration.agentIntegrationId,
              name: trimmedName,
              settings: vendorSettings(vendor, setting.trim()),
              credentials: replaced
                ? vendorCredentials(vendor, values)
                : undefined,
              updateMask: create(FieldMaskSchema, { paths }),
            };
            try {
              await callUnaryMethod(
                transport,
                AgentIntegrationService.method.updateAgentIntegration,
                request,
              );
            } catch (error) {
              if (opening.isCurrent()) {
                setFailedReplacementFields(replacedFields);
              }
              throw error;
            }
            await invalidateServices(queryClient, AgentIntegrationService);
          }
        }
        if (opening.isCurrent()) onClose();
      }}
    >
      {creating ? (
        <Select
          label={t("integrations.agent.dialog.vendor")}
          value={String(vendor)}
          onValueChange={(v) => {
            if (!v || v === String(vendor)) return;
            setVendor(Number(v) as AgentVendor);
            setSetting("");
            setSecrets({});
            setErrors({});
          }}
        >
          {VENDORS.map((v) => (
            <SelectOption key={v} value={String(v)}>
              {vendorName(v, t)}
            </SelectOption>
          ))}
        </Select>
      ) : (
        <p className="muted">
          {t("integrations.agent.dialog.vendorValue", {
            vendor: vendorName(vendor, t),
          })}
        </p>
      )}
      <TextField
        label={t("profiles.dialog.name")}
        value={name}
        onValueChange={(v) => {
          setName(v);
          setErrors((e) => ({ ...e, name: undefined }));
        }}
        error={errorText("name")}
        autoFocus
        autoComplete="off"
      />
      {label !== undefined ? (
        <TextField
          label={t(label)}
          value={setting}
          onValueChange={(v) => {
            setSetting(v);
            setErrors((e) => ({ ...e, setting: undefined }));
          }}
          error={errorText("setting")}
          autoComplete="off"
        />
      ) : null}
      {fields.map((f) => {
        const state = integration?.credentials.find(
          (c) => c.credential === f.credential,
        );
        return (
          <PasswordInput
            key={f.key}
            label={t(f.label, { scope: OPENAI_API_KEY_SCOPE })}
            toggleLabel={t(f.show)}
            description={
              state === undefined
                ? undefined
                : t("integrations.agent.dialog.replaceHint", {
                    state: credentialText(
                      state.credentialSet,
                      state.credentialSetAt,
                      i18n,
                    ),
                  })
            }
            value={secrets[f.key] ?? ""}
            onValueChange={(v: string) => {
              setSecrets((s) => ({ ...s, [f.key]: v }));
              setErrors((e) => ({ ...e, [f.key]: undefined }));
            }}
            error={
              missingReplacements.includes(f.key)
                ? t("integrations.agent.dialog.reenterCredential")
                : errorText(f.key)
            }
            autoComplete="off"
          />
        );
      })}
    </FormDialog>
  );
}
