// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import locales from "../i18n/locales.json" with { type: "json" };

const sidebar = ".rp-doc-layout__sidebar";

describe("guide sections", () => {
  for (const { lang } of locales.locales) {
    test(`limits the low-balance email to automatic top-up off on ${lang}`, async ({
      app,
      screen,
    }) => {
      const prefix = lang === locales.sourceLang ? "" : `/${lang}`;
      await app.open(`${prefix}/guide/accounts-billing/credit`);

      // Each text is the start of the sentence about the email. It names the
      // automatic top-up setting as the condition, in the page language.
      const condition: Record<string, string> = {
        en: "While automatic top-up is off, you get one email",
        de: "Solange die automatische Aufladung deaktiviert ist, erhalten Sie",
        es: "Mientras la recarga automática esté desactivada, usted recibe",
        fr: "Tant que la recharge automatique est désactivée, vous recevez",
        ja: "自動チャージがオフの間は、残高がしきい値を下回るたびに",
        ko: "자동 충전이 꺼져 있는 동안에는 잔액이 기준 금액 아래로",
        "pt-BR":
          "Enquanto a recarga automática estiver desativada, você recebe",
        "zh-Hans": "仅在自动充值关闭时，每次余额降至阈值以下",
      };
      await expect(
        screen.getByText(condition[lang], { exact: false }),
      ).toBeVisible();
    });
  }

  for (const [prefix, conversion, rate] of [
    ["", "1 USD buys 1,000 credits", "90 credits per GiB"],
    ["/ko", "1 USD당 1,000크레딧", "GiB당 90크레딧"],
  ] as const) {
    test(`shows prepaid credit rates on ${prefix || "/"}`, async ({
      app,
      screen,
    }) => {
      await app.open(`${prefix}/guide/accounts-billing/prices`);
      await expect(
        screen.getByText(conversion, { exact: false }),
      ).toBeVisible();
      await expect(screen.getByText(rate, { exact: true })).toBeVisible();
      await expect(
        screen.getByText(
          prefix ? "처음 24시간의 스토리지 요금" : "first 24 hours of storage",
          { exact: false },
        ),
      ).toBeVisible();
    });
  }

  for (const [prefix, history, directPaths] of [
    [
      "",
      "keeps the working files and Git history",
      "cannot download a Git config or hooks path directly",
    ],
    [
      "/ko",
      "작업 파일과 Git 기록을 유지",
      "Git 설정이나 훅 경로를 직접 다운로드할 수는 없습니다",
    ],
  ] as const) {
    test(`explains SandRun download Git metadata on ${prefix || "/"}`, async ({
      app,
      screen,
    }) => {
      await app.open(`${prefix}/guide/sandrun/dev-sessions`);
      await expect(screen.getByText(history, { exact: false })).toBeVisible();
      await expect(
        screen.getByText(directPaths, { exact: false }),
      ).toBeVisible();
    });
  }

  for (const { lang } of locales.locales) {
    test(`shows SandRun CLI settings paths on ${lang}`, async ({
      app,
      screen,
    }) => {
      const prefix = lang === locales.sourceLang ? "" : `/${lang}`;
      await app.open(`${prefix}/guide/sandrun/cli`);

      for (const path of [
        "~/.config/delino/sandrun/config.json",
        "~/Library/Application Support/delino/sandrun/config.json",
        "%AppData%\\delino\\sandrun\\config.json",
        "$DELINO_CONFIG_DIR/sandrun/config.json",
      ]) {
        await expect(screen.getByText(path, { exact: true })).toBeVisible();
      }
    });
  }

  for (const { lang } of locales.locales) {
    test(`quotes the unconfirmed invitation message on ${lang}`, async ({
      app,
      screen,
    }) => {
      const prefix = lang === locales.sourceLang ? "" : `/${lang}`;
      await app.open(`${prefix}/guide/accounts-billing/troubleshooting`);

      await expect(
        screen.getByText(
          "We could not confirm that the invitation to <email address> was sent.",
          { exact: false },
        ),
      ).toBeVisible();
      await expect(
        screen.getByText("Delino Accounts is not available right now.", {
          exact: false,
        }),
      ).toHaveCount(0);
    });
  }

  for (const { prefix, overview, prices } of [
    { prefix: "", overview: "Overview", prices: "Prices and usage" },
    { prefix: "/ko", overview: "개요", prices: "요금 및 사용량" },
  ]) {
    test(`shows only the pages of the open section on ${prefix || "/"}`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width: 1440, height: 900 });
      const link = (page: string) =>
        browser.locator(`${sidebar} a[href="${prefix}/guide/${page}"]`);

      await app.open(`${prefix}/guide/introduction`);
      await expect(link("accounts-billing")).toBeVisible();
      await expect(link("ownsand")).toBeVisible();
      await expect(link("accounts-billing/prices")).toHaveCount(0);

      await link("accounts-billing").click();
      await expect(browser).toHaveURL(`${prefix}/guide/accounts-billing`);
      await expect(link("accounts-billing")).toHaveText(overview);
      await expect(link("ownsand")).toBeVisible();

      await link("accounts-billing/prices").click();
      await expect(browser).toHaveURL(
        `${prefix}/guide/accounts-billing/prices`,
      );
      await expect(link("accounts-billing/prices")).toHaveText(prices);
      await expect(browser.locator(".rp-doc h1")).toContainText(prices);

      await link("sandrun").click();
      await expect(link("sandrun/github-actions")).toBeVisible();
      await expect(link("sandrun/dev-sessions")).toBeVisible();
      await expect(link("sandrun/agent-sessions")).toHaveCount(0);

      for (const [section, child] of [
        ["getting-started", "console"],
        ["sandcrew", "sessions"],
        ["sandflow", "typescript"],
        ["delidev", "installation"],
        ["lino", "memories"],
      ]) {
        const page = `${section}/${child}`;
        await expect(link(page)).toHaveCount(0);
        await link(section).click();
        await expect(link(section)).toHaveText(overview);
        await expect(link("sandrun/dev-sessions")).toHaveCount(0);
        await link(page).click();
        await expect(browser).toHaveURL(`${prefix}/guide/${page}`);
        await expect(browser.locator(".rp-doc h1")).toBeVisible();
      }
    });
  }

  for (const { prefix, pools, agents } of [
    {
      prefix: "",
      pools: "Pools of your own accounts",
      agents: "Operate with an AI agent",
    },
    { prefix: "/ko", pools: "본인 계정 풀", agents: "AI 에이전트로 운영" },
  ]) {
    test(`opens the Gateway pages for own accounts and AI agents on ${prefix || "/"}`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width: 1440, height: 900 });
      const link = (page: string) =>
        browser.locator(`${sidebar} a[href="${prefix}/guide/${page}"]`);

      await app.open(`${prefix}/guide/gateway`);
      await expect(
        browser.locator(
          '.rp-doc a[href="https://github.com/delinoio/mono/tree/main/oss-servers/gateway"]',
        ),
      ).toBeVisible();
      for (const [page, title] of [
        ["gateway/account-pools", pools],
        ["gateway/ai-agents", agents],
      ]) {
        await link(page).click();
        await expect(browser).toHaveURL(`${prefix}/guide/${page}`);
        await expect(link(page)).toHaveText(title);
        await expect(browser.locator(".rp-doc h1")).toContainText(title);
      }
    });
  }

  for (const { prefix, personal, organization } of [
    {
      prefix: "",
      personal:
        "An auth.json sign-in file works only as your own credential, under Your vendor credentials.",
      organization:
        "For OpenAI Codex, the organization can share only an API key.",
    },
    {
      prefix: "/ko",
      personal:
        "auth.json 로그인 파일은 내 공급업체 자격 증명에 개인 자격 증명으로만 사용할 수 있습니다.",
      organization:
        "OpenAI Codex의 경우 조직에서는 API 키만 공유할 수 있습니다.",
    },
  ]) {
    test(`distinguishes personal Codex sign-in files from shared API keys on ${prefix || "/"}`, async ({
      app,
      screen,
    }) => {
      await app.open(`${prefix}/guide/sandcrew/secrets`);
      const guidance = screen.getByText(organization, { exact: false });
      await expect(guidance).toBeVisible();
      await expect(guidance).toHaveText(`${organization} ${personal}`);
    });
  }

  test("shows one home page card for each product section", async ({
    app,
    browser,
  }) => {
    await app.open("/");

    // Rspress keys the cards by title, so the titles must differ.
    const titles = [
      "Delino Gateway",
      "OwnSand",
      "SandRun",
      "SandCrew",
      "SandFlow",
      "DeliDev",
      "Lino",
      "BYOA",
      "Accounts and billing",
    ];
    await expect(browser.locator(".rp-home-feature__title")).toHaveCount(
      titles.length,
    );
    for (const [index, title] of titles.entries()) {
      await expect(
        browser.locator(".rp-home-feature__title").nth(index),
      ).toHaveText(title);
    }
  });
});
