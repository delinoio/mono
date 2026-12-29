// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { verify } from "./verify-bot.mjs";

const repo = "org/project";
const login = "worker[bot]";
const url = "https://github.com/org/project/pull/21";
const headSha = "a".repeat(40);
const pr = { url, headSha, author: login, repository: repo };
const account = {
  active: true,
  repo,
  login,
  installations: ["Org"],
  shims: { git: { shim: true }, gh: { shim: true } },
};
const auth =
  (changes = {}, who = login) =>
  (args) =>
    args[0] === "status" ? JSON.stringify({ ...account, ...changes }) : who;

test("check actual thread identity, installation and shims before publication", () => {
  assert.deepEqual(verify([repo, login], auth()), { repo, login });
  for (const change of [
    { active: false },
    { shims: {} },
    { repo: "other/project" },
    { login: "other[bot]" },
    { installations: ["other"] },
  ]) {
    assert.throws(() => verify([repo, login], auth(change)));
  }
  assert.throws(() => verify([repo, login], auth({}, "human")), /identity/);
  assert.throws(() =>
    verify([repo, "human"], auth({ login: "human" }, "human")),
  );
});

test("require the linked PR to match author, repository, URL and pushed head", () => {
  const args = [repo, login, url, headSha];
  const check = (changes) =>
    verify(args, auth(), () => JSON.stringify({ ...pr, ...changes }));
  assert.deepEqual(check({}), { repo, login, url, headSha });
  for (const change of [
    { author: null },
    { author: "human" },
    { author: "other[bot]" },
    { url: url + "2" },
    { repository: "fork/project" },
    { headSha: "b".repeat(40) },
  ])
    assert.throws(() => check(change));
  assert.throws(() => verify([repo, login, url], auth()));
  assert.throws(() => verify(args, auth(), () => "not JSON"), /read PR/);
});
