// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { PlatformCommandTabs } from "./platform-command-tabs.tsx";
import { toast } from "./toast.tsx";

afterEach(cleanup);

const install = "check file &&\n  install file";
const props = {
  label: "Platform",
  copyLabel: "Copy",
  copiedMessage: "Copied",
  copyFailedMessage: "Select the command to copy it.",
  platforms: [
    { name: "Linux", commands: [install, "start"] },
    { name: "Windows", description: "In PowerShell", commands: ["start.exe"] },
  ],
};

test("selects the first platform and moves focus and content with the arrow keys", async () => {
  render(<PlatformCommandTabs {...props} />);
  const linux = screen.getByRole("tab", { name: "Linux", selected: true });
  expect(linux.getAttribute("aria-controls")).toBe(
    screen.getByRole("tabpanel").id,
  );
  await act(async () => {
    linux.focus();
    fireEvent.keyDown(linux, { key: "ArrowRight" });
  });
  expect(document.activeElement).toBe(
    screen.getByRole("tab", { name: "Windows", selected: true }),
  );
  expect(screen.getByText("In PowerShell")).toBeTruthy();
  expect(screen.getByText("start.exe")).toBeTruthy();
  expect(screen.queryByText("start")).toBeNull();
});

test("copies the original multiline text and leaves the command selectable on failure", async () => {
  using write = rs
    .spyOn(navigator.clipboard, "writeText")
    .mockResolvedValueOnce(undefined)
    .mockRejectedValueOnce(new Error("denied"));
  using success = rs.spyOn(toast, "success").mockReturnValue("success");
  using error = rs.spyOn(toast, "error").mockReturnValue("error");
  render(<PlatformCommandTabs {...props} />);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Copy check file &&" }));
  });
  expect(write).toHaveBeenCalledWith(install);
  expect(success).toHaveBeenCalledWith(props.copiedMessage);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Copy start" }));
  });
  expect(write).toHaveBeenLastCalledWith("start");
  expect(error).toHaveBeenCalledWith(props.copyFailedMessage);
  expect(screen.getByText("start")).toBeTruthy();
});
