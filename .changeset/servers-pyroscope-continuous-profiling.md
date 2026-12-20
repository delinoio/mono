---
"@servers/accounts-api": minor
"@servers/ownsand-api": minor
"@servers/sandrun-api": minor
---

Push continuous CPU and heap profiles to Grafana Pyroscope when `PYROSCOPE_SERVER_ADDRESS` is set. An empty `PYROSCOPE_SERVER_ADDRESS` keeps profiling off. `PYROSCOPE_CF_ACCESS_CLIENT_ID` and `PYROSCOPE_CF_ACCESS_CLIENT_SECRET` set the optional Cloudflare Access service token that the uploads send, and `server_started` records `continuous_profiling`.
