// SPDX-License-Identifier: Apache-2.0
//
// The body that the functions send to a relay. The relay reads it in
// `oss-servers/delidev/internal/hooks/firebase.go`. Change both together, and raise the
// version when an older relay could not read the new body.

// The alert types of Firebase that the functions forward:
// https://firebase.google.com/docs/functions/alert-events
export const AlertType = Object.freeze({
  NewFatalIssue: "crashlytics.newFatalIssue",
  NewNonfatalIssue: "crashlytics.newNonfatalIssue",
  NewAnrIssue: "crashlytics.newAnrIssue",
  Regression: "crashlytics.regression",
  Velocity: "crashlytics.velocity",
  StabilityDigest: "crashlytics.stabilityDigest",
  Threshold: "performance.threshold",
  NewTesterIosDevice: "appDistribution.newTesterIosDevice",
  InAppFeedback: "appDistribution.inAppFeedback",
});
export type AlertType = (typeof AlertType)[keyof typeof AlertType];

export const BodyVersion = 1;

export interface AlertBody {
  version: typeof BodyVersion;
  // The ID of the event. It stays the same when Cloud Functions tries again, so
  // the relay can drop a repeated delivery.
  id: string;
  alertType: AlertType;
  appId?: string;
  title: string;
  resourceId?: string;
}

// The fields of an alert event that the functions read.
export interface AlertEvent {
  id: string;
  time: string;
  appId?: string;
  data: { payload: unknown };
}

// The relay shortens a title to 120 characters. This limit only keeps the body
// small.
const maxTitle = 500;

type Fields = Record<string, unknown>;

function fields(value: unknown): Fields {
  return typeof value === "object" && value !== null ? (value as Fields) : {};
}

function text(value: unknown): string {
  return typeof value === "string" || typeof value === "number"
    ? String(value).trim()
    : "";
}

function join(separator: string, ...parts: unknown[]): string {
  return parts.map(text).filter(Boolean).join(separator);
}

function crashlytics(payload: Fields): { title: string; resourceId: string } {
  const issue = fields(payload["issue"]);
  return {
    title: join(": ", issue["title"], issue["subtitle"]),
    resourceId: text(issue["id"]),
  };
}

// Names, email addresses, device identifiers and the feedback text belong to a
// tester, so they never leave the Firebase project.
function describe(
  alertType: AlertType,
  payload: Fields,
): { title: string; resourceId?: string } {
  switch (alertType) {
    case AlertType.NewFatalIssue:
    case AlertType.NewNonfatalIssue:
    case AlertType.NewAnrIssue:
    case AlertType.Regression:
    case AlertType.Velocity:
      return crashlytics(payload);
    case AlertType.StabilityDigest: {
      const issues = payload["trendingIssues"];
      const count = Array.isArray(issues) ? issues.length : 0;
      return { title: `Stability digest: ${count} trending issues` };
    }
    case AlertType.Threshold: {
      const value = join(
        " ",
        payload["violationValue"],
        payload["violationUnit"],
      );
      const limit = join(
        " ",
        payload["thresholdValue"],
        payload["thresholdUnit"],
      );
      const measured = value && limit ? `${value} (limit ${limit})` : value;
      return { title: join(": ", payload["eventName"], measured) };
    }
    case AlertType.NewTesterIosDevice:
      return {
        title: join(
          ": ",
          "New tester device",
          payload["testerDeviceModelName"],
        ),
      };
    case AlertType.InAppFeedback:
      return {
        title: join(" ", "New tester feedback for", payload["appVersion"]),
        // projects/{project}/apps/{app}/releases/{release}/feedbackReports/{id}
        resourceId: text(payload["feedbackReport"]).split("/").pop() ?? "",
      };
  }
}

export function alertBody(alertType: AlertType, event: AlertEvent): AlertBody {
  const { title, resourceId } = describe(
    alertType,
    fields(event.data?.payload),
  );
  return {
    version: BodyVersion,
    id: event.id,
    alertType,
    ...(event.appId ? { appId: event.appId } : {}),
    title: [...(title || alertType)].slice(0, maxTitle).join(""),
    ...(resourceId ? { resourceId } : {}),
  };
}
