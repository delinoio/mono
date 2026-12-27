// SPDX-License-Identifier: Apache-2.0
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Switch } from "delino-ui/switch";
import { toast } from "delino-ui/toast";
import { useState } from "react";
import { type Translate, useI18n } from "../i18n.ts";
import { ErrorCode, failedWith } from "../ipc.ts";
import {
  type TelemetryChoices,
  useTelemetry,
  useTelemetrySkip,
  useTelemetryUpdate,
} from "../telemetry.ts";

/** Asks one time after the installation. Both choices start cleared. */
export function ConsentScreen() {
  const { t } = useI18n();
  const update = useTelemetryUpdate();
  const [choices, setChoices] = useState<TelemetryChoices>({
    analytics: false,
    errorReports: false,
  });
  const skip = useTelemetrySkip();
  return (
    <section className="consent-card" aria-labelledby="consent-title">
      <div className="card-brand-header">
        <DelinoLogoMark product="DeliDev" className="card-brand-logo" />
        <h1
          id="consent-title"
          className="card-brand-title"
          tabIndex={-1}
          data-screen-title=""
        >
          {t("consent.title")}
        </h1>
      </div>
      <p className="card-lead">{t("consent.text")}</p>
      <div className="consent-inset">
        <Checkbox
          label={t("consent.analytics")}
          description={t("consent.analyticsText")}
          checked={choices.analytics}
          onCheckedChange={(checked) =>
            setChoices({ ...choices, analytics: checked === true })
          }
        />
        <div className="card-divider" aria-hidden="true" />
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
      <Button
        fullWidth
        size={ButtonSize.Large}
        pendingAnnouncement={t("common.loading")}
        onClick={async () => {
          try {
            await update(choices);
          } catch (failure) {
            // The question must not keep the user out of the app.
            toast.error(errorText(failure, t));
            await skip();
          }
        }}
      >
        {t("consent.continue")}
      </Button>
    </section>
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
      await update(next);
    } catch (failure) {
      setError(failure);
    } finally {
      setPending(false);
    }
  };
  return (
    <div className="privacy-stack">
      <Switch
        label={t("consent.analytics")}
        description={t("consent.analyticsText")}
        checked={analytics}
        disabled={pending}
        onCheckedChange={(checked) => void change({ analytics: checked })}
      />
      <div className="card-divider" aria-hidden="true" />
      <Switch
        label={t("consent.errors")}
        description={t("consent.errorsText")}
        checked={errorReports}
        disabled={pending}
        onCheckedChange={(checked) => void change({ errorReports: checked })}
      />
      <p className="muted">{t("consent.privacy")}</p>
      {error ? (
        <Banner variant={BannerVariant.Danger} role="alert">
          {errorText(error, t)}
        </Banner>
      ) : null}
    </div>
  );
}

function errorText(error: unknown, t: Translate) {
  return t(
    failedWith(error, ErrorCode.StorageFailed)
      ? "error.storageFailed"
      : "error.internal",
  );
}
