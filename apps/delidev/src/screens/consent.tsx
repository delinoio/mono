// SPDX-License-Identifier: Apache-2.0
import { Button } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Switch } from "delino-ui/switch";
import { useState } from "react";
import { errorText } from "../errors.ts";
import { useI18n } from "../i18n.ts";
import {
  type TelemetryChoices,
  useTelemetry,
  useTelemetryUpdate,
} from "../telemetry.ts";
import { Screen } from "../ui/screen.tsx";

/** Asks one time after the installation. Both choices start cleared. */
export function ConsentScreen() {
  const { t } = useI18n();
  const update = useTelemetryUpdate();
  const [choices, setChoices] = useState<TelemetryChoices>({
    analytics: false,
    errorReports: false,
  });
  const [error, setError] = useState<unknown>(null);
  return (
    <Screen title={t("consent.title")}>
      <div className="form">
        <p>{t("consent.text")}</p>
        <div className="card">
          <Checkbox
            label={t("consent.analytics")}
            description={t("consent.analyticsText")}
            checked={choices.analytics}
            onCheckedChange={(checked) =>
              setChoices({ ...choices, analytics: checked === true })
            }
          />
          <Checkbox
            label={t("consent.errors")}
            description={t("consent.errorsText")}
            checked={choices.errorReports}
            onCheckedChange={(checked) =>
              setChoices({ ...choices, errorReports: checked === true })
            }
          />
        </div>
        <p className="muted">{t("consent.privacy")}</p>
        {error ? (
          <p className="form-error" role="alert">
            {errorText(error, t, "DeliDev")}
          </p>
        ) : null}
        <Button
          fullWidth
          pendingAnnouncement={t("common.loading")}
          onClick={async () => {
            setError(null);
            try {
              await update(choices);
            } catch (failure) {
              setError(failure);
            }
          }}
        >
          {t("consent.continue")}
        </Button>
      </div>
    </Screen>
  );
}

/** The same choices in the settings. */
export function TelemetrySettings() {
  const { t } = useI18n();
  const telemetry = useTelemetry();
  const update = useTelemetryUpdate();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);
  if (!telemetry.data) return null;
  const { analytics, errorReports } = telemetry.data;
  const change = async (next: Partial<TelemetryChoices>) => {
    setError(null);
    setPending(true);
    try {
      await update({ analytics, errorReports, ...next });
    } catch (failure) {
      setError(failure);
    } finally {
      setPending(false);
    }
  };
  return (
    <div className="card">
      <Switch
        label={t("consent.analytics")}
        description={t("consent.analyticsText")}
        checked={analytics}
        disabled={pending}
        onCheckedChange={(checked) => void change({ analytics: checked })}
      />
      <Switch
        label={t("consent.errors")}
        description={t("consent.errorsText")}
        checked={errorReports}
        disabled={pending}
        onCheckedChange={(checked) => void change({ errorReports: checked })}
      />
      <p className="muted">{t("consent.privacy")}</p>
      {error ? (
        <p className="form-error" role="alert">
          {errorText(error, t, "DeliDev")}
        </p>
      ) : null}
    </div>
  );
}
