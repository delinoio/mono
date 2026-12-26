// SPDX-License-Identifier: Apache-2.0
import { expect, rs, test } from "@rstest/core";
import { escapeInAppBrowser, externalBrowserUrl } from "./in-app-browser.ts";

const address =
  "https://example.org:8443/ko/guide?tab=a%20b&next=%2F#!%2Froute";
const url = new URL(address);

test("KakaoTalk receives the entire address as a single parameter", () => {
  const target = externalBrowserUrl(url, "iPhone KAKAOTALK 25.1.0");
  expect(target).toBe(
    "kakaotalk://web/openExternal?url=" + encodeURIComponent(address),
  );
});

test("LINE adds a single marker before the fragment and stops on a reload", () => {
  const agent = "Android Line/15.0";
  const target = externalBrowserUrl(url, agent);
  expect(target).toBe(address.replace("#", "&openExternalBrowser=1#"));
  expect(externalBrowserUrl(new URL(target!), agent)).toBeUndefined();
  expect(externalBrowserUrl(new URL("https://example.org/"), agent)).toBe(
    "https://example.org/?openExternalBrowser=1",
  );
});

test("other recognized apps preserve Android hash routes and iOS deep links", () => {
  for (const app of [
    "NAVER(inapp; search)",
    "Instagram 300",
    "[FB_IAB/FB4A;FBAV/1.0]",
    "TikTok",
  ]) {
    expect(
      externalBrowserUrl(
        new URL("http://example.org/#!/requests"),
        "Android " + app,
      ),
    ).toBe(
      "intent://example.org/#!/requests#Intent;scheme=http;package=com.android.chrome;end",
    );
    expect(externalBrowserUrl(url, "iPad " + app)).toBe("x-safari-" + address);
  }
});

test("leaves ordinary browsers, desktop clients and unknown webviews alone", () => {
  for (const agent of [
    "Android Chrome/135 Mobile Safari",
    "iPhone Version/18 Mobile Safari",
    "Android; wv",
    "Windows KAKAOTALK",
    "iPhone Offline/1.0",
  ]) {
    expect(externalBrowserUrl(url, agent)).toBeUndefined();
  }
});

test("skips private entries, intent directives and non-web destinations", () => {
  for (const path of [
    "/callback",
    "/%63allback/",
    "/github//%73etup",
    "/malformed-%",
    "/callback/?code=a&state=b",
    "/github/setup?installation_id=1",
    "/invitations/accept",
    "/billing/invitations/accept",
    "/#secret=value",
    "/#access_token=value",
    "/?%74oken=value",
    "/?code=value",
  ]) {
    expect(
      externalBrowserUrl(new URL(path, url), "Android KAKAOTALK"),
    ).toBeUndefined();
  }
  for (const href of [
    "https://example.org/#Intent;scheme=other;end",
    "https://user@example.org/",
    "file:///index.html",
    "tauri://localhost/",
  ]) {
    expect(
      externalBrowserUrl(new URL(href), "Android Instagram"),
    ).toBeUndefined();
  }
});

test("a blocked launch offers one retry link and defers sign-in until dismissal", async () => {
  using state = rs
    .spyOn(document, "readyState", "get")
    .mockReturnValue("interactive");
  using agent = rs
    .spyOn(navigator, "userAgent", "get")
    .mockReturnValue("Android Instagram");
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {
      throw new Error("Blocked by host");
    });
  const language = {
    lang: "en",
    messages: {
      "browser.open": "Open in browser",
      "browser.continue": "Continue here",
      "browser.help": "Use the app menu.",
    },
  };
  const start = rs.fn();
  const ready = escapeInAppBrowser(language).then(start);
  await escapeInAppBrowser(language);
  expect(agent).toHaveBeenCalled();
  expect(state).toHaveBeenCalled();
  expect(replace).not.toHaveBeenCalled();
  window.dispatchEvent(new Event("load"));
  window.dispatchEvent(new Event("load"));
  expect(replace).toHaveBeenCalledTimes(1);
  expect(start).not.toHaveBeenCalled();
  const dialog = document.querySelector("dialog")!;
  expect(dialog.open).toBe(true);
  expect(dialog.querySelector("a")?.href).toBe(replace.mock.calls[0][0]);
  dialog.querySelector("button")!.click();
  await ready;
  expect(start).toHaveBeenCalledTimes(1);
  expect(dialog.isConnected).toBe(false);
});
