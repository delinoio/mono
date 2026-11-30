// SPDX-License-Identifier: Apache-2.0
import { expect, rs, test } from "@rstest/core";
import { act, render, screen } from "@testing-library/react";
import { toast, ToastRegion } from "delino-ui/toast";

test("text queries ignore descendants of the live region", () => {
  render(
    <>
      <p>Field error</p>
      <div data-ui-sdk-announcer="" role="status">
        <span>Field error</span>
      </div>
    </>,
  );

  expect(screen.getByText("Field error").tagName).toBe("P");
  expect(screen.getByRole("status").textContent).toBe("Field error");
});

test("teardown clears a toast with a pending announcement", ({
  onTestFinished,
}) => {
  const message = "Previous test toast";
  render(<ToastRegion />);
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  const announcer = () => document.querySelector('[data-ui-sdk-announcer=""]');
  let region: Element | null = null;

  onTestFinished(() => {
    try {
      expect(toast.toasts()).toEqual([]);
      expect(region?.isConnected).toBe(false);
      rs.advanceTimersByTime(100);
      expect(region?.textContent).toBe(message);
      expect(announcer()).toBeNull();
      expect(screen.queryByText(message)).toBeNull();
    } finally {
      rs.useRealTimers();
    }
  });

  act(() => {
    toast(message, { duration: Infinity });
    rs.advanceTimersByTime(100);
  });
  region = announcer();
  expect(region?.textContent).toBe("");
  expect(screen.getByText(message)).toBeTruthy();
});
