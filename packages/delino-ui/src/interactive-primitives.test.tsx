// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { useState } from "react";
import { CopyButton, CopyValue, CopyValueVariant } from "./copy-value.tsx";
import {
  Dialog,
  DialogContent,
  type DialogOpening,
  DialogTitle,
  useDialogOpening,
} from "./dialog.tsx";
import { LanguageSelect } from "./language-select.tsx";
import { SecretDialog } from "./secret-dialog.tsx";
import { toast, ToastRegion } from "./toast.tsx";

const originalClipboard = Object.getOwnPropertyDescriptor(
  navigator,
  "clipboard",
);

function setClipboard(writeText: (text: string) => Promise<void>) {
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
}

afterEach(() => {
  cleanup();
  if (originalClipboard) {
    Object.defineProperty(navigator, "clipboard", originalClipboard);
  } else {
    Reflect.deleteProperty(navigator, "clipboard");
  }
});

describe("Interactive shared primitives", () => {
  test("CopyButton and CopyValue copy text, show feedback, and handle failure", async () => {
    const writes: string[] = [];
    setClipboard(async (text) => {
      writes.push(text);
    });
    const onCopied = rs.fn();

    render(
      <>
        <ToastRegion />
        <CopyValue
          label="Webhook URL"
          value="https://example.com/hook"
          copyLabel="Copy"
          copiedLabel="Copied"
          copiedMessage="Copied to clipboard"
          copyFailedMessage="Copy failed"
          onCopied={onCopied}
          variant={CopyValueVariant.Block}
        />
      </>,
    );

    const button = screen.getByRole("button", { name: "Copy Webhook URL" });
    fireEvent.click(button);

    await waitFor(() => {
      expect(writes).toEqual(["https://example.com/hook"]);
      expect(onCopied).toHaveBeenCalledTimes(1);
      expect(button.textContent).toBe("Copied");
    });

    setClipboard(async () => {
      throw new Error("denied");
    });
    const onError = rs.fn();
    render(
      <CopyButton
        value="secret"
        label="Copy secret"
        copyFailedMessage="Could not copy"
        onCopyError={onError}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy secret" }));
    await waitFor(() => {
      expect(onError).toHaveBeenCalledTimes(1);
    });
  });

  test("SecretDialog reveals a secret, copies it, and calls onClose", async () => {
    const writes: string[] = [];
    setClipboard(async (text) => {
      writes.push(text);
    });
    const onClose = rs.fn();

    render(
      <>
        <ToastRegion />
        <SecretDialog
          title="API key created"
          description="Copy this key now. You will not see it again."
          label="API key"
          secret="dln_live_secret_12345"
          hint="Store it in a password manager."
          doneLabel="Done"
          copyLabel="Copy"
          copiedMessage="Copied."
          copyFailedMessage="Copy failed."
          onClose={onClose}
          valueClassName="secret-value"
        />
      </>,
    );

    expect(screen.getByText("API key created")).toBeTruthy();
    const value = screen.getByLabelText("API key") as HTMLTextAreaElement;
    expect(value.value).toBe("dln_live_secret_12345");
    expect(value.readOnly).toBe(true);
    expect(value.classList.contains("dui-secret-value")).toBe(true);
    expect(value.classList.contains("secret-value")).toBe(true);

    const copyBtn = screen.getByRole("button", { name: "Copy" });
    expect(copyBtn.hasAttribute("data-autofocus")).toBe(true);
    fireEvent.click(copyBtn);
    await waitFor(() => {
      expect(writes).toEqual(["dln_live_secret_12345"]);
    });

    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(onClose).toHaveBeenCalledTimes(1);
    });
  });

  test("SecretDialog discards copy feedback after the secret changes or the dialog closes", async () => {
    let resolveFirst!: () => void;
    const writes: string[] = [];
    setClipboard((text) => {
      writes.push(text);
      return new Promise<void>((resolve) => {
        resolveFirst = resolve;
      });
    });
    toast.dismiss();
    const onClose = rs.fn();
    function Harness() {
      const [secret, setSecret] = useState<string | undefined>("first-secret");
      return (
        <>
          <button type="button" onClick={() => setSecret(undefined)}>
            Close
          </button>
          <button type="button" onClick={() => setSecret("second-secret")}>
            Next
          </button>
          <SecretDialog
            title="Enrollment token created"
            description="Copy this token now."
            label="Enrollment token"
            secret={secret}
            doneLabel="Done"
            copyLabel="Copy"
            copiedMessage="Copied stale."
            copyFailedMessage="Copy failed."
            onClose={onClose}
          />
        </>
      );
    }
    render(
      <>
        <ToastRegion />
        <Harness />
      </>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await waitFor(() => expect(writes).toEqual(["first-secret"]));
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(
      (screen.getByLabelText("Enrollment token") as HTMLTextAreaElement).value,
    ).toBe("second-secret");

    await act(async () => {
      resolveFirst();
    });
    expect(screen.queryByText("Copied stale.")).toBeNull();
    toast.dismiss();
  });

  test("SecretDialog focuses and selects the read-only value after a failed copy", async () => {
    setClipboard(async () => {
      throw new Error("denied");
    });
    const onClose = rs.fn();

    render(
      <>
        <ToastRegion />
        <SecretDialog
          title="Your new enrollment token"
          description="Copy this token now."
          label="Enrollment token"
          secret="INERT DEMO TEXT"
          doneLabel="Done"
          copyLabel="Copy"
          copiedMessage="Copied."
          copyFailedMessage="Copy failed. Select the text and copy it."
          onClose={onClose}
        />
      </>,
    );

    const field = screen.getByLabelText(
      "Enrollment token",
    ) as HTMLTextAreaElement;
    expect(field.readOnly).toBe(true);
    expect(field.tabIndex).toBe(-1);

    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await waitFor(() => expect(document.activeElement).toBe(field));
    expect(field.tabIndex).toBe(0);
    expect(field.value.slice(field.selectionStart, field.selectionEnd)).toBe(
      "INERT DEMO TEXT",
    );
    expect(
      screen.getByText("Copy failed. Select the text and copy it."),
    ).toBeTruthy();

    setClipboard(async () => {});
    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await waitFor(() => expect(field.tabIndex).toBe(-1));
  });

  test("SecretDialog recalculates the secret field height when its width changes", () => {
    const originalResizeObserver = globalThis.ResizeObserver;
    const callbacks: ResizeObserverCallback[] = [];
    class FakeResizeObserver implements ResizeObserver {
      constructor(callback: ResizeObserverCallback) {
        callbacks.push(callback);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
      takeRecords() {
        return [];
      }
    }
    globalThis.ResizeObserver = FakeResizeObserver;
    try {
      render(
        <SecretDialog
          title="Your new enrollment token"
          description="Copy this token now."
          label="Enrollment token"
          secret="ose_long_enrollment_token_value"
          doneLabel="Done"
          copyLabel="Copy"
          copiedMessage="Copied."
          copyFailedMessage="Copy failed."
          onClose={rs.fn()}
        />,
      );
      const field = screen.getByLabelText(
        "Enrollment token",
      ) as HTMLTextAreaElement;
      let height = 40;
      Object.defineProperty(field, "scrollHeight", {
        configurable: true,
        get: () => height,
      });
      const notify = (width: number) => {
        const callback = callbacks[callbacks.length - 1];
        callback?.(
          [{ contentRect: { width } } as ResizeObserverEntry],
          {} as ResizeObserver,
        );
      };

      notify(300);
      expect(field.style.height).toBe("40px");
      height = 80;
      notify(300);
      expect(field.style.height).toBe("40px");
      notify(240);
      expect(field.style.height).toBe("80px");
    } finally {
      globalThis.ResizeObserver = originalResizeObserver;
    }
  });

  test("SecretDialog disables copying when the secret has no value", async () => {
    const writes: string[] = [];
    setClipboard(async (text) => {
      writes.push(text);
    });
    const onClose = rs.fn();

    render(
      <>
        <ToastRegion />
        <SecretDialog
          title="API key created"
          description="No value returned."
          label="API key"
          secret="   "
          hint="Store it in a password manager."
          doneLabel="Done"
          copyLabel="Copy"
          copiedMessage="Copied."
          copyFailedMessage="Copy failed."
          onClose={onClose}
          valueClassName="secret-value"
        />
      </>,
    );

    expect(screen.queryByLabelText("API key")).toBeNull();
    expect(screen.queryByText("Store it in a password manager.")).toBeNull();
    const copyBtn = screen.getByRole("button", {
      name: "Copy",
    }) as HTMLButtonElement;
    expect(copyBtn.disabled).toBe(true);
    expect(copyBtn.hasAttribute("data-autofocus")).toBe(false);
    fireEvent.click(copyBtn);
    await act(async () => {
      await Promise.resolve();
    });
    expect(writes).toEqual([]);

    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(onClose).toHaveBeenCalledTimes(1);
    });
  });

  test("LanguageSelect renders native options with lang attributes and inline alert", () => {
    const onChange = rs.fn();
    const { container } = render(
      <LanguageSelect
        label="Language"
        value="en"
        locales={[
          { lang: "en", label: "English" },
          { lang: "ko", label: "한국어" },
        ]}
        error="Failed to load Korean."
        errorClassName="topbar-language-error"
        onValueChange={onChange}
      />,
    );

    const alert = within(container).getByRole("alert");
    expect(alert.textContent).toBe("Failed to load Korean.");
    expect(alert.classList.contains("topbar-language-error")).toBe(true);
    expect(container.querySelector(".dui-sr-only")?.textContent).toBe(
      "Language",
    );
  });

  test("LanguageSelect reports choosing the current language again", async () => {
    const onChange = rs.fn();
    render(
      <LanguageSelect
        label="Language"
        value="en"
        locales={[
          { lang: "en", label: "English" },
          { lang: "ko", label: "한국어" },
        ]}
        onValueChange={onChange}
      />,
    );

    const trigger = screen.getByRole("combobox", { name: "Language" });
    await act(async () => {
      fireEvent.click(trigger);
    });
    await act(async () => {
      fireEvent.click(await screen.findByRole("option", { name: "English" }));
    });
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange).toHaveBeenLastCalledWith("en");

    await act(async () => {
      fireEvent.click(trigger);
    });
    await act(async () => {
      fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
    });
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(onChange).toHaveBeenLastCalledWith("ko");
  });

  test("DialogContent wide sets data-wide and useDialogOpening tracks close vs unmount", () => {
    let captured: DialogOpening | undefined;
    function Harness() {
      const [open, setOpen] = useState(true);
      const opening = useDialogOpening(open);
      return (
        <>
          <button
            type="button"
            onClick={() => {
              captured = opening.begin();
            }}
          >
            Begin
          </button>
          <button type="button" onClick={() => setOpen(false)}>
            Close
          </button>
          <Dialog open={open} onOpenChange={setOpen}>
            <DialogContent wide>
              <DialogTitle>Wide dialog</DialogTitle>
            </DialogContent>
          </Dialog>
        </>
      );
    }

    const { unmount } = render(<Harness />);
    expect(
      document.querySelector(".dui-dialog-content")?.hasAttribute("data-wide"),
    ).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Begin" }));
    expect(captured?.isCurrent()).toBe(true);
    expect(captured?.wasDismissed()).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(captured?.isCurrent()).toBe(false);
    expect(captured?.wasDismissed()).toBe(true);

    unmount();

    // Unmounting while open invalidates `isCurrent` without marking dismissed.
    let unmountedOpening: DialogOpening | undefined;
    function UnmountHarness() {
      const opening = useDialogOpening(true);
      return (
        <button
          type="button"
          onClick={() => {
            unmountedOpening = opening.begin();
          }}
        >
          Start
        </button>
      );
    }
    const view = render(<UnmountHarness />);
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    expect(unmountedOpening?.isCurrent()).toBe(true);
    view.unmount();
    expect(unmountedOpening?.isCurrent()).toBe(false);
    expect(unmountedOpening?.wasDismissed()).toBe(false);
  });
});
