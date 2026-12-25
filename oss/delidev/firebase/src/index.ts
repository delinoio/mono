// SPDX-License-Identifier: Apache-2.0
//
// Cloud Functions that forward the alerts of a Firebase project to an endpoint
// of a DeliDev relay. The user deploys them in their own project.
import { write } from "firebase-functions/logger";
import { defineSecret } from "firebase-functions/params";
import { onAlertPublished } from "firebase-functions/v2/alerts";
import { AlertType } from "./body.ts";
import { forward } from "./forward.ts";

// The endpoint URL that the DeliDev app shows. Anyone who has it can send events
// to the devices of the user, so it is a secret and not a normal parameter.
const endpointUrl = defineSecret("DELIDEV_ENDPOINT_URL");

function forwardAlert(alertType: AlertType) {
  return onAlertPublished(
    { alertType, secrets: [endpointUrl], retry: true, maxInstances: 2 },
    async (event) => {
      await forward(alertType, event, {
        url: endpointUrl.value(),
        log: (severity, fields) =>
          write({ severity, message: "delidev_alert", ...fields }),
      });
    },
  );
}

export const delidevNewFatalIssue = forwardAlert(AlertType.NewFatalIssue);
export const delidevNewNonfatalIssue = forwardAlert(AlertType.NewNonfatalIssue);
export const delidevNewAnrIssue = forwardAlert(AlertType.NewAnrIssue);
export const delidevRegression = forwardAlert(AlertType.Regression);
export const delidevVelocity = forwardAlert(AlertType.Velocity);
export const delidevStabilityDigest = forwardAlert(AlertType.StabilityDigest);
export const delidevThreshold = forwardAlert(AlertType.Threshold);
export const delidevNewTesterIosDevice = forwardAlert(
  AlertType.NewTesterIosDevice,
);
export const delidevInAppFeedback = forwardAlert(AlertType.InAppFeedback);
