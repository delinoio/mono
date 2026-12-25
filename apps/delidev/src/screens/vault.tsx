// SPDX-License-Identifier: Apache-2.0
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import { VaultState } from "../types.ts";
import { ConfirmButton } from "../ui/actions.tsx";
import { Screen, type ScreenBack } from "../ui/screen.tsx";

const texts: Partial<Record<string, MessageKey>> = {
  [VaultState.Damaged]: "vault.damaged",
  [VaultState.KeyMissing]: "vault.keyMissing",
  [VaultState.UnsupportedVersion]: "vault.unsupportedVersion",
  [VaultState.SecureStorageUnavailable]: "vault.secureStorageUnavailable",
};

/** Explains why the app cannot read the connections, and how to continue. */
export function VaultScreen({
  state,
  back,
}: {
  state: string;
  back: ScreenBack;
}) {
  const { t } = useI18n();
  const client = useQueryClient();
  // Only these states can get better with an empty vault.
  const resettable =
    state === VaultState.Damaged || state === VaultState.KeyMissing;
  return (
    <Screen title={t("vault.title")} back={back}>
      <p role="alert">{t(texts[state] ?? "vault.storageFailed")}</p>
      <div className="buttons">
        <Button
          variant={ButtonVariant.Secondary}
          onClick={() => client.invalidateQueries()}
        >
          {t("common.tryAgain")}
        </Button>
        {resettable ? (
          <ConfirmButton
            label={t("vault.reset")}
            variant={ButtonVariant.Danger}
            title={t("vault.resetTitle")}
            description={t("vault.resetText")}
            confirmLabel={t("vault.reset")}
            danger
            service="DeliDev"
            onConfirm={async () => {
              await call("vault_reset");
              await client.resetQueries();
            }}
          />
        ) : null}
      </div>
    </Screen>
  );
}
