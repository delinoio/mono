// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { isWorkspaceCli } from "../../../../scripts/ci/workspace-node.mjs";

function botAuth(args) {
  const result = spawnSync("gh-bot-auth", args, {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  });
  if (result.status !== 0)
    throw new Error("Cannot verify gh-bot-auth " + args[0]);
  return result.stdout.trim();
}

// Do not include raw tool output in diagnostics.
function parse(read, what) {
  try {
    return JSON.parse(read());
  } catch {
    throw new Error("Cannot read " + what);
  }
}

export function verify(
  args,
  auth = botAuth,
  readPr = () => readFileSync(0, "utf8"),
) {
  const [repo, login, url, headSha] = args;
  if (
    ![2, 4].includes(args.length) ||
    !/^[\w.-]+\/[\w.-]+$/.test(repo) ||
    !/^[\w-]+\[bot\]$/.test(login)
  )
    throw new Error("Expected OWNER/REPO BOT_LOGIN [PR_URL HEAD_SHA]");
  const status = parse(() => auth(["status", "--json"]), "bot status");
  const owner = repo.split("/")[0].toLowerCase();
  if (
    status?.active !== true ||
    status.login !== login ||
    status.repo?.toLowerCase() !== repo.toLowerCase() ||
    status.shims?.gh?.shim !== true ||
    status.shims?.git?.shim !== true ||
    !status.installations?.some((name) => name.toLowerCase() === owner) ||
    auth(["whoami"]) !== login
  )
    throw new Error(
      "Bot identity, repository installation or shims do not match",
    );
  if (args.length === 2) return { repo, login };
  const pr = parse(readPr, "PR metadata");
  const prefix = "https://github.com/" + repo.toLowerCase() + "/pull/";
  if (
    !url.toLowerCase().startsWith(prefix) ||
    !/^[1-9]\d*$/.test(url.slice(prefix.length)) ||
    pr?.url?.toLowerCase() !== url.toLowerCase() ||
    pr.repository?.toLowerCase() !== repo.toLowerCase() ||
    !/^[a-f0-9]{40}$/.test(headSha) ||
    pr.headSha !== headSha
  )
    throw new Error("PR does not match the expected repository, URL or head");
  if (pr.author !== login)
    throw new Error("PR author does not match the authorized bot");
  return { repo, login, url, headSha };
}

if (isWorkspaceCli(import.meta)) {
  try {
    if (process.env.GH_BOT_AUTH === "0") throw new Error("Bot shims disabled");
    console.log(JSON.stringify(verify(process.argv.slice(2))));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
