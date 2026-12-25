// SPDX-License-Identifier: Apache-2.0
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { PasswordInput } from "delino-ui/password-input";
import { RadioGroup, RadioGroupItem } from "delino-ui/radio-group";
import { TextField } from "delino-ui/text-field";
import { type FormEvent, useState } from "react";
import { errorText, failureText } from "../errors.ts";
import { useI18n } from "../i18n.ts";
import { call, ErrorCode, failureOf } from "../ipc.ts";
import { useConnectionsChanged, useServices } from "../queries.ts";
import { navigate } from "../router.tsx";
import { serviceName, serviceText } from "../services/catalog.ts";
import { record } from "../telemetry.ts";
import { anyDashHref } from "../tools.ts";
import {
  Access,
  type Connection,
  Region,
  type Server,
  ServerRequirement,
  type ServiceInfo,
  type SignIn,
  SignInMethod,
} from "../types.ts";
import { OpenLink } from "../ui/actions.tsx";
import { FailureNotice, Loading } from "../ui/data.tsx";
import { Row, List, Screen } from "../ui/screen.tsx";
import { SignInButton } from "../ui/sign-in.tsx";

/** Lists the services that this build can connect. */
export function AddConnectionScreen() {
  const { t } = useI18n();
  const services = useServices();
  const usable = services.data?.filter((service) =>
    service.signInMethods.some((method) => method.available),
  );
  return (
    <Screen title={t("add.title")} back={{ to: anyDashHref() }}>
      {services.isLoading ? <Loading /> : null}
      {services.error ? (
        <FailureNotice failure={failureOf(services.error)} service="DeliDev" />
      ) : null}
      {usable ? (
        <List label={t("add.services")}>
          {usable.map(({ serviceId }) => {
            const text = serviceText(serviceId);
            return text ? (
              <Row
                key={serviceId}
                title={text.name}
                detail={t(text.summary)}
                to={anyDashHref("add", serviceId)}
              />
            ) : null;
          })}
        </List>
      ) : null}
    </Screen>
  );
}

export function ConnectScreen({ serviceId }: { serviceId: string }) {
  const { t } = useI18n();
  const services = useServices();
  const service = services.data?.find((info) => info.serviceId === serviceId);
  return (
    <Screen
      title={t("connect.title", { service: serviceName(serviceId) })}
      back={{ to: anyDashHref("add") }}
    >
      {service ? (
        <ConnectionForm service={service} />
      ) : services.isLoading ? (
        <Loading />
      ) : (
        <p>{t("common.notFound")}</p>
      )}
    </Screen>
  );
}

export function EditConnectionScreen({
  connection,
}: {
  connection: Connection;
}) {
  const { t } = useI18n();
  const services = useServices();
  const service = services.data?.find(
    (info) => info.serviceId === connection.serviceId,
  );
  return (
    <Screen
      title={t("connection.edit")}
      back={{ to: anyDashHref("c", connection.id) }}
    >
      {service ? (
        <ConnectionForm service={service} connection={connection} />
      ) : (
        <Loading />
      )}
    </Screen>
  );
}

enum ServerChoice {
  Us = "us",
  Eu = "eu",
  Own = "own",
}

/** Whether the credential would travel without encryption. */
export function isInsecure(url: string): boolean {
  return /^\s*http:/i.test(url);
}

