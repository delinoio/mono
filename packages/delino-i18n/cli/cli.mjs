#!/usr/bin/env node
// SPDX-License-Identifier: Apache-2.0
import { ChatGPT } from "./chatgpt.mjs";
import {
  generate,
  inspect,
  loadProject,
  parseConcurrency,
} from "./catalog.mjs";
import { translationInstructions } from "./instructions.mjs";

const [command, argument, ...extra] = process.argv
  .slice(2)
  .filter((arg) => arg !== "--");
try {
  if (extra.length) throw new Error("Too many localization command arguments.");
  // Argument-free commands reject stray arguments before any credential or network access.
  if (
    ["check", "logout", "models", "profiles"].includes(command) &&
    argument !== undefined
  )
    throw new Error(`Unexpected argument for ${command}.`);
  if (command === "check") {
    const { issues, obsolete } = await inspect(
      await loadProject(process.cwd()),
    );
    if (issues.length) {
      const hint = obsolete.length
        ? ""
        : "\nRun pnpm i18n:translate and review the changes.";
      throw new Error(`${issues.join("\n")}${hint}`);
    }
    console.log(
      JSON.stringify({ event: "translations_checked", result: "passed" }),
    );
  } else if (
    ["login", "logout", "models", "profiles", "translate"].includes(command)
  ) {
    let project;
    let concurrency;
    let upToDate = false;
    if (command === "translate") {
      concurrency = parseConcurrency(
        process.env.DELINO_TRANSLATION_CONCURRENCY,
      );
      project = await loadProject(process.cwd());
      // An empty string is an explicit but unknown language, not an omitted target.
      if (
        argument !== undefined &&
        !project.locales.some(
          ({ lang }) => lang === argument && lang !== project.sourceLang,
        )
      )
        throw new Error("Unknown target language.");
      const { obsolete, pending } = await inspect(project, argument);
      if (obsolete.length) throw new Error(obsolete.join("\n"));
      upToDate = !pending.some(
        (item) => argument === undefined || item.locale.lang === argument,
      );
      // Do not force the exit here: it discards a status line that is still
      // queued on a full stdout pipe.
      if (upToDate)
        console.log(
          JSON.stringify({
            event: "translations_up_to_date",
            result: "passed",
            language: argument,
            units: 0,
          }),
        );
    }
    // Load auth only for commands that need it. Builds and checks never read credentials.
    const action = async (client) => {
      if (command === "login") return client.login(argument);
      if (command === "logout") return client.logout();
      if (command === "profiles") {
        for (const [id, profile] of Object.entries(client.state.profiles))
          console.log(
            `${id === client.state.active ? "*" : " "} ${id} ${profile.email ?? "registration pending"}`,
          );
        return;
      }
      if (command === "models") {
        for (const model of await client.models())
          console.log(`${model.slug}\t${model.display_name ?? model.slug}`);
        return;
      }
      const profileId = await client.run(({ state }) => state.active ?? null, {
        wait: true,
      });
      const models = await client.models(profileId);
      const model = process.env.DELINO_TRANSLATION_MODEL ?? models[0].slug;
      if (!models.some((entry) => entry.slug === model))
        throw new Error(
          "DELINO_TRANSLATION_MODEL is not available to this ChatGPT account. Run i18n:models.",
        );
      console.log(
        `Using ChatGPT plan (${model}). Manage usage: https://chatgpt.com/settings/usage`,
      );
      await generate(
        project,
        async (locale, input) => {
          const text = await client.translate(
            model,
            JSON.stringify(input),
            translationInstructions(project, locale),
            profileId,
          );
          try {
            return JSON.parse(text);
          } catch {
            throw new Error(
              "ChatGPT returned invalid translation JSON. No changes from this batch were saved.",
            );
          }
        },
        argument,
        concurrency,
      );
    };
    if (!upToDate) {
      const client = new ChatGPT();
      if (command === "translate") await action(client);
      else await client.run(action);
    }
  } else {
    throw new Error(
      "Expected localization command: check, translate [language], login [profile|--new], profiles, models, logout.",
    );
  }
} catch (error) {
  console.error(
    JSON.stringify({ event: "localization_failed", message: error.message }),
  );
  process.exitCode = 1;
}
