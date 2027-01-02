// SPDX-License-Identifier: Apache-2.0
//
// Tests for `deploy-targets.sh` against stubbed CLIs.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { delimiter, dirname, join } from "node:path";
import test from "node:test";
import {
  baseEnv,
  blobA,
  blobNew,
  changesetTree,
  changesetTrees,
  comparePath,
  guard,
  invalidPlanFile,
  mainBranch,
  mainBranchResponse,
  root,
  runGuard,
  runs,
  scratch,
  shellStub,
  skip,
  stubGh,
  treeEntry,
  writeChangesetPlan,
} from "./deploy-fixtures.mjs";
import {
  addChangeset,
  changesetBlobs,
  git,
  planRelease,
  recoveryRunId,
  releaseFixture,
  remoteGit,
  runRecovery,
  runRelease,
  writeChangeset,
} from "./deploy-release-fixtures.mjs";

const targetsEnv = { ...baseEnv };
delete targetsEnv.BUILD_VARIABLES;
delete targetsEnv.SITES_ROOT;
// `check-pending-changesets.sh` exits early when the host exports
// `RUNS_ONLY=true`. Drop it so the fixtures that spread `targetsEnv` see the
// documented default. Per-test `env` overrides are spread after `targetsEnv`
// and still reach the scripts.
delete targetsEnv.RUNS_ONLY;
const provider = join(root, "scripts/ci/deploy-provider.sh");

// --- deploy-targets.sh -----------------------------------------------------

const targets = join(root, "scripts/ci/deploy-targets.sh");

// Installs a `jq` wrapper that runs the real `jq` for every program except the
// target enumeration (a program with `@tsv`). Enumeration prints the first
// `rows` rows of the real output and then exits with `status`, as a producer
// that crashes or is killed after a partial list. It is not logged to
// `calls.log`, so the log keeps only the deploy commands.
function targetsJqWrapper(bin, rows, status) {
  const realJq = spawnSync("sh", ["-c", "command -v jq"], {
    encoding: "utf8",
  }).stdout.trim();
  const file = join(bin, "jq");
  writeFileSync(
    file,
    `#!/usr/bin/env bash
for arg in "$@"; do
  if [[ "$arg" == *@tsv* ]]; then
    "${realJq}" "$@" | head -n ${rows}
    exit ${status}
  fi
done
exec "${realJq}" "$@"
`,
  );
  chmodSync(file, 0o755);
}

