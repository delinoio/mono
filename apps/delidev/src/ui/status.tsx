// SPDX-License-Identifier: Apache-2.0
import { needsNewCredential } from "../errors.ts";
import { formatAgo, formatTime } from "../format.ts";
import { useI18n } from "../i18n.ts";
import type { ConnectionSummary } from "../services/summaries.ts";
import type { StatusText } from "../services/summary.ts";
import { Tone } from "./screen.tsx";

/** Returns a function that translates the status of a connection. */
export function useStatusText(): (status: StatusText) => string {
  const { lang, plural, t } = useI18n();
  return (status) => {
    switch (status.kind) {
      case "count":
        return status.more
          ? t(`${status.text}.more`, { count: String(status.count) })
          : plural(status.text, status.count);
      case "ago":
        return t(status.text, { time: formatAgo(status.atMs, lang) });
      case "text":
        return t(status.text);
    }
  };
}

/** What the list of connections shows at the end of a row. */
export function useConnectionStatus(): (summary: ConnectionSummary) => {
  text: string | null;
  tone: Tone;
} {
  const { lang, t } = useI18n();
  const statusText = useStatusText();
  return ({ summary, failure }) => {
    if (needsNewCredential(failure)) {
      return { text: t("status.fix"), tone: Tone.Bad };
    }
    if (failure) {
      return summary?.fetchedAtMs
        ? {
            text: t("common.dataFrom", {
              time: formatTime(summary.fetchedAtMs, lang),
            }),
            tone: Tone.Neutral,
          }
        : { text: t("status.unavailable"), tone: Tone.Bad };
    }
    return summary?.status
      ? { text: statusText(summary.status), tone: summary.tone }
      : { text: null, tone: Tone.Neutral };
  };
}
