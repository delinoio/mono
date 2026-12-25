// SPDX-License-Identifier: Apache-2.0
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { PasswordInput } from "delino-ui/password-input";
import { type FormEvent, useEffect, useRef, useState } from "react";
import { errorText, failureText } from "../errors.ts";
import { formatAgo } from "../format.ts";
import { useI18n } from "../i18n.ts";
import {
  call,
  type CommandFailure,
  ErrorCode,
  failedWith,
  failureOf,
} from "../ipc.ts";
import { record } from "../telemetry.ts";
import type { SignIn } from "../types.ts";
import { ConfirmButton } from "../ui/actions.tsx";
import { FailureNotice, Loading } from "../ui/data.tsx";
import { Facts } from "../ui/screen.tsx";
import { SignInButton } from "../ui/sign-in.tsx";

export interface SyncStatus {
  available: boolean;
  state: "off" | "passphrase-needed" | "on";
  account: string | null;
  copyExists: boolean | null;
  lastSyncedAtMs: number | null;
  failure: CommandFailure | null;
}

const SERVICE = "Google Drive";
const MIN_PASSPHRASE_LENGTH = 12;

function useSyncStatus() {
  return useQuery({
    queryKey: ["sync"],
    queryFn: () => call<SyncStatus>("sync_read"),
    staleTime: 0,
    // The app also syncs without the frontend.
    refetchInterval: 15_000,
  });
}

/** Shows the changes of other devices that a sync brought to this one. */
export function useSyncedChanges(): void {
  const client = useQueryClient();
  const syncedAt = useSyncStatus().data?.lastSyncedAtMs ?? null;
  const previous = useRef(syncedAt);
  useEffect(() => {
    if (previous.current === syncedAt) return;
    previous.current = syncedAt;
    void client.invalidateQueries({ queryKey: ["connections"] });
    void client.invalidateQueries({ queryKey: ["notifications"] });
  }, [client, syncedAt]);
}

/** Copies the connections to the Google Drive of the user, encrypted. */
export function SyncSettings() {
  const { lang, t } = useI18n();
  const client = useQueryClient();
  const status = useSyncStatus();
  const update = (next: SyncStatus) => client.setQueryData(["sync"], next);

  if (status.isLoading) return <Loading />;
  if (!status.data) {
    return (
      <FailureNotice failure={failureOf(status.error)} service="DeliDev" />
    );
  }
  const { available, state, account, copyExists, lastSyncedAtMs, failure } =
    status.data;
  const unreadable = failure?.code === ErrorCode.SyncCopyUnreadable;
  const missing = failure?.code === ErrorCode.SyncCopyMissing;

  if (!available) {
    return (
      <div className="card">
        <p className="muted">{t("sync.unavailable")}</p>
      </div>
    );
  }
  return (
    <div className="card form">
      <p className="muted">{t("sync.text")}</p>
      {account ? <Facts items={[[t("sync.account"), account]]} /> : null}
      {failure ? (
        <p className="form-error" role="alert">
          {failureText(failure, t, SERVICE)}
        </p>
      ) : null}
      {state === "off" ||
      failure?.code === ErrorCode.CredentialExpired ||
      failure?.code === ErrorCode.CredentialMissing ? (
        <SignInButton<SyncStatus>
          service="Google"
          start={() => call<SignIn>("sync_sign_in_start")}
          waitCommand="sync_sign_in_wait"
          onDone={update}
        >
          {t("connect.signIn", { service: "Google" })}
        </SignInButton>
      ) : null}
      {state === "passphrase-needed" ? (
        <PassphraseForm
          key={String(copyExists)}
          unlock={copyExists === true}
          onDone={(next) => {
            record({ name: "sync-enabled" });
            update(next);
          }}
          onCopyExists={() => void status.refetch()}
        />
      ) : null}
      {state === "on" && unreadable ? (
        <PassphraseForm unlock onDone={update} />
      ) : null}
      {state === "on" ? (
        <p>
          {lastSyncedAtMs === null
            ? t("sync.never")
            : t("sync.last", { time: formatAgo(lastSyncedAtMs, lang) })}
        </p>
      ) : null}
      {state === "off" ? null : (
        <div className="buttons">
          {state === "on" ? <SyncNow onDone={update} /> : null}
          <ConfirmButton
            label={t("sync.turnOff")}
            title={t("sync.turnOffTitle")}
            description={t("sync.turnOffText")}
            confirmLabel={t("sync.turnOff")}
            service={SERVICE}
            onConfirm={async () => {
              update(await call<SyncStatus>("sync_turn_off"));
            }}
          />
          {account && (copyExists || missing) ? (
            <ConfirmButton
              label={missing ? t("sync.startAgain") : t("sync.deleteCopy")}
              title={t("sync.deleteTitle")}
              description={t("sync.deleteText", { account })}
              confirmLabel={t("common.delete")}
              danger
              service={SERVICE}
              onConfirm={async () => {
                update(await call<SyncStatus>("sync_copy_delete", { account }));
              }}
            />
          ) : null}
        </div>
      )}
    </div>
  );
}

