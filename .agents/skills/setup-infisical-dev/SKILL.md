---
name: setup-infisical-dev
description: Configure Infisical development variables (default) or, only on explicit production request, shared `prod` variables for deployed servers. Use only when a human invokes $setup-infisical-dev or asks to run Set Up Infisical Variables or Set Up Infisical Development Variables. Do not activate automatically for environment, configuration or Infisical tasks.
disable-model-invocation: true
---

# Set Up Infisical Variables

Run this skill only when a human explicitly invokes it. Do not start it from task similarity, from another skill or from an automation. Write all messages to the user in the language of the user's request.

Choose **one environment before any CLI call**. Never infer production from a branch, shell variable, checkout, credential or CLI default. If the request is ambiguous, names another environment or mixes environments, stop and ask for one supported target. Follow the selected contract over this skill.

- `$setup-infisical-dev` defaults to `dev` for `pnpm dev`. Read [Local development injection](../../../docs/repository-environment-contract.md#local-development-injection) and follow steps 1–7 here.
- Only an explicit `prod` or production request (for example `$setup-infisical-dev prod accounts-api`) selects `prod`. Read [Server production configuration](../../../docs/repository-environment-contract.md#server-production-configuration) and follow the [production procedure](references/production.md) **now**, including its authorization check before step 1. Do not run steps 2–7 here for production.

In either mode, derive what the repository documents for that environment and ask for what only the user can supply.

## Safety rules

- Use only the Infisical project that the checkout's `.infisical.yaml` records, the same project that the launcher `scripts/dev/with-infisical.mjs` reads. Start every CLI command and every `pnpm --filter <package> dev` command with the selector-clearing prefix of [step 1](#1-check-the-prerequisites): `env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID`. The CLI prefers these inherited variables over `.infisical.yaml`, so a stale machine-identity token or project ID in the shell would send a read or a write to another project. Run the commands in the repository root, where the CLI finds `.infisical.yaml`.
- Do not print the project ID or the organization ID, and do not show either one to the user. Show display names only.
- Pass `--env=dev` or `--env=prod` explicitly on every folder and secret command, always for the selected environment. Never read, copy or write variables across environments.
- Never print, log or echo a variable value. Do not put a value in a chat message, a command line, a commit, a PR, an issue or a file in the repository. Show names only. When a command prints values (for example a secrets table), do not run it; use the names-only commands below.
- Pass each value to the CLI through a file (`NAME=@<file>` or `--file=<file>`), never as a literal command-line argument, because the shell history and the process list keep command-line arguments. Create the file with mode `0600` outside the repository's tracked paths (in a T3 Code worktree, in `.t3-tmp/`), and delete it immediately after the command.
- A folder holds only the variables of its own package. Never put a server credential in a frontend folder. A frontend folder holds only public `PUBLIC_` build values, because the build inlines them into the browser bundle.
- Do not define a name that the contract forbids in a development folder: `PORTLESS` and `PORTLESS_*`, a listen address or port (for example `ADDR` or `STUN_ADDR`), and the reserved names that the launcher skips (`HOME`, `PATH`, `XDG_*`, `LC_*` and the others in the contract). A `.env.example` file can list such a name for deployments; do not copy it.
- Personal overrides are for `dev` only. A personal override depends on a shared entry of the same name in the same folder: Infisical rejects a personal create when that shared entry is missing. Never create a personal value first. Create the shared prerequisite first, and only with the user's approval of a suitable shared value.
- Keep a private developer value (for example a database URL of the user's own machine) in personal scope. Do not store it as a shared value. A shared prerequisite for such an override holds only a placeholder or default that the user approves for every maintainer.
- Shared values in the `dev` environment affect every maintainer. Do not overwrite or delete an existing value unless the user approves that specific change.
- Never commit `.infisical.yaml`, `.infisical.json` or a file that contains a value.

## 1. Check the prerequisites

**Shell and utilities.** Meet this requirement before you run a command of this skill. The commands need a POSIX shell: they use `env -u`, command substitution, line continuations, pipes, `sed`, `head` and `tr`. They also run `node`, and a generated value needs `openssl`. PowerShell and Command Prompt cannot run these commands as written. Do not translate the commands into another shell, because a translation can lose the selector-clearing prefix.

On Windows, use Git Bash from [Git for Windows](https://gitforwindows.org/). It includes the utilities above; `node` is the workspace Node.js. If your harness has a PowerShell tool and a Bash tool, use the Bash tool. Do not start `bash` from PowerShell, because that command can start the WSL shell, which has its own tools and CLI login. In Git Bash, `uname -s` prints a name that starts with `MINGW`. Git Bash also needs these two actions:

- Run `export MSYS2_ARG_CONV_EXCL='--path='` in each shell call that runs a command with `--path`, also when the harness starts a new shell for each call. Without it, Git Bash rewrites a folder such as `--path="/servers/accounts-api"` into a Windows path below the Git installation, and the CLI gets the wrong folder.
- Windows ignores the letter case of variable names, but `env -u` does not. A selector with another letter case, for example `Infisical_Token`, stays set behind the prefix of item 5 below, and the CLI reads it. Run this check, which prints names only:

  ```sh
  node -e '
    const selectors = ["INFISICAL_TOKEN", "INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN", "TOKEN", "INFISICAL_PROJECT_ID"];
    for (const name of Object.keys(process.env)) {
      if (selectors.includes(name.toUpperCase()) && !selectors.includes(name)) console.log(name);
    }
  '
  ```

  If it prints a name, ask the user to remove that variable, and stop until the check prints nothing.

Run these checks in the repository root of the current checkout (`git rev-parse --show-toplevel`). The launcher reads the project configuration only from there.

1. **CLI.** Run `infisical --version`. If the command is missing, tell the user to install the [Infisical CLI](https://infisical.com/docs/cli/overview), and stop until the user confirms the installation.
2. **Project configuration.** Look for `.infisical.yaml` in the repository root. The launcher does not read the `.infisical.json` file of older CLI versions.
   - If the root has only `.infisical.json`, ask the user to update the CLI and to run `infisical migrate-config` in the repository root (`! infisical migrate-config` in Claude Code). Do not use `infisical init` for this case: it writes a new `.infisical.yaml` that holds only the project ID and loses the other settings, such as the domain. `migrate-config` converts the file and keeps every setting. Then check the new file as described below.
   - For `prod`, if the file is missing, stop and ask the authorized operator to link this checkout to the deployment project. Never copy a development link or relink a checkout yourself.
   - For `dev`, if the file is missing in a linked worktree, find the main checkout with `git worktree list --porcelain` (the first `worktree` entry). If the main checkout has the file, copy it to the root of the current checkout and tell the user that you copied it.
   - For `dev`, if no checkout has the file, ask the user to run `infisical init` in the repository root and to select the development project. The command is interactive; in Claude Code the user can run it with `! infisical init`.
   - Inspect only the host without printing the file. If it sets `general.domain` or `domain`, show the host to the user and continue only when the user confirms that the team operates that instance. The CLI sends its credentials to that host.
3. **Login.** Check `infisical login status` without displaying raw output. If the session is missing or expired, ask the user to run `infisical login` (interactive; `! infisical login` in Claude Code), then retry. Verify the login host against the checkout and the intended instance before looking up the project. Do not use a secrets export to test production access.
4. **Command family.** CLI versions use different command names. Run `infisical secrets-manager --help`.
   - If it succeeds, use the current commands: `infisical secrets-manager secrets create`, `secrets update`, `folders get` and `folders create <name>`.
   - If it fails, stop for `prod`. For `dev` only, use the legacy commands: `infisical secrets set`, `infisical secrets folders get` and `infisical secrets folders create --name=<name>`.
   - Before you use a command for the first time, read its `--help` output and confirm the flags (`--env`, `--path`, `--type`, `--file`). Do not guess a flag.
5. **Selector-clearing prefix.** The CLI takes a project and a token from these inherited variables before it reads `.infisical.yaml`: `INFISICAL_PROJECT_ID`, `INFISICAL_TOKEN`, `INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN` and the legacy `TOKEN`. Every CLI command in this skill, and the startup check in [step 6](#6-verify), runs behind this prefix, so that only the login session and the project in `.infisical.yaml` apply:

   ```text
   env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID
   ```

   Do not pass `--token` or `--projectId` to a command. A user who wants to work with a token or another project runs `infisical init` for that project in this checkout, so that `.infisical.yaml` and the launcher agree.
6. **Target.** Resolve the project that `.infisical.yaml` links and check its display names. Substitute the literal `dev` or `prod` for `<environment>` and the verified Infisical origin for `<verified-origin>`. The block looks up the project and its organization with read-only commands. The environment label states the selection, not proof of access.

   ```sh
   target_env='<environment>'
   case "$target_env" in dev|prod) ;; *) exit 1 ;; esac
   origin='<verified-origin>'
   project_id=$(sed -n 's/^[[:space:]]*project-id:[[:space:]]*//p' .infisical.yaml | head -n 1 | tr -d "\"'[:space:]")
   [ -n "$project_id" ] || exit 1
   project_json=$(env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID \
     -u LOG_LEVEL -u LOG_DESTINATION -u LOG_FORMAT \
     infisical secrets-manager projects get "$project_id" --domain="$origin" -o json --silent \
     --log-level=warn --log-destination=stderr 2>/dev/null) || {
       echo 'error: project lookup failed' >&2; exit 1
     }
   org_list=$(env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID \
     -u LOG_LEVEL -u LOG_DESTINATION -u LOG_FORMAT \
     infisical org list --domain="$origin" --log-level=warn --log-destination=stderr 2>/dev/null) || {
       echo 'error: organization lookup failed' >&2; exit 1
     }
   printf '%s\n' "$org_list" | PROJECT_JSON="$project_json" LINKED_ID="$project_id" node -e '
       let input = "";
       process.stdin.setEncoding("utf8");
       process.stdin.on("data", (chunk) => {
         input += chunk;
       });
       process.stdin.on("end", () => {
         let project;
         try {
           project = JSON.parse(process.env.PROJECT_JSON);
         } catch {
           process.exit(1);
         }
         if (project?.id !== process.env.LINKED_ID || !project.name || !project.orgId) process.exit(1);
         // The table is padded with spaces to columns of code points.
         const [header, ...rows] = input.split("\n");
         const row = rows.find((line) => line.trim().split(/\s+/).pop() === project.orgId);
         const name =
           row &&
           Array.from(row)
             .slice(header.indexOf("NAME"), header.indexOf("SLUG"))
             .join("")
             .replace(/^ {2}\u2514\u2500 /, "")
             .trim();
         if (process.argv[1] === "prod" && !name) process.exit(1);
         console.log("project: " + project.name);
         console.log("organization: " + (row ? name : "unknown"));
         console.log("environment: " + process.argv[1]);
       });
     ' "$target_env"
   ```

   `org list` prints a table whose columns are padded with spaces: `CURRENT` (which marks the organization that the profile uses), `NAME`, `SLUG` and `ID`. The block finds the row by the organization ID in the last column, which it never prints, reads the name between the `NAME` and `SLUG` headings, and removes the `└─` prefix of a sub-organization. Confirm the output and the flags in the `--help` output of both commands (`infisical secrets-manager projects get --help`, `infisical org list --help`). If a command fails, report its error and stop. If the organization is `unknown`, ask the user to check which organization the profile uses (`infisical org list`, `infisical profile set-org`).
   - With a legacy CLI (step 4), `projects get` and `org list` do not exist. Tell the user that the CLI cannot show the display names, name the host, and ask the user to confirm in the Infisical dashboard that the project of this checkout is the development project and to give you its project and organization display names. Use those answers in the plan.
   - Keep the project ID in memory only for comparison before writes. Do not write it to a file, a command line that you show, or the report.

For `prod`, return to the [production procedure](references/production.md). All remaining steps here apply only to `dev`.

## 2. Make the variable inventory

1. Read the package table in [Local development injection](../../../docs/repository-environment-contract.md#local-development-injection). It gives each package that uses the launcher and its Infisical folder (the package directory with a leading `/`). Configure every package in that table, unless the user named only some packages.
2. For each package, find the variables that its development server reads. Read these sources:
   - The configuration section of the package's owning contract. Find the contract through [the documentation catalog](../../../docs/README.md).
   - The package's `.env.example` file.
   - The development launcher of the package (for example `scripts/dev.mjs` of a server). It can apply a development default when a variable is unset, or skip the server when a required variable is unset.
   - The configuration validation of the package (for example the config loader of a server or `rsbuild.config.ts` of a frontend).
3. Give each variable exactly one disposition:

   | Disposition | When                                                                                                                                                                                                                                            | Action                                                                                                   |
   | ----------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
   | `unset`     | The code default or the launcher default is correct for development (for example the `CORS_ORIGINS` default of a server launcher), or the contract forbids the name in a development folder.                                                    | Do not set it. Record the reason.                                                                        |
   | `derived`   | The repository documents the development value, for example the loopback origin of another development server in [Process boundaries](../../../docs/repository-environment-contract.md#process-boundaries) (a frontend `PUBLIC_API_ORIGIN`). | Set the documented value. Cite the source.                                                               |
   | `generated` | The value is a random key that the contract lets you create, and development needs it.                                                                                                                                                          | Generate it locally (for example with `openssl rand`) into a `0600` file in the format that the contract gives. |
   | `user`      | Only the user can supply it: an external account or tenant value (for example a Logto endpoint or application ID), a database URL, or a third-party credential.                                                                                 | Ask the user, as [step 4](#4-ask-the-user-for-missing-values) describes.                                 |
   | `optional`  | It enables a feature that development does not need (for example object storage for exports).                                                                                                                                                 | Ask the user whether to enable the feature. Without a yes, leave it unset.                               |

   Do not copy a production value from a `.env.example` file or a contract into the `dev` environment. A `.env.example` value is a placeholder or a deployment default, not a development value.

## 3. Read the current state

For each folder, read which names already exist, without their values:

```sh
env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID \
  -u LOG_LEVEL -u LOG_DESTINATION -u LOG_FORMAT \
  infisical export --env=dev --path="<folder>" --format=json --silent \
  --log-level=warn --log-destination=stderr \
  | node -e '
    let input = "";
    process.stdin.setEncoding("utf8");
    process.stdin.on("data", (chunk) => {
      input += chunk;
    });
    process.stdin.on("end", () => {
      let exported;
      try {
        exported = JSON.parse(input);
      } catch {
        console.error("infisical export did not print JSON");
        process.exitCode = 1;
        return;
      }
      const names = Array.isArray(exported)
        ? exported.map((entry) => entry.key)
        : Object.keys(exported);
      console.log(names.sort().join("\n"));
    });
  '
```

The command fails when the folder does not exist; check the folder with the `folders get` command of your command family. This effective export includes your personal overrides, so it cannot tell a shared name from your own override.

The effective export also includes the names that a secret import links into the folder (`--include-imports` defaults to `true`), so a name in it can come from another folder or environment and not from the folder itself. Two more passes separate the three sources. Run the same command again for each pass, with these flags added to the `infisical export` line:

| Pass                | Added flags                                      | Lists                                                                    |
| ------------------- | ------------------------------------------------ | ------------------------------------------------------------------------ |
| effective           | none (the command above)                         | direct shared names, imported names and personal overrides               |
| direct shared       | `--include-imports=false --secret-overriding=false` | the shared entries that the folder itself holds                       |
| direct with personal | `--include-imports=false`                        | the direct shared entries and the personal overrides, without imports     |

Confirm both flags in `infisical export --help` (or `infisical secrets-manager secrets export --help`) before you use them. Do not guess a flag, and do not use a command that prints values. All passes print names only.

The command removes the project and token selectors of [step 1](#1-check-the-prerequisites) from the CLI environment, so the export reads the project of `.infisical.yaml` whatever the shell sets. It also removes `LOG_LEVEL`, `LOG_DESTINATION` and `LOG_FORMAT` from the CLI environment and passes `--log-level=warn --log-destination=stderr`, as the launcher `scripts/dev/with-infisical.mjs` does. Otherwise a shell value such as `LOG_LEVEL=debug` or `LOG_DESTINATION=stdout` (the servers read `LOG_LEVEL`) can put CLI log lines on the JSON stream, and the inventory fails with `infisical export did not print JSON`. Keep both parts in every pass.

Compare the three name lists and give each name one scope state:

| In effective list | In direct shared list | In direct with personal list | Scope state                                                                                                                                                  |
| ----------------- | --------------------- | ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| yes               | yes                   | yes                          | `shared`: the folder holds a direct shared entry. A personal override can be planned.                                                                        |
| yes               | no                    | yes                          | `personal-only`: a personal override without a direct shared entry. Report it; do not assume that it is complete.                                            |
| yes               | no                    | no                           | `imported-only`: a name that only a secret import supplies. It is not a direct shared entry, and Infisical does not accept a personal override for it.       |
| no                | no                    | no                           | `missing`: no scope has the name.                                                                                                                            |
| any other combination |                   |                              | `unverified`: the passes disagree (for example a name in the direct shared list but not in the effective list). Run the passes again; do not plan from it. |

A shared name can also have a personal override of the same name. The direct shared list and the direct-with-personal list cannot show it, because both have the same names for it. To check whether a personal override exists for a shared name, ask the user. If the user does not know, treat the name as possibly overridden and preserve it.

Compare the existing names with the inventory:

- A required name that exists: keep it. Do not ask for it again unless the user reports that its value is wrong. A name in the `shared` state can still need a personal override when the value differs for each developer; ask in step 4.
- An existing personal override: keep it. Replace it only when the user approves that specific change.
- A name that the contract forbids in the folder, or a server credential in a frontend folder: report it to the user and ask whether to delete it.
- A name that the package does not read: report it. Do not delete it without the user's approval.

## 4. Ask the user for missing values

Ask for all `user` and `optional` values in one batch, not one at a time. For each value, tell the user:

- the name, the folder and what the server uses it for;
- whether development needs it, and what happens without it (for example: without `DATABASE_URL`, the `ownsand-api` launcher skips the server and `pnpm dev` starts the other servers);
- where to find it (for example the Logto console of the development tenant), and the format that the contract requires;
- whether it is a secret.

Also ask whether each value is the same for every maintainer (store it as a shared value) or differs for each developer (store it as a personal override with `--type=personal`). A team tenant value is usually shared. A URL of a database on the user's own machine is usually personal. When the answer is not clear, ask; do not decide alone.

For each value that the user wants as a personal override, check its scope state from step 3:

- `shared`: the direct shared prerequisite exists. Plan the personal override.
- `missing`, `personal-only` or `imported-only`: the direct shared prerequisite is missing (an imported name is not a direct shared entry). Tell the user that Infisical rejects a personal create without it. Ask whether to create a shared entry first, and which suitable shared value to use (for example a placeholder or a default that is valid for every maintainer). Never put the private developer value in the shared entry. If the user does not approve a shared value, leave the override unresolved. For an `unverified` name, run the passes of step 3 again before you plan; if it stays `unverified`, leave the override unresolved and report it.

Collect values safely:

- For a secret value, use the harness's secret input tool when one exists, for example T3 Code `request_secret` with `delivery: "file"`, and pass the file it returns to the CLI as `NAME=@<file>`. Without such a tool, give the user a file path (mode `0600`, outside the tracked paths) and ask the user to write the value into it. Do not ask the user to paste a secret into the chat.
- A public value (for example a `PUBLIC_` value or a Logto application ID) can come in the chat. Still pass it to the CLI through a file.

If the user skips a value, leave it unset and record what does not work without it.

## 5. Confirm and write

1. Show the plan to the user before you write anything. Start it with the verified target from [step 1](#1-check-the-prerequisites): the Infisical host, the project display name, the organization display name and the environment `dev`. Do not show an ID, a token or a value. List each folder, and for each variable: the name, the disposition, the source (contract, default, generated or user) and `shared` or `personal`. Mark each change to an existing value. Show names and scope only; do not show values.
   - For each personal override, list its direct shared prerequisite in the plan: `exists` (scope state `shared`), `to create` (scope state `missing`, `personal-only` or `imported-only`, with the approved source of its shared value) or `unverified` (the passes disagree; the override is unresolved). An imported-only name never counts as `exists`. Order the plan shared first, personal second.
   - List each override that stays unresolved because the user did not approve a shared prerequisite, with the reason.
   - List each existing personal override as `preserved`, unless the user approved a change.
2. Write only after the user approves the plan. Before the first write, read the linked project ID from `.infisical.yaml` again (the `project_id` assignment in step 1) and compare it, without printing it, with the ID that you kept. Compare the host of `general.domain` or `domain` the same way. If the linked project or the host changed after the approval (for example the user ran `infisical init` meanwhile), write nothing: resolve the target again, show the new target, and ask the user to approve the plan again. Repeat the comparison before each later write batch (folders, shared entries, personal overrides).
3. Write in this order: folders, then shared entries (including each shared prerequisite), then personal overrides. Never run a personal create before its shared entry exists. If a shared write fails, skip the dependent personal overrides and report them as unresolved.
4. Create each missing folder with the `folders create` command of your command family, with `--env=dev`, behind the prefix of step 1. Current CLI versions create missing parent folders; with a legacy CLI, create `/servers` or `/apps` first when it is missing.
5. For each new name, run the `create` command (legacy: `secrets set`) behind the prefix of step 1, with `--env=dev --path="<folder>"`, the `--type` from the plan and `NAME=@<file>`. For an approved change to an existing name, use the `update` command (legacy: `secrets set`).
6. Record the outcome of each write command per entry: the name, the folder, the scope that the command targeted (`shared` or `personal`) and whether the command succeeded or failed, without any value. This record is the only evidence of a personal write. Do not infer it from a names-only export.
7. Delete each value file immediately after its command, also when the command fails.

## 6. Verify

1. Run all three names-only exports from [step 3](#3-read-the-current-state) (effective, direct shared and direct with personal) for each folder. Use them to verify name coverage and shared scope only: every planned name must appear in the effective list, and a written shared prerequisite must appear in the direct shared list, not only in the effective list. A personal override of a shared name does not change any of the three name lists, because they print the same names with and without it. Do not report a personal override as verified from these exports, and do not conclude from a name in the direct shared list that no personal override exists.
   - Take the personal scope of each planned override from its per-entry write outcome in [step 5](#5-confirm-and-write). A successful `--type=personal` command means that the write was accepted; it does not show the later state. Report the personal scope as `written` for a successful command, `failed` for a failed one, and `unverified` when no write outcome exists, for example for an override that the user created earlier or in the Infisical dashboard.
   - Report the personal scope of a name as `confirmed` only when a supported names-only check shows it (confirm that your CLI version has one in its `--help` output before you rely on it) or when the user confirms it in the Infisical dashboard. Otherwise keep it `unverified`. Do not run a command that prints values, and do not replace an existing override to test for it.
2. Start each configured package's development server once with the prefix of step 1: `env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID pnpm --filter <package> dev`. The launcher passes the inherited environment to the CLI, so without the prefix a shell value would redirect the startup check to another project than the one that you configured. Stop it after it reports that it is ready or after it fails. Read the `dev_env_infisical` record of the launcher: it gives the mode and the count of injected variables. Confirm that the server started (for example a server answers `GET /healthz` on its loopback port, and a frontend development server starts without a configuration validation error). Do not print the server's environment.
3. If a server fails because of its configuration, find the variable, fix it through steps 4 and 5, and verify again. If it fails for another reason (for example no Postgres server runs at the URL that the user gave), report the cause and do not change unrelated code or configuration.
4. Stop every process that you started, and delete every value file that you created.

## 7. Report

Report in the user's language:

- for each folder: the names that you set, with their disposition, source and `shared` or `personal`, and the names that already existed;
- each name that you left unset, and why;
- each personal override that stays unresolved because its shared prerequisite is missing or the user did not approve a shared value, and what the user can do;
- each existing personal override that you preserved;
- the personal scope of each name as `written`, `failed`, `confirmed` or `unverified`, as [step 6](#6-verify) defines. Never report a shared-only name as a verified personal override, and report every personal scope that the names-only exports cannot show as `unverified`;
- each value that the user skipped, and what does not work without it;
- the result of each development server start;
- any action that only the user can do (for example start a local Postgres server or register a Logto application).

Do not include any value in the report.
