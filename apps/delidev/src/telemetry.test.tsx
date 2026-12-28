// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import source from "../i18n/messages/en.json";
import { I18nProvider } from "./i18n.ts";
import { CommandError, setBackend } from "./ipc.ts";
import { parseStack, reportError } from "./telemetry.ts";
import { FakeBackend } from "./testing/fake-backend.ts";
import { renderApp } from "./testing/render.tsx";
import { ErrorBoundary } from "./ui/error-boundary.tsx";

describe("the first start", () => {
  test("asks before the app opens, with both choices cleared", async () => {
    const backend = new FakeBackend()
      .on("telemetry_read", () => ({
        answered: false,
        analytics: false,
        errorReports: false,
      }))
      .on("telemetry_update", ({ changes }) => ({
        answered: true,
        ...(changes as object),
      }));
    renderApp(backend);
    const boxes = await screen.findAllByRole("checkbox");
    expect(boxes.map((box) => box.getAttribute("aria-checked"))).toEqual([
      "false",
      "false",
    ]);
    expect(backend.argsOf("sand_status")).toEqual([]);
    expect(backend.argsOf("telemetry_record")).toEqual([]);

    fireEvent.click(screen.getByRole("checkbox", { name: "Error reports" }));
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(
      await screen.findByRole("heading", { name: "Sessions" }),
    ).toBeTruthy();
    expect(backend.argsOf("telemetry_update")).toEqual([
      { changes: { analytics: false, errorReports: true } },
    ]);
    expect(backend.argsOf("telemetry_record")).toEqual([
      { event: { name: "app-started" } },
    ]);
  });

  test("does not block the app when the answer cannot be stored", async () => {
    const backend = new FakeBackend()
      .on("telemetry_read", () => ({
        answered: false,
        analytics: false,
        errorReports: false,
      }))
      .on("telemetry_update", () => {
        throw { code: "storage-failed" };
      });
    renderApp(backend);
    fireEvent.click(await screen.findByRole("button", { name: "Continue" }));
    expect(
      await screen.findByRole("heading", { name: "Sessions" }),
    ).toBeTruthy();
    expect(
      await screen.findByText(/cannot read or write its files/),
    ).toBeTruthy();
    // Nothing asks again before the next start.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(screen.queryByRole("button", { name: "Continue" })).toBeNull();
  });

  test("does not block the app when the choices cannot be read", async () => {
    renderApp(
      new FakeBackend().on("telemetry_read", () => {
        throw { code: "internal" };
      }),
    );
    expect(
      await screen.findByRole("heading", { name: "Sessions" }),
    ).toBeTruthy();
  });
});

test("the settings change one choice at a time", async () => {
  const backend = new FakeBackend()
    .on("telemetry_read", () => ({
      answered: true,
      analytics: true,
      errorReports: true,
    }))
    .on("telemetry_update", ({ changes }) => ({
      answered: true,
      ...(changes as object),
    }));
  renderApp(backend, "#/settings");
  fireEvent.click(
    await screen.findByRole("switch", { name: "Product analytics" }),
  );
  await waitFor(() =>
    expect(backend.argsOf("telemetry_update")).toEqual([
      { changes: { analytics: false } },
    ]),
  );
});

test("a choice that is not stored shows what the app really does", async () => {
  let analytics = true;
  const backend = new FakeBackend()
    .on("telemetry_read", () => ({
      answered: true,
      analytics,
      errorReports: true,
    }))
    .on("telemetry_update", () => {
      analytics = false;
      throw { code: "storage-failed" };
    });
  renderApp(backend, "#/settings");
  const toggle = await screen.findByRole("switch", {
    name: "Product analytics",
  });
  fireEvent.click(toggle);
  await waitFor(() =>
    expect(toggle.getAttribute("aria-checked")).toBe("false"),
  );
  expect(screen.getByText(/cannot read or write its files/)).toBeTruthy();
});