// Runs deploy-targets.sh with stubbed `pnpm`, `curl`, guard and provider. The
// provider stub runs the local Pages ID parser and skips polling. The guard
// fails once `withdrawn` exists, as when a changeset is withdrawn on main. The
// script appends its job summary to `summary.md` in the fixture directory,
// never to the `GITHUB_STEP_SUMMARY` file that this process may inherit from a
// CI job; the content is returned as `summary`.
function runTargets(
  t,
  command,
  {
    env = {},
    pnpmBody = "",
    curlBody = "printf 200",
    relativeCdpath,
    guardResponses,
    jqRows,
    jqExit = 23,
  } = {},
) {
  const dir = scratch(t);
  const ghBin = guardResponses && stubGh(scratch(t), guardResponses);
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(dir, "calls.log"), "");
  if (jqRows !== undefined) targetsJqWrapper(bin, jqRows, jqExit);
  shellStub(bin, "sleep");
  shellStub(bin, "curl", curlBody);
  shellStub(
    bin,
    "pnpm",
    `if [[ "$1 $2 $3 $4" == "exec wrangler pages deploy" ]]; then
  (
    while (( $# > 0 )) && [[ "$1" != "--project-name" ]]; do shift; done
    jq -nc --arg id "pages-\${2:?missing Pages project}" \\
      '{type: "pages-deploy", version: 1, deployment_id: $id}' \\
      > "\${WRANGLER_OUTPUT_FILE_PATH:?missing Wrangler output path}"
  ) || exit 1
fi
${pnpmBody}`,
  );
  const guardStub = shellStub(
    bin,
    "guard",
    ghBin
      ? 'exec bash "$REAL_DEPLOY_GUARD"'
      : '[[ ! -e "$STUB_DIR/withdrawn" ]] || { echo "::error::The plan is stale"; exit 1; }',
  );
  const providerStub = shellStub(
    bin,
    "provider",
    `case "$1" in
  pages-id) exec "$REAL_DEPLOY_PROVIDER" "$@" ;;
  wait-pages) exit 0 ;;
  *) exit 2 ;;
esac`,
  );
  // Site outputs, relative to the working directory, as after a build.
  for (const site of ["console", "docs", "site"]) {
    mkdirSync(join(dir, "apps", site, "dist"), { recursive: true });
  }
  const summary = join(dir, "summary.md");
  writeFileSync(summary, "");
  const script =
    relativeCdpath === undefined ? targets : "scripts/ci/deploy-targets.sh";
  if (relativeCdpath !== undefined) {
    mkdirSync(join(dir, "scripts/ci"), { recursive: true });
    symlinkSync(targets, join(dir, script));
    symlinkSync(guard, join(dir, "scripts/ci/check-pending-changesets.sh"));
    symlinkSync(
      join(dirname(guard), "changeset-plan.sh"),
      join(dir, "scripts/ci/changeset-plan.sh"),
    );
    mkdirSync(join(dir, "competing/scripts/ci"), { recursive: true });
  }
  const result = spawnSync("bash", [script, command], {
    cwd: dir,
    encoding: "utf8",
    env: {
      ...targetsEnv,
      CDPATH: relativeCdpath,
      PATH: [bin, ghBin, baseEnv.PATH].filter(Boolean).join(delimiter),
      REAL_DEPLOY_GUARD: guard,
      REPOSITORY: "owner/repo",
      WORKFLOW: "deploy.yml",
      GITHUB_RUN_NUMBER: "7",
      CHECK_RETRY_DELAY: "0",
      GITHUB_STEP_SUMMARY: summary,
      STUB_DIR: dir,
      RUNNER_TEMP: dir,
      SHA: "a".repeat(40),
      DEPLOY_GUARD: guardStub,
      CHANGESET_PLAN_FILE: writeChangesetPlan(dir, blobA, { a: blobA }),
      DEPLOY_PROVIDER: providerStub,
      REAL_DEPLOY_PROVIDER: provider,
      SITES: JSON.stringify([
        {
          name: "docs",
          version: "1.0.0",
          project: "docs",
          output: "apps/docs/dist",
        },
        {
          name: "site",
          version: "1.0.0",
          project: "site",
          output: "apps/site/dist",
        },
      ]),
      ...env,
    },
  });
  return {
    ...result,
    dir,
    summary: readFileSync(summary, "utf8"),
    calls: readFileSync(join(dir, "calls.log"), "utf8").trim().split("\n"),
  };
}

// Two sites in a plan order that is not alphabetical, so a script that sorts
// the sites by name no longer matches the order that the plan lists.
const nonalphabeticalSites = JSON.stringify([
  {
    name: "@apps/site",
    version: "1.0.0",
    project: "site",
    output: "apps/site/dist",
  },
  {
    name: "@apps/docs",
    version: "1.0.0",
    project: "docs",
    output: "apps/docs/dist",
  },
]);

test("targets check the plan before each site upload", { skip }, (t) => {
  const result = runTargets(t, "static-sites", {
    env: { SITES: nonalphabeticalSites },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const docsOutput = join(result.dir, "wrangler-docs.ndjson");
  const siteOutput = join(result.dir, "wrangler-site.ndjson");
  const order = result.calls.map((call) =>
    call.startsWith("pnpm exec wrangler ")
      ? `pnpm exec wrangler ${call.match(/ --project-name (\S+)/)?.[1]}`
      : call.trimEnd(),
  );
  assert.deepEqual(order, [
    "guard",
    "pnpm exec wrangler site",
    `provider pages-id ${siteOutput}`,
    "provider wait-pages site pages-site",
    "guard",
    "pnpm exec wrangler docs",
    `provider pages-id ${docsOutput}`,
    "provider wait-pages docs pages-docs",
  ]);
  for (const [output, id] of [
    [docsOutput, "pages-docs"],
    [siteOutput, "pages-site"],
  ]) {
    assert.deepEqual(JSON.parse(readFileSync(output, "utf8")), {
      type: "pages-deploy",
      version: 1,
      deployment_id: id,
    });
  }
});

test(
  "targets verify the SandCrew API before a Console upload",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      env: {
        SITES: JSON.stringify([
          {
            name: "@apps/console",
            version: "0.1.8",
            project: "console",
            output: "apps/console/dist",
          },
        ]),
      },
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(result.calls, [
      "curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --write-out %{http_code} --output /dev/null https://sandcrew.api.delino.io/healthz",
      "guard ",
      "pnpm exec wrangler pages deploy ./apps/console/dist --project-name console --branch main --commit-hash aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --commit-message @apps/console@0.1.8",
      `provider pages-id ${join(result.dir, "wrangler-console.ndjson")}`,
      "provider wait-pages console pages-console",
    ]);
  },
);

test(
  "targets block a Console upload when the SandCrew API is unavailable",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      curlBody: "printf 302",
      env: {
        SITES: JSON.stringify([
          {
            name: "@apps/console",
            version: "0.1.8",
            project: "console",
            output: "apps/console/dist",
          },
        ]),
      },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /SandCrew control plane health check failed/);
    assert.deepEqual(result.calls, [
      "curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --write-out %{http_code} --output /dev/null https://sandcrew.api.delino.io/healthz",
    ]);
    assert.equal(result.summary, "## Static sites\n");
  },
);