function sameServer(left: Server | null, right: Server | null): boolean {
  if (left?.type === "region" && right?.type === "region") {
    return left.region === right.region;
  }
  if (left?.type === "url" && right?.type === "url") {
    const normal = (url: string) => url.trim().replace(/\/*$/, "/");
    return (
      normal(left.url) === normal(right.url) &&
      left.acceptInsecureHttp === right.acceptInsecureHttp
    );
  }
  return left === right;
}

function ConnectionForm({
  service,
  connection,
}: {
  service: ServiceInfo;
  /** The connection to change, or none for a new one. */
  connection?: Connection;
}) {
  const { t } = useI18n();
  const changed = useConnectionsChanged();
  const text = serviceText(service.serviceId);
  const name = serviceName(service.serviceId);
  const old = connection?.server ?? null;

  const [displayName, setDisplayName] = useState(
    connection?.displayName ?? name,
  );
  const [choice, setChoice] = useState<ServerChoice>(
    old?.type === "url"
      ? ServerChoice.Own
      : old?.type === "region" && old.region === Region.Eu
        ? ServerChoice.Eu
        : ServerChoice.Us,
  );
  const [url, setUrl] = useState(old?.type === "url" ? old.url : "");
  const [acceptHttp, setAcceptHttp] = useState(
    old?.type === "url" && old.acceptInsecureHttp,
  );
  const [token, setToken] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [saving, setSaving] = useState(false);

  const requirement = service.server;
  const ownServer =
    requirement === ServerRequirement.Url ||
    (requirement === ServerRequirement.RegionOrUrl &&
      choice === ServerChoice.Own);
  const insecure = ownServer && isInsecure(url);
  const server: Server | null =
    requirement === ServerRequirement.None
      ? null
      : ownServer
        ? {
            type: "url",
            url: url.trim(),
            acceptInsecureHttp: insecure && acceptHttp,
          }
        : {
            type: "region",
            region: choice === ServerChoice.Eu ? Region.Eu : Region.Us,
          };
  const serverChanged = connection !== undefined && !sameServer(old, server);

  const browserMethod = service.signInMethods.find(
    ({ method, available }) => available && method !== SignInMethod.Token,
  );
  const acceptsToken = service.signInMethods.some(
    ({ method, available }) => available && method === SignInMethod.Token,
  );
  // The stored credential belongs to the stored server.
  const needsCredential = !connection || serverChanged;

  const failure = error ? failureOf(error) : null;
  const fieldError = (field: string) =>
    failure?.code === ErrorCode.InvalidArgument && failure.field === field
      ? failureText(failure, t, name)
      : undefined;
  const generalError =
    failure &&
    !(
      failure.code === ErrorCode.InvalidArgument &&
      ["displayName", "server", "credential"].includes(failure.field ?? "")
    )
      ? errorText(error, t, name)
      : null;

  const done = async (result: Connection) => {
    if (!connection) {
      record({ name: "connection-added", serviceId: result.serviceId });
    }
    await changed(result.id);
    navigate(anyDashHref("c", result.id), { replace: true });
  };

  /** Checks what the Rust shell cannot name as a field. */
  const serverReady = () => {
    if (insecure && !acceptHttp) {
      setError({ code: ErrorCode.InsecureHttpNotAccepted });
      return false;
    }
    return true;
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    // Every request would create another connection.
    if (saving) return;
    setError(null);
    if (!serverReady()) return;
    const credential = token.trim() ? { type: "token", token } : undefined;
    if (needsCredential && !credential) {
      setError({ code: ErrorCode.InvalidArgument, field: "credential" });
      return;
    }
    setSaving(true);
    try {
      await done(
        connection
          ? await call<Connection>("connection_update", {
              connectionId: connection.id,
              changes: {
                displayName,
                ...(serverChanged ? { server } : {}),
                ...(credential ? { credential } : {}),
              },
            })
          : await call<Connection>("connection_create", {
              input: {
                serviceId: service.serviceId,
                displayName,
                server,
                credential,
              },
            }),
      );
    } catch (thrown) {
      setError(thrown);
    } finally {
      setSaving(false);
    }
  };

  const signIn = async (): Promise<SignIn | null> => {
    setError(null);
    if (!serverReady()) return null;
    return call<SignIn>("sign_in_start", {
      input: connection
        ? {
            connectionId: connection.id,
            access: connection.access ?? Access.Read,
            notifications: connection.notificationAccess ?? false,
          }
        : {
            serviceId: service.serviceId,
            displayName,
            server,
            access: Access.Read,
          },
    });
  };
  // The sign-in of a connection uses its stored server.
  const canSignIn = browserMethod !== undefined && !serverChanged;
  const tokenPage = text?.tokenPage;

  return (
    <form className="form" onSubmit={(event) => void submit(event)} noValidate>
      <TextField
        label={t("connect.name")}
        value={displayName}
        maxLength={80}
        onValueChange={setDisplayName}
        error={fieldError("displayName")}
      />
      {requirement === ServerRequirement.Region ||
      requirement === ServerRequirement.RegionOrUrl ? (
        <RadioGroup
          label={t("connect.region")}
          description={t("connect.regionHint", { service: name })}
          value={choice}
          onValueChange={(value) => setChoice(value as ServerChoice)}
        >
          <RadioGroupItem value={ServerChoice.Us}>
            {t("connect.regionUs")}
          </RadioGroupItem>
          <RadioGroupItem value={ServerChoice.Eu}>
            {t("connect.regionEu")}
          </RadioGroupItem>
          {requirement === ServerRequirement.RegionOrUrl ? (
            <RadioGroupItem value={ServerChoice.Own}>
              {t("connect.ownServer")}
            </RadioGroupItem>
          ) : null}
        </RadioGroup>
      ) : null}
      {ownServer ? (
        <TextField
          label={t("connect.serverUrl")}
          type="url"
          inputMode="url"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          placeholder="https://"
          value={url}
          onValueChange={(value) => {
            setUrl(value);
            // The user accepts HTTP for one address only.
            setAcceptHttp(false);
          }}
          error={fieldError("server")}
        />
      ) : null}
      {insecure ? (
        <Banner variant={BannerVariant.Warning}>
          <p>{t("connect.httpWarning")}</p>
          <Checkbox
            label={t("connect.acceptHttp")}
            checked={acceptHttp}
            onCheckedChange={(value) => setAcceptHttp(value === true)}
          />
        </Banner>
      ) : null}
      {canSignIn ? (
        <SignInButton<Connection>
          service={name}
          fullWidth
          start={signIn}
          onDone={(result) => void done(result)}
        >
          {connection
            ? t("connect.signInAgain", { service: name })
            : t("connect.signIn", { service: name })}
        </SignInButton>
      ) : null}
      {acceptsToken ? (
        <>
          {canSignIn ? <p className="muted">{t("connect.orToken")}</p> : null}
          <PasswordInput
            label={connection ? t("connect.newToken") : t("connect.token")}
            toggleLabel={t("connect.showToken")}
            autoComplete="off"
            value={token}
            onValueChange={setToken}
            error={fieldError("credential")}
            description={
              <>
                {text?.tokenHint ? t(text.tokenHint) : null}{" "}
                {connection?.credentialState === "stored" && !serverChanged
                  ? t("connect.keepToken")
                  : null}
              </>
            }
          />
          {tokenPage ? (
            <TokenPageLink service={name} page={tokenPage} server={server} />
          ) : null}
          <p className="muted">
            {ownServer
              ? t("connect.privacyServer")
              : t("connect.privacy", { service: name })}
          </p>
        </>
      ) : null}
      {generalError ? (
        <p className="form-error" role="alert">
          {generalError}
        </p>
      ) : null}
      {acceptsToken || connection ? (
        <Button type="submit" fullWidth disabled={saving}>
          {saving
            ? t("common.loading")
            : connection
              ? t("common.save")
              : t("connect.submit")}
        </Button>
      ) : null}
    </form>
  );
}

function TokenPageLink({
  service,
  page,
  server,
}: {
  service: string;
  page: (server: Server | null) => string | null;
  server: Server | null;
}) {
  const { t } = useI18n();
  let url: string | null = null;
  try {
    url = page(server);
  } catch {
    // The address is not complete yet.
  }
  return <OpenLink url={url}>{t("connect.createToken", { service })}</OpenLink>;
}