function SyncNow({ onDone }: { onDone: (status: SyncStatus) => void }) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>(null);
  return (
    <>
      <Button
        variant={ButtonVariant.Secondary}
        pendingAnnouncement={t("common.loading")}
        onClick={async () => {
          setError(null);
          try {
            onDone(await call<SyncStatus>("sync_run"));
          } catch (failure) {
            setError(failure);
          }
        }}
      >
        {t("sync.now")}
      </Button>
      {error ? (
        <p className="form-error" role="alert">
          {errorText(error, t, SERVICE)}
        </p>
      ) : null}
    </>
  );
}

/** Creates the copy with a new passphrase, or opens the existing one. */
function PassphraseForm({
  unlock,
  onDone,
  onCopyExists,
}: {
  unlock: boolean;
  onDone: (status: SyncStatus) => void;
  onCopyExists?: () => void;
}) {
  const { t } = useI18n();
  const [passphrase, setPassphrase] = useState("");
  const [repeated, setRepeated] = useState("");
  const [error, setError] = useState<string | undefined>();
  const [pending, setPending] = useState(false);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending) return;
    setError(undefined);
    if ([...passphrase].length < MIN_PASSPHRASE_LENGTH) {
      setError(t("error.field.passphrase"));
      return;
    }
    if (!unlock && passphrase !== repeated) {
      setError(t("sync.notEqual"));
      return;
    }
    setPending(true);
    try {
      onDone(
        await call<SyncStatus>(unlock ? "sync_unlock" : "sync_set_up", {
          passphrase,
        }),
      );
    } catch (failure) {
      setError(errorText(failure, t, SERVICE));
      if (failedWith(failure, ErrorCode.SyncCopyExists)) onCopyExists?.();
    } finally {
      setPending(false);
    }
  };

  return (
    <form className="form" noValidate onSubmit={(event) => void submit(event)}>
      <p>{unlock ? t("sync.unlockText") : t("sync.setUpText")}</p>
      <PasswordInput
        label={t("sync.passphrase")}
        toggleLabel={t("sync.showPassphrase")}
        description={unlock ? undefined : t("sync.passphraseHint")}
        autoComplete={unlock ? "current-password" : "new-password"}
        value={passphrase}
        onValueChange={setPassphrase}
        error={error}
      />
      {unlock ? null : (
        <PasswordInput
          label={t("sync.repeat")}
          toggleLabel={t("sync.showPassphrase")}
          autoComplete="new-password"
          value={repeated}
          onValueChange={setRepeated}
        />
      )}
      <Button type="submit" disabled={pending}>
        {pending
          ? t("common.loading")
          : unlock
            ? t("sync.unlock")
            : t("sync.setUp")}
      </Button>
    </form>
  );
}