test(
  "targets block a Console upload when the plan becomes stale during the SandCrew health check",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      curlBody: 'touch "$STUB_DIR/withdrawn"\nprintf 200',
      env: {
        SITES: JSON.stringify([
          {
            name: "@apps/console",
            version: "0.1.8",
            project: "console",
            output: "apps/console/dist",
          },
        ]),
      },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /The plan is stale/);
    assert.deepEqual(
      result.calls.map((call) => call.split(" ")[0]),
      ["curl", "guard"],
    );
    assert.equal(result.summary, "## Static sites\n");
  },
);

test(
  "targets resolve the default guard when invoked by relative path with CDPATH",
  { skip },
  (t) => {
    for (const relativeCdpath of [".", "competing:."]) {
      const result = runTargets(t, "static-sites", {
        relativeCdpath,
        env: { CHANGESET_PLAN_FILE: "", DEPLOY_GUARD: "" },
      });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(result.stdout, /CHANGESET_PLAN_FILE is missing/);
      assert.deepEqual(result.calls, [""]);
    }
  },
);

test(
  "targets perform no upload when the plan file is missing or invalid",
  { skip },
  (t) => {
    for (const command of ["static-sites"]) {
      for (const contents of [
        undefined,
        "{",
        JSON.stringify({
          sha: "0".repeat(40),
          blobs: { a: blobA },
          consumedBlobs: { a: blobA },
        }),
      ]) {
        const result = runTargets(t, command, {
          guardResponses: {},
          env: { CHANGESET_PLAN_FILE: invalidPlanFile(t, contents) },
        });
        assert.equal(result.status, 1, result.stdout + result.stderr);
        assert.match(
          result.stdout,
          /CHANGESET_PLAN_FILE is missing|Invalid changeset plan/,
        );
        assert.ok(
          !result.calls.some((call) => /^pnpm exec wrangler /.test(call)),
        );
      }
    }
  },
);

