---
"accounts-api": minor
"ownsand-api": minor
"sandrun-api": minor
---

Push continuous CPU and heap profiles to Grafana Pyroscope when `PYROSCOPE_SERVER_ADDRESS` is set. An empty `PYROSCOPE_SERVER_ADDRESS` keeps profiling off. `PYROSCOPE_BASIC_AUTH_USER` and `PYROSCOPE_BASIC_AUTH_PASSWORD` set the optional basic auth of the Pyroscope server, and `server_started` records `continuous_profiling`.
