// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";
import registry from "../i18n/locales.json";
import { useI18n } from "./i18n.ts";

export interface PaddleJS {
  Environment: { set(environment: "sandbox"): void };
  Initialize(options: {
    token: string;
    checkout: { settings: { locale: string } };
    eventCallback(event: { name: string }): void;
  }): void;
}

function loadPaddle(): Promise<PaddleJS> {
  return new Promise((resolve, reject) => {
    const script = document.createElement("script");
    script.src = "https://cdn.paddle.com/paddle/v2/paddle.js";
    script.referrerPolicy = "no-referrer";
    script.onload = () => {
      const paddle = (window as Window & { Paddle?: PaddleJS }).Paddle;
      if (paddle) resolve(paddle);
      else reject(new Error("Paddle.js unavailable"));
    };
    script.onerror = () => reject(new Error("Paddle.js failed to load"));
    document.head.append(script);
  });
}

export function billingReturnPath(params: URLSearchParams): string {
  const account = params.get("account");
  return account && /^[a-f\d]{8}(?:-[a-f\d]{4}){3}-[a-f\d]{12}$/i.test(account)
    ? `/billing/${account}`
    : "/billing";
}

// Paddle.js opens the transaction from _ptxn automatically. Do not also
// call Checkout.open or trust a checkout event as proof of payment.
export function startCheckout(
  token: string | undefined,
  lang: string,
  params: URLSearchParams,
  failed: () => void,
  leave: (path: string) => void,
  load = loadPaddle,
): () => void {
  let stopped = false;
  const stop = () => {
    stopped = true;
    clearTimeout(timer);
  };
  const fail = () => {
    if (stopped) return;
    stop();
    failed();
  };
  const timer = setTimeout(fail, 30_000);
  const locale = params.get("locale");
  const transaction = params.getAll("_ptxn");
  // Defer script injection until after StrictMode's first effect cleanup.
  void Promise.resolve()
    .then(async () => {
      if (stopped) return;
      if (
        !token ||
        transaction.length !== 1 ||
        !/^txn_[a-z0-9]{26}$/.test(transaction[0] ?? "")
      ) {
        fail();
        return;
      }
      const paddle = await load();
      if (stopped) return;
      if (token.startsWith("test_")) paddle.Environment.set("sandbox");
      paddle.Initialize({
        token,
        checkout: {
          settings: {
            locale:
              registry.locales.find((item) => item.lang === locale)?.lang ??
              lang,
          },
        },
        eventCallback({ name }) {
          if (stopped) return;
          switch (name) {
            case "checkout.loaded":
              clearTimeout(timer);
              break;
            case "checkout.error":
              fail();
              break;
            case "checkout.completed":
            case "checkout.closed":
              stop();
              leave(billingReturnPath(params));
              break;
          }
        },
      });
    })
    .catch(fail);
  return stop;
}

export function PaddleCheckout({ token }: { token: string | undefined }) {
  const { lang, t } = useI18n();
  const [failed, setFailed] = useState(false);
  useEffect(
    () =>
      startCheckout(
        token,
        lang,
        new URLSearchParams(window.location.search),
        () => setFailed(true),
        (path) => window.location.replace(path),
      ),
    [token, lang],
  );
  return (
    <main className="mx-auto flex min-h-screen max-w-md flex-col items-center justify-center gap-4 p-6">
      {failed ? (
        <>
          <p role="alert">{t("errors.generic")}</p>
          <button type="button" onClick={() => window.location.reload()}>
            {t("common.tryAgain")}
          </button>
          <a href="/billing">{t("common.goToBillingAccounts")}</a>
        </>
      ) : (
        <p role="status">{t("common.loading")}</p>
      )}
    </main>
  );
}