test(
  "a 1,686-entry plan drives deployment, release and recovery",
  { skip },
  (t) => {
    const { dir, remote, work } = releaseFixture(t, { pages: true });
    const plannedIds = Array.from(
      { length: 1684 },
      (_, i) =>
        `release-tooling-follow-up-change-${String(i).padStart(4, "0")}`,
    );
    for (const id of plannedIds)
      writeChangeset(work, id, { "@apps/docs": "patch" });
    writeChangeset(work, "ignored", { "@apps/delidev": "patch" });
    const sha = addChangeset(work, "empty", {});
    const plan = planRelease(work);
    const pending = changesetBlobs(work, sha);
    const { ignored, ...consumed } = pending;
    assert.equal(Object.keys(pending).length, 1686);
    assert.deepEqual(
      plan.ids.changesets.toSorted(),
      Object.keys(pending).toSorted(),
    );
    assert.deepEqual(
      plan.ids.consumedChangesets.toSorted(),
      Object.keys(consumed).toSorted(),
    );
    assert.equal(plan.sha, sha);
    assert.deepEqual(plan.blobs, pending);
    assert.deepEqual(plan.consumedBlobs, consumed);
    assert.equal(plan.outputs.has_static_sites, "true");
    assert.ok(Buffer.byteLength(JSON.stringify(plan.blobs)) > 131072);
    assert.ok(Buffer.byteLength(JSON.stringify(plan.consumedBlobs)) > 131072);

    // Model upload and download by ID, including a fresh runner for the
    // failed-job rerun. The run ID and the retained artifact ID stay the same.
    const artifactId = "1234";
    const artifact = join(
      dir,
      `run-${recoveryRunId}`,
      artifactId,
      "changeset-plan.json",
    );
    mkdirSync(dirname(artifact), { recursive: true });
    copyFileSync(plan.file, artifact);
    function download(attempt) {
      const file = join(
        dir,
        `attempt-${attempt}`,
        "changeset-plan",
        "changeset-plan.json",
      );
      mkdirSync(dirname(file), { recursive: true });
      copyFileSync(artifact, file);
      return file;
    }
    const planFile = download(1);

    // Exercise the real guard and upload loop with a large artifact.
    const omitted = plannedIds.at(-1);
    const listing = Object.entries(pending)
      .filter(([id]) => id !== omitted)
      .map(([id, blob]) => treeEntry(`${id}.md`, blob));
    const responses = (entries) => ({
      ...runs([7, "in_progress"]),
      [mainBranch]: [mainBranchResponse(sha)],
      [comparePath(sha, sha)]: [{ body: { status: "identical" } }],
      ...changesetTrees([...listing, ...entries]),
    });
    const unchanged = [treeEntry(`${omitted}.md`, pending[omitted])];
    const verified = runGuard(t, responses(unchanged), null, { planFile, sha });
    assert.equal(verified.status, 0, verified.stdout + verified.stderr);
    assert.match(verified.stdout, /all 1686 planned changesets are unchanged/);
    assert.equal(verified.calls[changesetTree], 1);

    for (const [entry, failure] of [
      [unchanged, null],
      [[treeEntry(`${omitted}.md`, blobNew)], /changed on main after planning/],
      [[], /is no longer on main/],
    ]) {
      const result = runTargets(t, "static-sites", {
        guardResponses: responses(entry),
        env: {
          CHANGESET_PLAN_FILE: planFile,
          SHA: sha,
          SITES: plan.outputs.static_sites,
        },
      });
      const uploads = result.calls.filter((call) =>
        call.startsWith("pnpm exec wrangler "),
      );
      if (failure) {
        assert.equal(result.status, 1, result.stdout + result.stderr);
        assert.match(result.stdout, failure);
        assert.deepEqual(uploads, []);
      } else {
        assert.equal(result.status, 0, result.stdout + result.stderr);
        assert.match(
          result.stdout,
          /all 1686 planned changesets are unchanged/,
        );
        assert.match(result.calls[0], /^guard /);
        assert.equal(uploads.length, 1);
      }
    }

    const releaseResult = runRelease(work, sha, plan.releases, {
      CHANGESET_PLAN_FILE: planFile,
      GITHUB_RUN_ID: recoveryRunId,
    });
    assert.equal(
      releaseResult.status,
      0,
      releaseResult.stdout + releaseResult.stderr,
    );
    assert.equal(
      remoteGit(remote, "rev-parse", "@apps/docs@0.0.1^{commit}^"),
      sha,
    );
    assert.equal(
      remoteGit(remote, "rev-parse", "main:.changeset/ignored.md"),
      ignored,
    );
    assert.deepEqual(Object.keys(changesetBlobs(remote, "main")), ["ignored"]);

    git(work, "reset", "--quiet", "--hard", sha);
    git(work, "tag", "--delete", "@apps/docs@0.0.1");
    const rerunFile = download(2);
    assert.deepEqual(readFileSync(rerunFile), readFileSync(planFile));
    const recovered = runRecovery(t, {
      remote,
      work,
      sha,
      file: rerunFile,
      releases: plan.releases,
    });
    assert.equal(
      recovered.recovered,
      "recovered=true",
      recovered.stdout + recovered.stderr,
    );
    assert.match(recovered.stdout, /No newer run/);
    assert.ok(recovered.refsUnchanged);
  },
);

