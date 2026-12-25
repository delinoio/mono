// SPDX-License-Identifier: Apache-2.0
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { TextField } from "delino-ui/text-field";
import { type FormEvent, useState } from "react";
import { failureText } from "../errors.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call, ErrorCode, failureOf } from "../ipc.ts";
import {
  type RelayInfo,
  useNotificationsChanged,
  useRelay,
} from "../notifications/model.ts";
import type { Server } from "../types.ts";
import { ConfirmButton, ConfirmDialog } from "../ui/actions.tsx";
import { FailureNotice, Loading } from "../ui/data.tsx";
import { Facts } from "../ui/screen.tsx";
import { isInsecure } from "./connection-form.tsx";

const states: Partial<Record<string, MessageKey>> = {
  connecting: "relay.connecting",
  connected: "relay.connected",
  failed: "relay.failed",
};

/** Shows the relay of the notifications and lets the user select another. */
export function RelaySettings() {
  const { t } = useI18n();
  const relay = useRelay();
  const changed = useNotificationsChanged();
  const [editing, setEditing] = useState(false);
  if (relay.isLoading) return <Loading />;
  if (!relay.data) {
    return <FailureNotice failure={failureOf(relay.error)} service="DeliDev" />;
  }
  const info = relay.data;
  const state = states[info.connection];
  const select = async (server: Server | null) => {
    await call<RelayInfo>("relay_update", { server });
    setEditing(false);
    await changed();
  };
  return (
    <div className="card">
      <p className="muted">{t("relay.text")}</p>
      <Facts
        items={[
          [t("relay.address"), info.url],
          [t("common.status"), state ? t(state) : null],
        ]}
      />
      {info.failure ? (
        <p className="form-error" role="alert">
          {failureText(info.failure, t, "DeliDev")}
        </p>
      ) : null}
      {editing ? (
        <RelayForm onCancel={() => setEditing(false)} onSelect={select} />
      ) : (
        <div className="buttons">
          <Button
            variant={ButtonVariant.Secondary}
            onClick={() => setEditing(true)}
          >
            {t("relay.useOwn")}
          </Button>
          {info.isDefault ? null : (
            <ConfirmButton
              label={t("relay.useDefault")}
              title={t("relay.changeTitle")}
              description={t("relay.changeText")}
              confirmLabel={t("relay.change")}
              service="DeliDev"
              onConfirm={() => select(null)}
            />
          )}
        </div>
      )}
    </div>
  );
}

function RelayForm({
  onCancel,
  onSelect,
}: {
  onCancel: () => void;
  onSelect: (server: Server) => Promise<void>;
}) {
  const { t } = useI18n();
  const [url, setUrl] = useState("");
  const [acceptHttp, setAcceptHttp] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState<string | undefined>();
  const insecure = isInsecure(url);
  const server: Server = {
    type: "url",
    url: url.trim(),
    acceptInsecureHttp: insecure && acceptHttp,
  };
  return (
    <form
      className="form"
      noValidate
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        setError(undefined);
        if (insecure && !acceptHttp) {
          setError(
            failureText(
              { code: ErrorCode.InsecureHttpNotAccepted },
              t,
              "DeliDev",
            ),
          );
        } else if (url.trim() === "") {
          setError(t("error.field.server"));
        } else setConfirming(true);
      }}
    >
      <TextField
        label={t("relay.ownAddress")}
        type="url"
        inputMode="url"
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        placeholder="https://"
        autoFocus
        value={url}
        onValueChange={(value) => {
          setUrl(value);
          setAcceptHttp(false);
        }}
        error={error}
      />
      {insecure ? (
        <Banner variant={BannerVariant.Warning}>
          <p>{t("relay.httpWarning")}</p>
          <Checkbox
            label={t("connect.acceptHttp")}
            checked={acceptHttp}
            onCheckedChange={(value) => setAcceptHttp(value === true)}
          />
        </Banner>
      ) : null}
      <div className="buttons">
        <Button variant={ButtonVariant.Secondary} onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <Button type="submit">{t("relay.change")}</Button>
      </div>
      <ConfirmDialog
        open={confirming}
        onClose={() => setConfirming(false)}
        title={t("relay.changeTitle")}
        description={t("relay.changeText")}
        confirmLabel={t("relay.change")}
        service="DeliDev"
        onConfirm={() => onSelect(server)}
      />
    </form>
  );
}
