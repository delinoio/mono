---
title: CLI Query Insights API
description: CLI insights usage
tags: postgres, planetscale, cli, insights, query-patterns, api
---

# Query Insights via pscale CLI

Analyze slow queries and missing indexes using `pscale api`. Endpoints may change—see https://planetscale.com/docs/api/reference/getting-started-with-planetscale-api for current API docs.

## Using pscale api

The `pscale api` command makes authenticated API calls using your current login or service token (see [ps-cli-commands.md](ps-cli-commands.md#service-token-cicd) for auth setup). No need to manage auth headers manually.

```bash
pscale api "<endpoint>" [--method POST] [--field key=value] [--org <org>]
```

## Query Patterns Reports

Query Patterns reports need Query Insights enabled for the database. Use the same explicit `<org>`, `<database>` and `<branch>` values in every step. Do not rely on a default organization or on a configured pscale project.

```bash
# Generate a CSV report, wait until it is ready, and save it
pscale branch query-patterns download <database> <branch> --org <org> --output patterns.csv

# List the reports for the same branch (shows each report ID)
pscale branch query-patterns list <database> <branch> --org <org>

# Show one report. Take <report-id> from the list output
pscale branch query-patterns show <database> <branch> <report-id> --org <org>
```

There is no `create` or `status` subcommand. `download` creates the report and waits for it.

## Schema Analysis

```bash
# Get branch schema
pscale api "organizations/{org}/databases/{db}/branches/{branch}/schema"

# Lint schema for issues
pscale api "organizations/{org}/databases/{db}/branches/{branch}/schema/lint"
```

## What to Look For

| Metric                           | Indicates             | Action                          |
| -------------------------------- | --------------------- | ------------------------------- |
| High `rows_read / rows_returned` | Missing or poor index | Add index on WHERE/JOIN columns |
| High `total_time_s`              | Heavy query           | Optimize or cache               |
| High `count` with same pattern   | N+1 queries           | Batch or eager-load             |
| `indexed: false`                 | Full table scan       | Add index                       |