test("targets deploy site outputs from SITES_ROOT", { skip }, (t) => {
  const root = scratch(t);
  for (const site of ["docs", "site"]) {
    mkdirSync(join(root, "apps", site, "dist"), { recursive: true });
  }
  const result = runTargets(t, "static-sites", { env: { SITES_ROOT: root } });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const uploads = result.calls.filter((call) =>
    call.startsWith("pnpm exec wrangler"),
  );
  assert.equal(uploads.length, 2);
  assert.ok(
    uploads[0].includes(`pages deploy ${root}/apps/docs/dist `),
    uploads[0],
  );
});

test("targets write the job summary to a fixture-local file", { skip }, (t) => {
  const sites = runTargets(t, "static-sites");
  assert.equal(sites.status, 0, sites.stdout + sites.stderr);
  assert.equal(
    sites.summary,
    [
      "## Static sites",
      "- docs@1.0.0: Cloudflare Pages project `docs`, deployment `pages-docs`",
      "- site@1.0.0: Cloudflare Pages project `site`, deployment `pages-site`",
      "",
    ].join("\n"),
  );
});

test("targets build sites without uploading them", { skip }, (t) => {
  // The plan order (site, docs) differs from the alphabetical order, so the
  // exact call list also proves that the build follows the plan.
  const result = runTargets(t, "build-static-sites", {
    env: { SITES: nonalphabeticalSites },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(result.calls, [
    "pnpm exec turbo run build --filter=@apps/site",
    "pnpm exec turbo run build --filter=@apps/docs",
  ]);
});

test(
  "targets accept a site output of regular files and directories",
  { skip },
  (t) => {
    const result = runTargets(t, "build-static-sites", {
      env: { SITES: nonalphabeticalSites },
      pnpmBody:
        "mkdir -p apps/site/dist/assets apps/docs/dist/guide; echo x > apps/site/dist/assets/app.js; echo x > apps/docs/dist/guide/index.html",
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(result.calls, [
      "pnpm exec turbo run build --filter=@apps/site",
      "pnpm exec turbo run build --filter=@apps/docs",
    ]);
  },
);

test(
  "targets reject a site output with a symlink or special file before the next build",
  { skip },
  (t) => {
    const entries = [
      ["a nested symlink", "ln -s /etc/hostname apps/site/dist/assets/link"],
      ["a FIFO", "mkfifo apps/site/dist/assets/pipe"],
    ];
    for (const [label, create] of entries) {
      const entry = label === "a FIFO" ? "pipe" : "link";
      const result = runTargets(t, "build-static-sites", {
        env: { SITES: nonalphabeticalSites },
        pnpmBody: `mkdir -p apps/site/dist/assets; echo x > apps/site/dist/assets/app.js; ${create}`,
      });
      assert.equal(result.status, 1, label);
      assert.match(
        result.stdout + result.stderr,
        new RegExp(
          `::error::The build output of @apps/site contains entries that are not regular files or directories: .*apps/site/dist/assets/${entry}`,
        ),
        label,
      );
      // The later site does not build.
      assert.deepEqual(
        result.calls,
        ["pnpm exec turbo run build --filter=@apps/site"],
        label,
      );
    }
  },
);

// Sites whose `deploy.buildEnv` maps build variables to repository variables.
const sitesWithBuildEnv = JSON.stringify([
  {
    name: "docs",
    version: "1.0.0",
    project: "docs",
    output: "apps/docs/dist",
    buildEnv: {
      PUBLIC_LOGTO_ENDPOINT: "LOGTO_ENDPOINT",
      PUBLIC_LOGTO_APP_ID: "DOCS_LOGTO_APP_ID",
    },
  },
  {
    name: "site",
    version: "1.0.0",
    project: "site",
    output: "apps/site/dist",
    buildEnv: {
      PUBLIC_LOGTO_ENDPOINT: "LOGTO_ENDPOINT",
      PUBLIC_LOGTO_APP_ID: "SITE_LOGTO_APP_ID",
    },
  },
]);

// Records the build variables that each `pnpm` call received.
const pnpmEnvBody =
  'printf "%s|%s|%s\\n" "${PUBLIC_LOGTO_ENDPOINT-unset}" "${PUBLIC_LOGTO_APP_ID-unset}" "${PUBLIC_OTHER-unset}" >> "$STUB_DIR/env.log"';

test("targets build each site with its mapped variables", { skip }, (t) => {
  const result = runTargets(t, "build-static-sites", {
    env: {
      SITES: sitesWithBuildEnv,
      PUBLIC_OTHER: "from runner",
      BUILD_VARIABLES: JSON.stringify({
        // GitHub variable names are case-insensitive.
        logto_endpoint: "https://auth.example.com",
        DOCS_LOGTO_APP_ID: "docs app\nwith a line feed",
        SITE_LOGTO_APP_ID: "site-app",
        UNUSED: "x",
      }),
    },
    pnpmBody: pnpmEnvBody,
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(result.calls, [
    "pnpm exec turbo run build --filter=docs",
    "pnpm exec turbo run build --filter=site",
  ]);
  assert.equal(
    readFileSync(join(result.dir, "env.log"), "utf8"),
    "https://auth.example.com|docs app\nwith a line feed|from runner\n" +
      "https://auth.example.com|site-app|from runner\n",
  );
  // Names only: the log does not repeat the values.
  assert.match(
    result.stdout,
    /Build variables: PUBLIC_LOGTO_ENDPOINT,PUBLIC_LOGTO_APP_ID/,
  );
  assert.doesNotMatch(result.stdout, /site-app/);
  assert.deepEqual(
    readdirSync(result.dir).filter((f) => f.startsWith("build-env-")),
    [],
  );
});

test(
  "targets fail before a site build when a mapped variable is missing",
  { skip },
  (t) => {
    for (const variables of [
      undefined,
      "",
      JSON.stringify({ LOGTO_ENDPOINT: "https://auth.example.com" }),
      JSON.stringify({
        LOGTO_ENDPOINT: "https://auth.example.com",
        DOCS_LOGTO_APP_ID: "",
      }),
      // Blank values: the consoles trim them, so they count as unset.
      ...[" ", "\t", " \t ", "\r\n", "\u00a0", "\ufeff", "\u3000"].map(
        (blank) =>
          JSON.stringify({
            LOGTO_ENDPOINT: "https://auth.example.com",
            DOCS_LOGTO_APP_ID: blank,
          }),
      ),
      JSON.stringify({
        LOGTO_ENDPOINT: "https://auth.example.com",
        DOCS_LOGTO_APP_ID: "a\u0000b",
      }),
    ]) {
      const result = runTargets(t, "build-static-sites", {
        env: {
          SITES: sitesWithBuildEnv,
          ...(variables === undefined ? {} : { BUILD_VARIABLES: variables }),
        },
        pnpmBody: pnpmEnvBody,
      });
      assert.equal(result.status, 1, variables);
      assert.match(
        result.stderr,
        /::error::The build of docs needs repository variables that are not set, are blank or contain NUL: .*PUBLIC_LOGTO_APP_ID \(repository variable DOCS_LOGTO_APP_ID\)/,
        variables,
      );
      assert.deepEqual(result.calls, [""], variables);
    }
  },
);

test(
  "targets reject BUILD_VARIABLES that is not an object of strings",
  { skip },
  (t) => {
    // `{} {}` and `false {}` are several JSON values: a check that looks only
    // at the last value would accept them.
    for (const variables of [
      "[]",
      "not json",
      '{"A":1}',
      "{} {}",
      "false {}",
    ]) {
      const result = runTargets(t, "build-static-sites", {
        env: { BUILD_VARIABLES: variables },
      });
      assert.equal(result.status, 1, variables);
      assert.match(result.stderr, /BUILD_VARIABLES is not a JSON object/);
      assert.deepEqual(result.calls, [""], variables);
    }
  },
);

test(
  "targets fail when a site build or its output is missing",
  { skip },
  (t) => {
    const dir = scratch(t);
    // `static-sites` without a prior build: the outputs do not exist.
    const result = spawnSync("bash", [targets, "static-sites"], {
      cwd: dir,
      encoding: "utf8",
      env: {
        ...targetsEnv,
        SITES: JSON.stringify([
          {
            name: "docs",
            version: "1.0.0",
            project: "docs",
            output: "apps/docs/dist",
          },
        ]),
        DEPLOY_GUARD: "/bin/false",
        GITHUB_STEP_SUMMARY: join(dir, "summary.md"),
      },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /was not built; run build-static-sites first/);
  },
);

test(
  "targets stop the next site upload when the plan goes stale",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      pnpmBody: '[[ "$2" != wrangler ]] || touch "$STUB_DIR/withdrawn"',
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /The plan is stale/);
    const uploads = result.calls.filter((call) =>
      call.startsWith("pnpm exec wrangler"),
    );
    assert.equal(uploads.length, 1);
    assert.match(uploads[0], /--project-name docs/);
  },
);

test("targets reject an empty or malformed target list", { skip }, (t) => {
  for (const [command, env] of [
    ["static-sites", { SITES: "" }],
    ["static-sites", { SITES: "[]" }],
    ["static-sites", { SITES: "not json" }],
    ["static-sites", { SITES: '[{"name":"docs"}]' }],
    ["build-static-sites", { SITES: '[{"name":"docs","version":"1.0.0"}]' }],
  ]) {
    const result = runTargets(t, command, { env });
    assert.equal(result.status, 1, `${command} ${JSON.stringify(env)}`);
    assert.match(result.stderr, /is not a nonempty list of deployables/);
    assert.deepEqual(result.calls, [""]);
  }
});

// A jq producer that fails after no row or after a partial list must stop the
// run before any build or upload, even though the failing command runs inside
// the loop input and not in the loop itself.
test(
  "targets run no build or upload when the target listing fails",
  { skip },
  (t) => {
    const deployCall = /^(pnpm|guard|provider)\b/;
    for (const command of ["build-static-sites", "static-sites"]) {
      for (const jqRows of [0, 1]) {
        const result = runTargets(t, command, { jqRows });
        const label = `${command} after ${jqRows} rows`;
        assert.equal(result.status, 1, label + result.stdout + result.stderr);
        assert.match(
          result.stderr,
          /::error::jq failed to list the deployables of SITES/,
          label,
        );
        assert.deepEqual(
          result.calls.filter((call) => deployCall.test(call)),
          [],
          label,
        );
      }
    }
  },
);

test(
  "targets run no build or upload when the target listing is truncated",
  { skip },
  (t) => {
    // A producer that exits 0 after a partial list still fails the row count.
    for (const command of ["build-static-sites", "static-sites"]) {
      const result = runTargets(t, command, { jqRows: 1, jqExit: 0 });
      assert.equal(result.status, 1, command + result.stdout + result.stderr);
      assert.match(
        result.stderr,
        /::error::jq listed 1 of 2 deployables of SITES/,
        command,
      );
      assert.deepEqual(
        result.calls.filter((call) => /^(pnpm|guard) /.test(call)),
        [],
        command,
      );
    }
  },
);

test(
  "targets keep the plan order and stop at a failing target when the listing is intact",
  { skip },
  (t) => {
    // Controls: the wrapper emits the full listing and exits 0.
    const built = runTargets(t, "build-static-sites", {
      jqRows: 2,
      jqExit: 0,
    });
    assert.equal(built.status, 0, built.stdout + built.stderr);
    assert.deepEqual(built.calls, [
      "pnpm exec turbo run build --filter=docs",
      "pnpm exec turbo run build --filter=site",
    ]);
    const deployed = runTargets(t, "static-sites", { jqRows: 2, jqExit: 0 });
    assert.equal(deployed.status, 0, deployed.stdout + deployed.stderr);
    assert.deepEqual(
      deployed.calls
        .filter((call) => call.startsWith("pnpm exec wrangler "))
        .map((call) => call.match(/ --project-name (\S+)/)?.[1]),
      ["docs", "site"],
    );
    // A downstream failure of the first target still stops the loop.
    const failedBuild = runTargets(t, "build-static-sites", {
      jqRows: 2,
      jqExit: 0,
      pnpmBody: '[[ "$*" != *--filter=docs* ]] || exit 1',
    });
    assert.equal(failedBuild.status, 1);
    assert.deepEqual(failedBuild.calls, [
      "pnpm exec turbo run build --filter=docs",
    ]);
    const failedDeploy = runTargets(t, "static-sites", {
      jqRows: 2,
      jqExit: 0,
      pnpmBody: '[[ "$2" != wrangler ]] || exit 1',
    });
    assert.equal(failedDeploy.status, 1);
    assert.equal(
      failedDeploy.calls.filter((call) =>
        call.startsWith("pnpm exec wrangler "),
      ).length,
      1,
    );
  },
);