describe("an error report", () => {
  test("reads the frames of Chromium and WebKit", () => {
    const frame = (name: string | null) => ({
      file: "index.1a2b.js",
      function: name,
      line: 1,
      column: 20,
    });
    expect(
      parseStack(
        [
          "TypeError: cannot read https://api.test/a.js:1:2 of token",
          "    at submit (http://tauri.localhost/static/js/index.1a2b.js?x=y:1:20)",
          "    at async Object.run (http://tauri.localhost/index.1a2b.js:1:20)",
          "    at http://tauri.localhost/static/js/index.1a2b.js:1:20",
          "    at new Promise (<anonymous>)",
        ].join("\n"),
        "cannot read https://api.test/a.js:1:2 of token",
      ),
    ).toEqual([frame("submit"), frame("Object.run"), frame(null)]);
    expect(
      parseStack(
        "submit@tauri://localhost/index.1a2b.js:1:20\ntauri://localhost/index.1a2b.js:1:20",
        "index.1a2b.js",
      ),
    ).toEqual([frame("submit"), frame(null)]);
  });

  test("excludes Chromium message lines that look like frames", () => {
    const message = [
      "synthetic message",
      "    at sample (https://example.test/message-a.js:3:4)",
      "sample@https://example.test/message-b.js:5:6",
      "message-c.js:7:8",
    ].join("\n");
    const error = new Error(message);
    error.stack = [
      `Error: ${message}`,
      "    at submit (https://example.test/app.js:1:20)",
    ].join("\n");
    error.name = "CustomError";

    const backend = new FakeBackend();
    setBackend(backend);
    reportError(error);
    expect(backend.argsOf("telemetry_report")).toEqual([
      {
        error: {
          name: "CustomError",
          frames: [{ file: "app.js", function: "submit", line: 1, column: 20 }],
        },
      },
    ]);
  });

  test("drops frames when the Chromium message does not match its header", () => {
    const stack = [
      "Error: previous message",
      "    at submit (https://example.test/app.js:1:20)",
    ].join("\n");
    expect(parseStack(stack, "message")).toEqual([]);
    expect(parseStack(stack, "")).toEqual([]);
    expect(
      parseStack(
        "Error: synthetic message\nsample@https://example.test/message.js:1:2",
        "synthetic message\nsample@https://example.test/message.js:1:2",
      ),
    ).toEqual([]);
  });

  test("reads Chromium frames with an empty message", () => {
    expect(
      parseStack(
        "TypeError\n    at read (https://example.test/app.js:1:20)",
        "",
      ),
    ).toEqual([{ file: "app.js", function: "read", line: 1, column: 20 }]);
  });

  test("contains no message, and a failed command is no defect", async () => {
    const backend = new FakeBackend();
    setBackend(backend);
    reportError(new CommandError({ code: "unreachable" }));
    reportError("text");
    reportError(new TypeError("https://db.test/?token=secret"));
    const reports = backend.argsOf("telemetry_report");
    expect(reports.length).toBe(1);
    expect(JSON.stringify(reports)).not.toContain("secret");
    expect(reports[0]).toMatchObject({ error: { name: "TypeError" } });
  });

  test("follows a screen with a defect, which leaves a way out", () => {
    const backend = new FakeBackend();
    setBackend(backend);
    const Broken = ({ route }: { route: string }) => {
      if (route === "broken") throw new RangeError("private");
      return "It works";
    };
    const at = (route: string) => (
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <ErrorBoundary route={route}>
          <Broken route={route} />
        </ErrorBoundary>
      </I18nProvider>
    );
    const { rerender } = render(at("broken"));
    expect(screen.getByText("DeliDev cannot show this screen.")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Home" })).toBeTruthy();
    expect(backend.argsOf("telemetry_report").length).toBe(1);
    rerender(at("home"));
    expect(screen.getByText("It works")).toBeTruthy();
  });
});
