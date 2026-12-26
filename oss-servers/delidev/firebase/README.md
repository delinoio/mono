# Firebase alerts for DeliDev

Firebase sends its alerts only to its console, email and functions. These Cloud Functions forward your Firebase project's alerts to a [DeliDev relay](../README.md), so that your devices show a notification. You deploy them in your own project.

They forward alerts from Crashlytics, Performance Monitoring and App Distribution. The relay receives the alert type, the Firebase app ID, a short title and the ID of the issue or feedback report. It does not receive a tester's name, email address, device identifier or feedback text.

## Before you start

- Your Firebase project needs the Blaze plan, because Cloud Functions requires it.
- You need Node.js 22 or later, pnpm and permission to deploy functions in the project.
- In the DeliDev app, enable notifications for a Firebase connection and copy the endpoint URL. Keep the URL secret: anyone who has it can send notifications to your devices.

## Deploy

1. Install the dependencies in a checkout of the repository:

   ```sh
   pnpm install --filter @delino/delidev-firebase
   cd oss-servers/delidev/firebase
   ```

2. Sign in and store the endpoint URL. The command asks for the value:

   ```sh
   npx firebase-tools@16.0.1 login
   npx firebase-tools@16.0.1 functions:secrets:set DELIDEV_ENDPOINT_URL --project <project ID>
   ```

3. Deploy the functions. When the command asks, confirm that a failed function runs again:

   ```sh
   npx firebase-tools@16.0.1 deploy --only functions:delidev --project <project ID>
   ```

The functions use their own codebase named `delidev`, so the command does not change other functions in the project.

## Change or remove

- To use another endpoint, set `DELIDEV_ENDPOINT_URL` again and deploy again.
- To forward fewer alerts, delete the exports that you do not need in [src/index.ts](src/index.ts) before you deploy.
- To stop, delete the functions with the prefix `delidev` in the Firebase console. Then delete the endpoint in the DeliDev app.

## Failures

Each function logs one `delidev_alert` record with a `result` for each attempt. The log never contains the endpoint URL or the title.

| Result        | Meaning                                                                                                                |
| ------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `sent`        | The relay accepted the alert.                                                                                          |
| `temporary`   | The relay did not answer or was busy. Cloud Functions tries again.                                                     |
| `rejected`    | The relay does not know the endpoint or cannot read the alert. Check the endpoint in the app and set the secret again. |
| `invalid_url` | The secret is not an HTTPS endpoint URL.                                                                               |
| `too_old`     | The alert is more than one hour old, so the function dropped it.                                                       |
