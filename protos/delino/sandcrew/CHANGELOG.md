# @delino/sandcrew-protos

## 0.0.3

### Patch Changes

- 6d7abd0: Adding a session secret no longer replaces an existing secret with the same name when the settings page shows an older list. The console now reports that the name is in use.

## 0.0.2

### Patch Changes

- 63a02f3: Send a `client_request_id` with a new session and with a restart from a transcript, and keep it when you retry the same request, so that the service can recognize the retry.

## 0.0.1

### Patch Changes

- e436065: Add `client_message_id` to `AnswerPermissionRequest` so a retry of an accepted permission answer can be told apart from a second answer to a settled request.
