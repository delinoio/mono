# Two-replica SDK and CLI rehearsal

Use a disposable local PostgreSQL database. Bootstrap an owner and start two gateway processes with the same database and installation key. Set their `DELINO_GATEWAY_ADDR` values to `127.0.0.1:8080` and `127.0.0.1:8081`. Disable external connections, Hybrid, webhooks, cache, and shadow traffic. Use a new workspace with no real providers and no other writers.

Install `uv`, Python 3.12 and the matching Delino Gateway binary. Export the owner's management session token as `DELINO_GATEWAY_TOKEN` and the workspace ID as `DELINO_GATEWAY_WORKSPACE`. Do not use an inference key for these commands. Run the following from the repository root. The script pins the OpenAI, Anthropic and Google Gen AI SDKs and their HTTP clients in its inline dependency list.

```sh
export DELINO_GATEWAY_URL=http://127.0.0.1:8080
uv run --python 3.12 "servers/delino-gateway/acceptance/smoke.py" \
  --cli delino-gateway --replica http://127.0.0.1:8081 \
  --requests 40 --concurrency 4
```

Before the timed workload, the CLI sets up an isolated scripted Mock provider. The native clients request OpenAI embeddings, Anthropic Messages and token counts, and Gemini v1beta content and token counts. Each client must parse the expected native result. The script verifies a single settled attempt per call and no billable usage. These calls exercise SDK compatibility with synthetic responses. They do not verify live providers.

The CLI then registers a Mock provider, creates an alias, issues a restricted virtual key, and reads its policy. The same SDK client calls the alias before and after a model change. The second client reads a stream. Both clients then submit one idempotency key in parallel. Only one call may generate a response. The other must report pending work or an unavailable result with the same Request ID. A changed payload must return HTTP 409.

The timed phase alternates independent chat completions between replicas. Each request has one short message. The SDK disables retries. Latency includes the SDK call, HTTP exchange and response parsing. Percentiles use nearest rank. Throughput divides the successful request count by wall-clock time for the entire phase. The CLI checks the settled attempts and verifies that Mock did not add real usage. The script tries to revoke the key and remove its alias and provider on exit. Discard the database after the run, including on interruption.

Record the revision, binary version, PostgreSQL version, host resources, gateway settings, command, exit status and JSON summary. Distinguish client concurrency from maximum sustained capacity. Repeat with different concurrency levels to characterize the test environment. This exercise does not verify live providers, hosted billing or other API families.
