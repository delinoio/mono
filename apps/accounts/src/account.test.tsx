// SPDX-License-Identifier: Apache-2.0
import { AccountAppearance } from "@delino/accounts-protos/v1/account_pb";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { toast } from "delino-ui/toast";
import french from "../i18n/messages/fr.json";
import korean from "../i18n/messages/ko.json";
import {
  SessionBrowser,
  SessionDeviceKind,
  SessionOperatingSystem,
} from "./logto-account.tsx";
import { ACCOUNT_ID, ADMIN, createFakeApi, OWNER } from "./testing/fake-api.ts";
import {
  createFakeLogtoAccountClient,
  renderApp,
  renderAppWithI18n,
  settle,
} from "./testing/render.tsx";

describe("account management pages", () => {
  afterEach(() => {
    cleanup();
    window.localStorage.clear();
    document.documentElement.lang = "en";
    delete document.documentElement.dataset.theme;
  });

  test("Profile: loads shared profile, validates username, saves changes, and opens Logto change email", async () => {
    const api = createFakeApi();
    const logtoAccount = createFakeLogtoAccountClient();
    renderApp("/account", { api, logtoAccount });

    const nameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    const usernameInput = screen.getByLabelText("Username") as HTMLInputElement;
    expect(nameInput.value).toBe("Alex Kim");
    expect(usernameInput.value).toBe("alexkim");
    expect(screen.getByText("alex@delino.io")).toBeTruthy();

    // Invalid username fails client-side without sending UpdateProfile.
    fireEvent.change(usernameInput, { target: { value: "Bad Name!" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(
      await screen.findByText(/Use 3 to 32 lowercase letters/i),
    ).toBeTruthy();

    // Valid update persists via AccountService.UpdateProfile.
    fireEvent.change(nameInput, { target: { value: "Alex Rivera" } });
    fireEvent.change(usernameInput, { target: { value: "alex-rivera" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(api.accountProfile.displayName).toBe("Alex Rivera");
      expect(api.accountProfile.username).toBe("alex-rivera");
    });

    // Change email opens Logto Account Center email deep link.
    fireEvent.click(screen.getByRole("button", { name: "Change email" }));
    expect(logtoAccount.openedUrls[0]).toContain("/account/email?");
    expect(logtoAccount.openedUrls[0]).toContain("redirect=");
  });

  test("Profile: trims the username with the white space of the API server", async () => {
    const api = createFakeApi();
    renderApp("/account", { api });

    const usernameInput = (await screen.findByLabelText(
      "Username",
    )) as HTMLInputElement;

    // U+FEFF is not white space for the API server: it stays and is rejected.
    fireEvent.change(usernameInput, { target: { value: "\uFEFFalice\uFEFF" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(
      await screen.findByText(/Use 3 to 32 lowercase letters/i),
    ).toBeTruthy();
    expect(
      api.calls.filter(({ method }) => method === "UpdateProfile"),
    ).toHaveLength(0);

    // U+0085 is white space for the API server, but not for String.prototype.trim.
    fireEvent.change(usernameInput, { target: { value: "\u0085alice\u0085" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.accountProfile.username).toBe("alice");
    });
    expect(screen.queryByText(/Use 3 to 32 lowercase letters/i)).toBeNull();
  });

  test("Profile: explains the a through z letter range for usernames in English and French", async () => {
    const api = createFakeApi();
    await renderAppWithI18n("/account", { api });

    const usernameInput = (await screen.findByLabelText(
      "Username",
    )) as HTMLInputElement;
    fireEvent.change(usernameInput, { target: { value: "renée" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(
      await screen.findByText(/lowercase letters from a through z/i),
    ).toBeTruthy();
    expect(usernameInput.getAttribute("aria-invalid")).toBe("true");
    expect(
      api.calls.filter(({ method }) => method === "UpdateProfile"),
    ).toHaveLength(0);

    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    fireEvent.click(await screen.findByRole("option", { name: "Français" }));
    expect(
      await screen.findByText(french["account.profile.usernameInvalid"]),
    ).toBeTruthy();
    expect(french["account.profile.usernameInvalid"]).toContain("de a à z");
    expect(
      api.calls.filter(({ method }) => method === "UpdateProfile"),
    ).toHaveLength(0);

    fireEvent.change(usernameInput, { target: { value: "renee" } });
    fireEvent.click(
      screen.getByRole("button", { name: french["account.profile.save"] }),
    );
    await waitFor(() => {
      expect(api.accountProfile.username).toBe("renee");
    });
    expect(
      api.calls.filter(({ method }) => method === "UpdateProfile"),
    ).toHaveLength(1);
    expect(
      screen.queryByText(french["account.profile.usernameInvalid"]),
    ).toBeNull();
  });

  test("Profile: rejects avatars whose base64 data URI exceeds the 512 KiB API limit", async () => {
    rs.spyOn(HTMLImageElement.prototype, "decode").mockResolvedValue();
    const api = createFakeApi();
    renderApp("/account", { api });

    const nameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    expect(fileInput).toBeTruthy();

    // 400 KiB raw PNG encodes to ~546 KB as a base64 data URI (> 524,288 bytes).
    const oversized = new File([new Uint8Array(400 * 1024)], "big.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [oversized] } });
    expect(
      await screen.findByText("Choose an image up to 383 KiB."),
    ).toBeTruthy();

    // Accompanying profile edits still save cleanly without the rejected avatar.
    fireEvent.change(nameInput, { target: { value: "Alex Saved" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.accountProfile.displayName).toBe("Alex Saved");
      expect(api.accountProfile.avatarUrl).toBe("");
    });

    // A small PNG fits within the 512 KiB encoded limit and saves.
    const small = new File([new Uint8Array([137, 80, 78, 71])], "small.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [small] } });
    expect(await screen.findByRole("button", { name: "Remove" })).toBeTruthy();
    expect(screen.queryByText("Choose an image up to 383 KiB.")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.accountProfile.avatarUrl).toMatch(/^data:image\/png;base64,/);
    });
  });

  test("Profile: clears the photo upload error when the photo is removed", async () => {
    rs.spyOn(HTMLImageElement.prototype, "decode").mockResolvedValue();
    const api = createFakeApi();
    renderApp("/account", { api });

    await screen.findByRole("button", { name: "Upload photo" });
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;

    const small = new File([new Uint8Array([137, 80, 78, 71])], "small.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [small] } });
    expect(await screen.findByRole("button", { name: "Remove" })).toBeTruthy();

    const oversized = new File([new Uint8Array(400 * 1024)], "big.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [oversized] } });
    expect(
      await screen.findByText("Choose an image up to 383 KiB."),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    expect(screen.queryByText("Choose an image up to 383 KiB.")).toBeNull();
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });

  test("Profile: clears a rejected replacement's error after saving the earlier photo", async () => {
    rs.spyOn(HTMLImageElement.prototype, "decode").mockResolvedValue();
    using successToast = rs.spyOn(toast, "success");
    const api = createFakeApi();
    renderApp("/account", { api });

    await screen.findByRole("button", { name: "Upload photo" });
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;

    const small = new File([new Uint8Array([137, 80, 78, 71])], "small.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [small] } });
    expect(await screen.findByRole("button", { name: "Remove" })).toBeTruthy();
    const preview = screen
      .getByAltText("Profile photo of Alex Kim")
      .getAttribute("src");
    expect(preview).toMatch(/^data:image\/png;base64,/);

    fireEvent.change(fileInput, {
      target: {
        files: [new File(["plain text"], "note.txt", { type: "text/plain" })],
      },
    });
    expect(
      await screen.findByText("Choose a PNG, JPG, or WebP image."),
    ).toBeTruthy();
    expect(
      screen.getByAltText("Profile photo of Alex Kim").getAttribute("src"),
    ).toBe(preview);

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.accountProfile.avatarUrl).toBe(preview);
    });
    await waitFor(() => {
      expect(successToast).toHaveBeenCalledWith("Profile saved.");
    });
    expect(screen.queryByText("Choose a PNG, JPG, or WebP image.")).toBeNull();
    const updates = api.calls.filter(
      ({ method }) => method === "UpdateProfile",
    );
    expect(updates).toHaveLength(1);
    expect(updates[0]!.request.avatarUrl).toBe(preview);
  });

  test("Profile: keeps a photo error from a selection made while a save is pending", async () => {
    rs.spyOn(HTMLImageElement.prototype, "decode").mockResolvedValue();
    const api = createFakeApi();
    let release: () => void = () => {};
    api.gates.set(
      "UpdateProfile",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    renderApp("/account", { api });

    await screen.findByRole("button", { name: "Upload photo" });
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;

    fireEvent.change(fileInput, {
      target: {
        files: [new File(["first"], "first.txt", { type: "text/plain" })],
      },
    });
    expect(
      await screen.findByText("Choose a PNG, JPG, or WebP image."),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.calls.some(({ method }) => method === "UpdateProfile")).toBe(
        true,
      );
    });
    fireEvent.change(fileInput, {
      target: {
        files: [new File(["second"], "second.gif", { type: "image/gif" })],
      },
    });
    await act(async () => {
      release();
    });
    await waitFor(() => {
      expect(
        api.calls.filter(({ method }) => method === "GetProfile"),
      ).toHaveLength(2);
    });
    await settle();
    expect(screen.getByText("Choose a PNG, JPG, or WebP image.")).toBeTruthy();
  });

  describe("Profile: overlapping photo reads", () => {
    const firstPhoto = new File(["first"], "first.png", { type: "image/png" });
    const secondPhoto = new File(["second"], "second.png", {
      type: "image/png",
    });
    const firstPreview = "data:image/png;base64,Zmlyc3Q=";
    const secondPreview = "data:image/png;base64,c2Vjb25k";

    afterEach(() => {
      rs.restoreAllMocks();
    });

    async function openProfile(savedAvatar = "", rejectDecode = false) {
      const decode = rs
        .spyOn(HTMLImageElement.prototype, "decode")
        .mockImplementation(() =>
          rejectDecode
            ? Promise.reject(new DOMException("corrupt image", "EncodingError"))
            : Promise.resolve(),
        );
      const readers = new Map<Blob, FileReader>();
      rs.spyOn(FileReader.prototype, "readAsDataURL").mockImplementation(
        function (this: FileReader, file: Blob) {
          readers.set(file, this);
        },
      );
      const api = createFakeApi();
      api.accountProfile.avatarUrl = savedAvatar;
      renderApp("/account", { api });
      await screen.findByRole("button", { name: "Upload photo" });
      return { api, decode, readers };
    }

    function selectPhoto(file: File) {
      fireEvent.change(document.querySelector('input[type="file"]')!, {
        target: { files: [file] },
      });
    }

    async function completeRead(reader: FileReader, dataUrl: string) {
      Object.defineProperty(reader, "result", { value: dataUrl });
      await act(async () => {
        reader.dispatchEvent(new Event("load"));
      });
    }

    function preview() {
      return screen
        .queryByAltText("Profile photo of Alex Kim")
        ?.getAttribute("src");
    }

    test.each(["load", "error"] as const)(
      "keeps the second photo when the first read later emits %s",
      async (event) => {
        const { api, readers } = await openProfile();
        selectPhoto(firstPhoto);
        selectPhoto(secondPhoto);
        await completeRead(readers.get(secondPhoto)!, secondPreview);
        expect(preview()).toBe(secondPreview);

        const firstReader = readers.get(firstPhoto)!;
        if (event === "load") {
          await completeRead(firstReader, firstPreview);
        } else {
          await act(async () => {
            firstReader.dispatchEvent(new Event("error"));
          });
        }

        expect(preview()).toBe(secondPreview);
        expect(
          screen.queryByText("Could not read the selected image."),
        ).toBeNull();
        fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
        await waitFor(() =>
          expect(api.accountProfile.avatarUrl).toBe(secondPreview),
        );
      },
    );

    test("blocks button and form submission while a newer photo is being read", async () => {
      const { api, readers } = await openProfile();
      selectPhoto(firstPhoto);
      await completeRead(readers.get(firstPhoto)!, firstPreview);
      selectPhoto(secondPhoto);
      expect(preview()).toBe(firstPreview);

      const save = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save changes",
      });
      await act(async () => {
        fireEvent.click(save);
        fireEvent.submit(save.form!);
      });
      expect(
        api.calls.filter(({ method }) => method === "UpdateProfile"),
      ).toHaveLength(0);
      expect(save.disabled).toBe(true);

      await completeRead(readers.get(secondPhoto)!, secondPreview);
      expect(save.disabled).toBe(false);
      fireEvent.click(save);
      await waitFor(() =>
        expect(api.accountProfile.avatarUrl).toBe(secondPreview),
      );
    });

    test("keeps save blocked after a stale error and allows retry after the current error", async () => {
      const { readers } = await openProfile();
      const save = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save changes",
      });
      selectPhoto(firstPhoto);
      selectPhoto(secondPhoto);

      await act(async () => {
        readers.get(firstPhoto)!.dispatchEvent(new Event("error"));
      });
      expect(save.disabled).toBe(true);
      expect(
        screen.queryByText("Could not read the selected image."),
      ).toBeNull();

      await act(async () => {
        readers.get(secondPhoto)!.dispatchEvent(new Event("error"));
      });
      expect(save.disabled).toBe(false);
      expect(
        screen.getByText("Could not read the selected image."),
      ).toBeTruthy();

      selectPhoto(secondPhoto);
      expect(save.disabled).toBe(true);
      await completeRead(readers.get(secondPhoto)!, secondPreview);
      expect(preview()).toBe(secondPreview);
      expect(save.disabled).toBe(false);
    });

    test("keeps the current preview and error for a newer invalid selection", async () => {
      const { readers } = await openProfile(secondPreview);
      selectPhoto(firstPhoto);
      selectPhoto(new File(["gif"], "photo.gif", { type: "image/gif" }));
      expect(
        screen.getByRole<HTMLButtonElement>("button", { name: "Save changes" })
          .disabled,
      ).toBe(false);

      await completeRead(readers.get(firstPhoto)!, firstPreview);
      expect(preview()).toBe(secondPreview);
      expect(
        screen.getByText("Choose a PNG, JPG, or WebP image."),
      ).toBeTruthy();
    });

    test("rejects an undecodable image and keeps the current photo", async () => {
      const { api, decode, readers } = await openProfile(secondPreview, true);

      const corrupt = new File([new Uint8Array(460)], "corrupt.png", {
        type: "image/png",
      });
      selectPhoto(corrupt);
      await completeRead(readers.get(corrupt)!, "data:image/png;base64,AA==");

      expect(
        await screen.findByText("Could not read the selected image."),
      ).toBeTruthy();
      expect(decode).toHaveBeenCalledTimes(1);
      expect(preview()).toBe(secondPreview);
      expect(screen.getByRole("button", { name: "Remove" })).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
      await waitFor(() =>
        expect(api.accountProfile.avatarUrl).toBe(secondPreview),
      );
    });

    test("keeps the photo removed after a pending read finishes", async () => {
      const { api, readers } = await openProfile(secondPreview);
      selectPhoto(firstPhoto);
      fireEvent.click(screen.getByRole("button", { name: "Remove" }));
      const save = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save changes",
      });
      expect(save.disabled).toBe(false);

      await completeRead(readers.get(firstPhoto)!, firstPreview);
      expect(preview()).toBeUndefined();
      fireEvent.click(save);
      await waitFor(() => expect(api.accountProfile.avatarUrl).toBe(""));
    });
  });

  test("Profile: keeps the saved values when the confirmation read fails", async () => {
    const api = createFakeApi();
    renderApp("/account", { api });

    const nameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    api.failNext.set(
      "GetProfile",
      new ConnectError("read failed", Code.Unavailable),
    );
    fireEvent.change(nameInput, { target: { value: "New name" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(api.failNext.has("GetProfile")).toBe(false);
    });
    await settle();
    expect(api.accountProfile.displayName).toBe("New name");
    expect(nameInput.value).toBe("New name");
  });

  test("Profile: brings the first rejected field into view and focuses it without saving", async () => {
    const api = createFakeApi();
    renderApp("/account", { api });

    const nameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    const nameScroll = rs.fn();
    nameInput.scrollIntoView = nameScroll;
    fireEvent.change(nameInput, { target: { value: "   " } });
    const save = screen.getByRole("button", { name: "Save changes" });
    fireEvent.click(save);

    expect(await screen.findByText("Enter a name.")).toBeTruthy();
    expect(nameInput.getAttribute("aria-invalid")).toBe("true");
    await waitFor(() => {
      expect(document.activeElement).toBe(nameInput);
    });
    expect(nameScroll).toHaveBeenCalledWith({ block: "center" });

    fireEvent.change(nameInput, { target: { value: "Alex Kim" } });
    const usernameInput = (await screen.findByLabelText(
      "Username",
    )) as HTMLInputElement;
    const usernameScroll = rs.fn();
    usernameInput.scrollIntoView = usernameScroll;
    fireEvent.change(usernameInput, { target: { value: "Bad Name!" } });
    fireEvent.click(save);

    expect(
      await screen.findByText(/Use 3 to 32 lowercase letters/i),
    ).toBeTruthy();
    expect(usernameInput.getAttribute("aria-invalid")).toBe("true");
    await waitFor(() => {
      expect(document.activeElement).toBe(usernameInput);
    });
    expect(usernameScroll).toHaveBeenCalledWith({ block: "center" });
    expect(nameScroll).toHaveBeenCalledTimes(1);
    expect(
      api.calls.filter(({ method }) => method === "UpdateProfile"),
    ).toHaveLength(0);
  });

  test("Profile: visible field errors change language without a new submission and clear on edit", async () => {
    await renderAppWithI18n("/account");

    const nameInput = await screen.findByLabelText("Display name");
    const usernameInput = screen.getByLabelText("Username");
    fireEvent.change(nameInput, { target: { value: "" } });
    fireEvent.change(usernameInput, { target: { value: "a-b_" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    fireEvent.change(document.querySelector('input[type="file"]')!, {
      target: {
        files: [new File(["gif"], "photo.gif", { type: "image/gif" })],
      },
    });
    expect(await screen.findByText("Enter a name.")).toBeTruthy();
    expect(screen.getByText(/Use 3 to 32 lowercase letters/)).toBeTruthy();
    expect(screen.getByText("Choose a PNG, JPG, or WebP image.")).toBeTruthy();

    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    fireEvent.click(await screen.findByRole("option", { name: "한국어" }));

    expect(
      await screen.findByText(korean["validation.nameRequired"]),
    ).toBeTruthy();
    expect(
      screen.getByText(korean["account.profile.usernameInvalid"]),
    ).toBeTruthy();
    expect(
      screen.getByText(korean["account.profile.photoInvalidType"]),
    ).toBeTruthy();
    expect(screen.queryByText("Enter a name.")).toBeNull();
    expect(screen.queryByText(/Use 3 to 32 lowercase letters/)).toBeNull();

    fireEvent.change(nameInput, { target: { value: "A" } });
    expect(screen.queryByText(korean["validation.nameRequired"])).toBeNull();
    expect(
      screen.getByText(korean["account.profile.usernameInvalid"]),
    ).toBeTruthy();
    fireEvent.change(usernameInput, { target: { value: "a-b" } });
    expect(
      screen.queryByText(korean["account.profile.usernameInvalid"]),
    ).toBeNull();
  });

  describe("Profile: copy account ID", () => {
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(
      navigator,
      "clipboard",
    );

    afterEach(() => {
      if (clipboardDescriptor === undefined) {
        Reflect.deleteProperty(navigator, "clipboard");
      } else {
        Object.defineProperty(navigator, "clipboard", clipboardDescriptor);
      }
    });

    function stubClipboard(clipboard: unknown) {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: clipboard,
      });
    }

    async function clickCopy() {
      renderApp("/account", { api: createFakeApi() });
      await screen.findByLabelText("Display name");
      await act(async () => {
        fireEvent.click(
          screen.getByRole("button", { name: "Copy account ID" }),
        );
      });
    }

    test("asks the user to copy manually when the Clipboard API is unavailable", async () => {
      stubClipboard(undefined);
      await clickCopy();
      expect(screen.queryByText("Account ID copied.")).toBeNull();
      expect(
        await screen.findByText("Could not copy account ID. Copy it manually."),
      ).toBeTruthy();
    });

    test("asks the user to copy manually when the write is rejected", async () => {
      const writeText = rs.fn(async () => {
        throw new DOMException("denied", "NotAllowedError");
      });
      stubClipboard({ writeText });
      await clickCopy();
      expect(writeText).toHaveBeenCalledTimes(1);
      expect(screen.queryByText("Account ID copied.")).toBeNull();
      expect(
        await screen.findByText("Could not copy account ID. Copy it manually."),
      ).toBeTruthy();
    });

    test("shows the success toast only after the write settles", async () => {
      let finish: () => void = () => {};
      const writeText = rs.fn(
        () =>
          new Promise<void>((resolve) => {
            finish = resolve;
          }),
      );
      stubClipboard({ writeText });
      await clickCopy();
      expect(writeText).toHaveBeenCalledWith(OWNER);
      expect(screen.queryByText("Account ID copied.")).toBeNull();
      await act(async () => {
        finish();
      });
      expect(await screen.findByText("Account ID copied.")).toBeTruthy();
    });

    test("shows the success toast in the language selected when the write settles", async () => {
      const api = createFakeApi();
      api.userId = "user-synthetic-account";
      let finish: () => void = () => {};
      const writeText = rs.fn(
        () =>
          new Promise<void>((resolve) => {
            finish = resolve;
          }),
      );
      stubClipboard({ writeText });
      await renderAppWithI18n("/account", { api });
      await screen.findByLabelText("Display name");
      await act(async () => {
        fireEvent.click(
          screen.getByRole("button", { name: "Copy account ID" }),
        );
      });
      expect(writeText).toHaveBeenCalledWith("user-synthetic-account");

      fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
      fireEvent.click(await screen.findByRole("option", { name: "Deutsch" }));
      // Wait for the commit that installs the German catalog, not only the
      // document language attribute, before the pending write settles.
      await waitFor(() => {
        expect(document.documentElement.lang).toBe("de");
        expect(
          screen.getByRole("button", { name: "Konto-ID kopieren" }),
        ).toBeTruthy();
      });
      expect(screen.queryByText("Konto-ID kopiert.")).toBeNull();

      const previousTitles = new Set(
        document.querySelectorAll('[data-slot="toast-title"]'),
      );
      await act(async () => {
        finish();
      });
      await waitFor(() =>
        expect(
          Array.from(
            document.querySelectorAll('[data-slot="toast-title"]'),
          ).some((title) => !previousTitles.has(title)),
        ).toBe(true),
      );
      expect(
        Array.from(document.querySelectorAll('[data-slot="toast-title"]'))
          .filter((title) => !previousTitles.has(title))
          .map((title) => title.textContent),
      ).toEqual(["Konto-ID kopiert."]);
    });
  });

  test("Profile: the Upload photo button opens the picker and the file input is not a tab stop", async () => {
    renderApp("/account");

    const upload = await screen.findByRole("button", { name: "Upload photo" });
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    expect(fileInput.hidden).toBe(true);
    let opened = 0;
    fileInput.addEventListener("click", () => {
      opened += 1;
    });
    fireEvent.click(upload);
    expect(opened).toBe(1);
  });

  test("Profile: keeps a name typed while the save is pending for the next save", async () => {
    const api = createFakeApi();
    let release: () => void = () => {};
    api.gates.set(
      "UpdateProfile",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    renderApp("/account", { api });

    const nameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    const usernameInput = screen.getByLabelText("Username") as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: "First" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.calls.some((c) => c.method === "UpdateProfile")).toBe(true);
    });
    fireEvent.change(nameInput, { target: { value: "Later" } });
    expect(nameInput.value).toBe("Later");

    await act(async () => {
      release();
    });
    await waitFor(() => {
      expect(api.calls.filter((c) => c.method === "GetProfile")).toHaveLength(
        2,
      );
    });
    await settle();
    expect(api.accountProfile.displayName).toBe("First");
    // The edit made during the request stays; the unchanged field shows the
    // saved value.
    expect(nameInput.value).toBe("Later");
    expect(usernameInput.value).toBe("alexkim");

    api.gates.delete("UpdateProfile");
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.accountProfile.displayName).toBe("Later");
    });
  });

  test("Profile: keeps the pending save across section navigation and waits before the next save", async () => {
    const api = createFakeApi();
    let release: () => void = () => {};
    api.gates.set(
      "UpdateProfile",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    renderApp("/account", { api });

    const nameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: "First" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.calls.some((c) => c.method === "UpdateProfile")).toBe(true);
    });

    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    await screen.findByRole("heading", { name: "Preferences", level: 1 });
    fireEvent.click(screen.getByRole("link", { name: "Profile" }));
    await screen.findByRole("heading", { name: "Profile", level: 1 });

    const returnedNameInput = (await screen.findByLabelText(
      "Display name",
    )) as HTMLInputElement;
    fireEvent.change(returnedNameInput, { target: { value: "Second" } });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save changes",
    });
    expect(save.disabled).toBe(true);
    await act(async () => {
      fireEvent.click(save);
      fireEvent.submit(save.form!);
    });
    expect(
      api.calls.filter(({ method }) => method === "UpdateProfile"),
    ).toHaveLength(1);

    await act(async () => {
      release();
    });
    await waitFor(() => {
      expect(api.accountProfile.displayName).toBe("First");
    });
    await settle();
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Save changes" })
        .disabled,
    ).toBe(false);

    api.gates.delete("UpdateProfile");
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(api.accountProfile.displayName).toBe("Second");
    });
    await settle();
    expect(api.accountProfile.displayName).toBe("Second");
  });

  test("Security: renders passkeys as recommended, renames and removes a passkey, and guards last sign-in method", async () => {
    const logtoAccount = createFakeLogtoAccountClient();
    renderApp("/account/security", { logtoAccount });

    expect(await screen.findByText("Recommended")).toBeTruthy();
    expect(screen.getByText("MacBook Pro · Touch ID")).toBeTruthy();
    expect(screen.getByText("YubiKey 5C NFC")).toBeTruthy();

    // Add passkey opens Logto Account Center passkey registration deep link.
    fireEvent.click(screen.getByRole("button", { name: "Add passkey" }));
    expect(logtoAccount.openedUrls[0]).toContain("/account/passkey/add?");

    // Rename the first passkey.
    const passkeyList = screen.getByRole("list", {
      name: "Registered passkeys",
    });
    const firstRow = within(passkeyList).getAllByRole("listitem")[0]!;
    fireEvent.click(within(firstRow).getByRole("button", { name: "Rename" }));
    const renameInput = await screen.findByLabelText("Passkey name");
    fireEvent.change(renameInput, { target: { value: "Work MacBook Pro" } });
    fireEvent.click(screen.getByRole("button", { name: "Save name" }));

    expect(await screen.findByText("Work MacBook Pro")).toBeTruthy();

    // Remove the second passkey after confirmation.
    const secondRow = within(passkeyList).getAllByRole("listitem")[1]!;
    fireEvent.click(within(secondRow).getByRole("button", { name: "Remove" }));
    fireEvent.click(
      await screen.findByRole("button", { name: "Remove passkey" }),
    );

    await waitFor(() => {
      expect(screen.queryByText("YubiKey 5C NFC")).toBeNull();
    });
  });

  test("Security: blocks removing the sole remaining passkey when no password or social provider exists", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      security: {
        hasPassword: false,
        connectedProviderCount: 0,
        passkeys: [
          {
            id: "pk-only",
            name: "Only Passkey",
            kind: "synced" as never,
            createdAt: "2026-01-14T00:00:00Z",
          },
        ],
      },
    });
    renderApp("/account/security", { logtoAccount });

    expect(await screen.findByText("Only Passkey")).toBeTruthy();
    const removeButton = screen.getByRole("button", {
      name: "Remove",
    }) as HTMLButtonElement;
    expect(removeButton.disabled).toBe(true);
    expect(
      screen.getByText(
        "Add another sign-in method before removing your last passkey.",
      ),
    ).toBeTruthy();
  });

  test("Security: shows Account Center fallback without empty credential state when API is unavailable", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      security: {
        apiAvailable: false,
        hasPassword: false,
        passkeys: [],
        totp: undefined,
        backupCodes: undefined,
        connectedProviderCount: 0,
      },
    });
    renderApp("/account/security", { logtoAccount });

    expect(
      await screen.findByText(
        "Manage passkeys, password, and two-factor verification in your Delino sign-in settings.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("No passkeys registered yet")).toBeNull();
    expect(screen.queryByText("Not enabled")).toBeNull();

    fireEvent.click(
      screen.getByRole("button", { name: "Open sign-in settings" }),
    );
    expect(logtoAccount.openedUrls[0]).toContain("/account/security?");
  });

  test("Security: shows Not enabled MFA badge when verification is skipped despite configured TOTP", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      security: {
        totp: { id: "totp-1", createdAt: "2025-11-08T00:00:00Z" },
        backupCodes: { id: "bc-1", remaining: 8, total: 10 },
        mfaEnabled: false,
        mfaSettings: {
          skipMfaOnSignIn: true,
          enabled: false,
          required: false,
        },
      },
    });
    renderApp("/account/security", { logtoAccount });

    const mfaHeading = await screen.findByRole("heading", {
      name: "Two-factor authentication",
    });
    const mfaSection = mfaHeading.closest("section")!;
    expect(within(mfaSection).getByText("Not enabled")).toBeTruthy();
    expect(within(mfaSection).queryByText("Enabled")).toBeNull();
    expect(within(mfaSection).getByText("Configured")).toBeTruthy();
  });

  test("Sessions: shows current session as non-revocable and signs out other sessions and apps", async () => {
    const logtoAccount = createFakeLogtoAccountClient();
    renderApp("/account/sessions", { logtoAccount });

    expect(await screen.findByText("Current session")).toBeTruthy();
    expect(screen.getByText("This device")).toBeTruthy();
    expect(screen.getByText("Safari on iPhone")).toBeTruthy();
    expect(screen.getByText("Delino CLI")).toBeTruthy();

    // Sign out all other devices via header button.
    fireEvent.click(
      screen.getByRole("button", { name: "Sign out other devices" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Sign out other devices" }),
    );

    await waitFor(() => {
      expect(screen.queryByText("Safari on iPhone")).toBeNull();
      expect(screen.queryByText("DeliDev CLI on macOS")).toBeNull();
    });

    // Revoke authorized application.
    fireEvent.click(
      screen.getByRole("button", { name: "Revoke access Delino CLI" }),
    );
    const appDialog = await screen.findByRole("alertdialog");
    fireEvent.click(
      within(appDialog).getByRole("button", { name: "Revoke access" }),
    );

    await waitFor(() => {
      expect(screen.queryByText("Delino CLI")).toBeNull();
    });
  });

  test("Sessions: revocation copy says existing access can continue until the token expires", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      sessions: {
        sessions: [
          {
            id: "sess-current",
            device: {
              browser: SessionBrowser.Chrome,
              os: SessionOperatingSystem.MacOS,
            },
            kind: SessionDeviceKind.Browser,
            location: "Seoul, KR",
            ip: "203.0.113.42",
            current: true,
          },
          {
            id: "sess-iphone",
            device: {
              browser: SessionBrowser.Safari,
              os: SessionOperatingSystem.IPhone,
            },
            kind: SessionDeviceKind.Mobile,
            location: "Seoul, KR",
            ip: "198.51.100.18",
            lastActiveAt: "2026-12-26T12:00:00Z",
            current: false,
          },
        ],
      },
    });
    renderApp("/account/sessions", { logtoAccount });

    expect(await screen.findByText("Current session")).toBeTruthy();
    expect(screen.getByText("Safari on iPhone")).toBeTruthy();
    expect(screen.getByText("Delino CLI")).toBeTruthy();

    const expectRemainingAccessCopy = (text: string) => {
      expect(text).not.toMatch(/immediately/i);
      expect(text).toMatch(
        /Existing access can continue until .*access tokens? expires?\./i,
      );
    };
    expectRemainingAccessCopy(
      screen.getByText(/Signing out a session/).textContent ?? "",
    );

    fireEvent.click(
      screen.getByRole("button", { name: "Sign out other devices" }),
    );
    let dialog = await screen.findByRole("alertdialog");
    expectRemainingAccessCopy(dialog.textContent ?? "");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    fireEvent.click(
      within(screen.getByRole("list", { name: "Active sessions" })).getByRole(
        "button",
        { name: "Sign out Safari on iPhone" },
      ),
    );
    dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("Safari on iPhone");
    expectRemainingAccessCopy(dialog.textContent ?? "");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    fireEvent.click(
      screen.getByRole("button", { name: "Revoke access Delino CLI" }),
    );
    dialog = await screen.findByRole("alertdialog");
    expectRemainingAccessCopy(dialog.textContent ?? "");
  });

  test("Sessions: refreshes the devices and keeps the dialog error after a partial sign-out", async () => {
    const logtoAccount = createFakeLogtoAccountClient();
    const getSessions = rs.fn(logtoAccount.getSessions);
    using successToast = rs.spyOn(toast, "success");
    renderApp("/account/sessions", {
      logtoAccount: {
        ...logtoAccount,
        getSessions,
        async revokeOtherSessions() {
          await logtoAccount.revokeSession("sess-cli");
          throw new Error("Logto Account API returned 500");
        },
      },
    });

    expect(await screen.findByText("DeliDev CLI on macOS")).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "Sign out other devices" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Sign out other devices" }),
    );

    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toBe("Something went wrong. Try again.");
    await waitFor(() => {
      expect(getSessions).toHaveBeenCalledTimes(2);
      expect(screen.queryByText("DeliDev CLI on macOS")).toBeNull();
    });
    expect(screen.getByText("Safari on iPhone")).toBeTruthy();
    expect(screen.getByText("Current session")).toBeTruthy();
    expect(successToast).not.toHaveBeenCalled();
  });

  test("Sessions: shows Account Center fallback without empty lists when API is unavailable", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      sessions: {
        apiAvailable: false,
        sessions: [],
        authorizedApps: [],
      },
    });
    renderApp("/account/sessions", { logtoAccount });

    expect(
      await screen.findByText(
        "Couldn’t load your signed-in devices or authorized applications. Manage them in your Delino sign-in settings.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("No active sessions found.")).toBeNull();
    expect(screen.queryByText("No authorized applications.")).toBeNull();

    fireEvent.click(
      screen.getByRole("button", { name: "Open sign-in settings" }),
    );
    expect(logtoAccount.openedUrls[0]).toContain("/account/security?");
  });

  test("Connected accounts: disconnects a provider and guards disconnecting the last sign-in method", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      connections: {
        otherSignInMethodCount: 0,
      },
    });
    renderApp("/account/connections", { logtoAccount });

    expect(await screen.findByText("GitHub")).toBeTruthy();
    expect(screen.getByText("Google")).toBeTruthy();
    expect(screen.getByText("Apple")).toBeTruthy();

    // Disconnect GitHub (Google remains, so allowed).
    fireEvent.click(screen.getByRole("button", { name: "Disconnect GitHub" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Disconnect" }));

    // Now Google is the sole sign-in method, so its Disconnect button becomes disabled.
    await waitFor(() => {
      const remaining = screen.getByRole("button", {
        name: "Disconnect Google",
      }) as HTMLButtonElement;
      expect(remaining.disabled).toBe(true);
    });
  });

  test("Connected accounts: shows Account Center fallback without disconnected provider states when API is unavailable", async () => {
    const logtoAccount = createFakeLogtoAccountClient({
      connections: {
        apiAvailable: false,
        providers: [
          { target: "github", name: "GitHub", connected: false },
          { target: "google", name: "Google", connected: false },
          { target: "apple", name: "Apple", connected: false },
        ],
        otherSignInMethodCount: 0,
      },
    });
    renderApp("/account/connections", { logtoAccount });

    expect(
      await screen.findByText(
        "Couldn’t load your connected sign-in accounts. Manage them in your Delino sign-in settings.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("Not connected")).toBeNull();
    expect(screen.queryByText("GitHub")).toBeNull();
    expect(screen.queryByRole("button", { name: "Connect" })).toBeNull();

    fireEvent.click(
      screen.getByRole("button", { name: "Open sign-in settings" }),
    );
    expect(logtoAccount.openedUrls[0]).toContain("/account/security?");
  });

  test("Preferences: shows only the email switches the product sends and saves them", async () => {
    const api = createFakeApi();
    await renderAppWithI18n("/account/preferences", { api });

    const billingNotices = await screen.findByRole("switch", {
      name: "Billing and account notices",
    });
    const productUpdatesSwitch = screen.getByRole("switch", {
      name: "Product updates",
    });
    expect(billingNotices.getAttribute("aria-checked")).toBe("true");
    expect(productUpdatesSwitch.getAttribute("aria-checked")).toBe("false");
    expect(screen.queryByText("Security alerts")).toBeNull();
    expect(screen.queryByText("Always on")).toBeNull();

    fireEvent.click(screen.getByRole("radio", { name: "Dark" }));
    expect(document.documentElement.dataset.theme).toBe("dark");
    fireEvent.click(billingNotices);
    fireEvent.click(productUpdatesSwitch);

    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await waitFor(() => {
      expect(api.accountPreferences.appearance).toBe(AccountAppearance.DARK);
      expect(api.accountPreferences.billingAndAccountNoticesEnabled).toBe(
        false,
      );
      expect(api.accountPreferences.productUpdatesEnabled).toBe(true);
    });

    // Reset theme attribute after test.
    delete document.documentElement.dataset.theme;
  });

  test("Preferences: keeps the saved time zone available after previewing another option", async () => {
    const api = createFakeApi();
    api.accountPreferences.timeZone = "Asia/Kathmandu";
    await renderAppWithI18n("/account/preferences", { api });

    const picker = await screen.findByRole("combobox", { name: "Time zone" });
    fireEvent.click(picker);
    expect(
      await screen.findByRole("option", { name: "Asia/Kathmandu" }),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole("option", { name: "Asia/Tokyo (UTC+09:00)" }),
    );
    expect(picker.textContent).toContain("Asia/Tokyo (UTC+09:00)");

    fireEvent.click(picker);
    fireEvent.click(
      await screen.findByRole("option", { name: "Asia/Kathmandu" }),
    );
    expect(picker.textContent).toContain("Asia/Kathmandu");
  });

  test("Preferences: keeps unset language and time zone values when saving notifications", async () => {
    const api = createFakeApi();
    api.accountPreferences = {
      ...api.accountPreferences,
      language: "",
      timeZone: "",
      appearance: AccountAppearance.LIGHT,
    };
    await renderAppWithI18n("/account/preferences", { api });

    const productUpdates = await screen.findByRole("switch", {
      name: "Product updates",
    });
    expect(document.documentElement.dataset.theme).toBe("light");
    fireEvent.click(productUpdates);
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));

    await waitFor(() => {
      expect(api.accountPreferences.productUpdatesEnabled).toBe(true);
    });
    expect(
      api.calls.find((call) => call.method === "UpdatePreferences")?.request,
    ).toMatchObject({
      language: "",
      timeZone: "",
      appearance: AccountAppearance.LIGHT,
      billingAndAccountNoticesEnabled: true,
      productUpdatesEnabled: true,
    });
    expect(api.accountPreferences.language).toBe("");
    expect(api.accountPreferences.timeZone).toBe("");
    expect(api.accountPreferences.appearance).toBe(AccountAppearance.LIGHT);
    expect(document.documentElement.dataset.theme).toBe("light");
  });

  test("Preferences: keeps a change made while the save is pending for the next save", async () => {
    const api = createFakeApi();
    let release: () => void = () => {};
    api.gates.set(
      "UpdatePreferences",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    await renderAppWithI18n("/account/preferences", { api });

    const productUpdates = await screen.findByRole("switch", {
      name: "Product updates",
    });
    expect(productUpdates.getAttribute("aria-checked")).toBe("false");
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await waitFor(() => {
      expect(api.calls.some((c) => c.method === "UpdatePreferences")).toBe(
        true,
      );
    });
    fireEvent.click(productUpdates);
    expect(productUpdates.getAttribute("aria-checked")).toBe("true");

    await act(async () => {
      release();
    });
    await waitFor(() => {
      expect(
        api.calls.filter((c) => c.method === "GetPreferences"),
      ).toHaveLength(2);
    });
    await settle();
    expect(api.accountPreferences.productUpdatesEnabled).toBe(false);
    // The newer selection stays on screen.
    expect(productUpdates.getAttribute("aria-checked")).toBe("true");

    api.gates.delete("UpdatePreferences");
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await waitFor(() => {
      expect(api.accountPreferences.productUpdatesEnabled).toBe(true);
    });
  });

  test.each(["succeeds", "fails"] as const)(
    "Preferences: waits for a save from an earlier visit that %s before saving an opt-out",
    async (outcome) => {
      const api = createFakeApi();
      let finish!: () => void;
      api.gates.set(
        "UpdatePreferences",
        new Promise<void>((resolve, reject) => {
          finish = () =>
            outcome === "succeeds"
              ? resolve()
              : reject(new Error("Save failed"));
        }),
      );
      const updates = () =>
        api.calls.filter(({ method }) => method === "UpdatePreferences");
      await renderAppWithI18n("/account/preferences", { api });
      fireEvent.click(
        await screen.findByRole("switch", { name: "Product updates" }),
      );
      fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
      await waitFor(() => expect(updates()).toHaveLength(1));
      // Only the first request waits. A concurrent replacement would finish first.
      api.gates.delete("UpdatePreferences");

      await leavePreferences();
      fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
      const billing = await screen.findByRole("switch", {
        name: "Billing and account notices",
      });
      fireEvent.click(billing);
      expect(billing.getAttribute("aria-checked")).toBe("false");
      const save = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save preferences",
      });
      expect(save.disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(save.form!);
      });
      expect(updates()).toHaveLength(1);

      await act(async () => finish());
      await waitFor(() => expect(save.disabled).toBe(false));
      expect(billing.getAttribute("aria-checked")).toBe("false");
      fireEvent.click(save);
      await waitFor(() => {
        expect(api.accountPreferences.billingAndAccountNoticesEnabled).toBe(
          false,
        );
        expect(save.disabled).toBe(false);
      });
      expect(updates()).toHaveLength(2);
      expect(api.accountPreferences.productUpdatesEnabled).toBe(
        outcome === "succeeds",
      );
      expect(billing.getAttribute("aria-checked")).toBe("false");
    },
  );

  test("Preferences: applies the saved appearance when the page was left during the save", async () => {
    const api = createFakeApi();
    let release: () => void = () => {};
    api.gates.set(
      "UpdatePreferences",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    renderApp("/account/preferences", { api, strict: true });

    fireEvent.click(await screen.findByRole("radio", { name: "Dark" }));
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await waitFor(() => {
      expect(api.calls.some((c) => c.method === "UpdatePreferences")).toBe(
        true,
      );
    });
    fireEvent.click(screen.getByRole("radio", { name: "Light" }));
    await leavePreferences();
    expect(document.documentElement.dataset.theme).toBeUndefined();

    await act(async () => {
      release();
    });
    await waitFor(() => {
      expect(window.localStorage.getItem("delino.appearance")).toBe("dark");
    });
    expect(api.accountPreferences.appearance).toBe(AccountAppearance.DARK);
    expect(document.documentElement.dataset.theme).toBe("dark");
    delete document.documentElement.dataset.theme;
  });

  test("Preferences: keeps a newer appearance preview when a visit left during an earlier save finishes", async () => {
    const api = createFakeApi();
    api.accountPreferences = {
      ...api.accountPreferences,
      appearance: AccountAppearance.LIGHT,
    };
    let release!: () => void;
    // Workaround: tsconfig lib is ES2023, which lacks Promise.withResolvers.
    // Remove this wrapper when the lib includes ES2024.
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    api.gates.set("UpdatePreferences", gate);
    renderApp("/account/preferences", { api, strict: true });

    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe("light");
    });
    fireEvent.click(screen.getByRole("radio", { name: "Dark" }));
    expect(document.documentElement.dataset.theme).toBe("dark");
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await waitFor(() => {
      expect(
        api.calls.some((call) => call.method === "UpdatePreferences"),
      ).toBe(true);
    });

    await leavePreferences();
    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    expect(
      await screen.findByRole("heading", { name: "Preferences", level: 1 }),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: "System" }));
    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(
      screen
        .getByRole("radio", { name: "System" })
        .getAttribute("aria-checked"),
    ).toBe("true");

    const readsBeforeRelease = api.calls.filter(
      (call) => call.method === "GetPreferences",
    ).length;
    await act(async () => {
      release();
    });
    await waitFor(() => {
      expect(api.accountPreferences.appearance).toBe(AccountAppearance.DARK);
      expect(
        api.calls.filter((call) => call.method === "GetPreferences").length,
      ).toBeGreaterThan(readsBeforeRelease);
    });
    await settle();

    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(
      screen
        .getByRole("radio", { name: "System" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(window.localStorage.getItem("delino.appearance")).toBe("dark");

    await leavePreferences();
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(window.localStorage.getItem("delino.appearance")).toBe("dark");
  });

  test("Preferences and data export describe only what they change and contain", async () => {
    renderApp("/account/preferences");
    expect(
      await screen.findByText(/Invitation emails are always sent\./),
    ).toBeTruthy();
    cleanup();

    renderApp("/account/danger");
    const description = await screen.findByText(
      /^Request your profile, preferences, and billing account memberships/,
    );
    expect(description.textContent).not.toMatch(/session/i);
  });

  test("Preferences: keeps the saved values when the confirmation read fails", async () => {
    const api = createFakeApi();
    await renderAppWithI18n("/account/preferences", { api });

    const productUpdates = await screen.findByRole("switch", {
      name: "Product updates",
    });
    api.failNext.set(
      "GetPreferences",
      new ConnectError("read failed", Code.Unavailable),
    );
    fireEvent.click(productUpdates);
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));

    await waitFor(() => {
      expect(api.failNext.has("GetPreferences")).toBe(false);
    });
    await settle();
    expect(api.accountPreferences.productUpdatesEnabled).toBe(true);
    expect(productUpdates.getAttribute("aria-checked")).toBe("true");
  });

  test("authenticated account pages apply saved appearance and language before Preferences opens", async () => {
    const api = createFakeApi();
    api.accountPreferences = {
      ...api.accountPreferences,
      appearance: AccountAppearance.DARK,
      language: "ko",
    };

    await renderAppWithI18n("/account", { api });

    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe("dark");
      expect(window.localStorage.getItem("delino.appearance")).toBe("dark");
      expect(document.documentElement.lang).toBe("ko");
      expect(
        JSON.parse(window.localStorage.getItem("delino.language.selection")!)
          .lang,
      ).toBe("ko");
    });
    expect(api.calls.some((call) => call.method === "UpdatePreferences")).toBe(
      false,
    );

    fireEvent.click(document.querySelector('a[href="/billing"]')!);
    await waitFor(() => {
      expect(
        api.calls.some((call) => call.method === "ListBillingAccounts"),
      ).toBe(true);
    });
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(document.documentElement.lang).toBe("ko");
    expect(
      api.calls.filter((call) => call.method === "GetPreferences"),
    ).toHaveLength(1);
  });

  test("keeps an explicit language selection when returning from Home to Billing", async () => {
    const api = createFakeApi();
    api.accountPreferences.language = "en";
    await renderAppWithI18n("/billing", { api });

    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
    await waitFor(() => expect(document.documentElement.lang).toBe("ko"));

    fireEvent.click(document.querySelector('a[href="/"]')!);
    await waitFor(() => expect(window.location.pathname).toBe("/"));
    expect(document.documentElement.lang).toBe("ko");

    fireEvent.click(document.querySelector('a[href="/billing"]')!);
    await waitFor(() => expect(window.location.pathname).toBe("/billing"));
    expect(document.documentElement.lang).toBe("ko");
    expect(
      JSON.parse(window.localStorage.getItem("delino.language.selection")!)
        .lang,
    ).toBe("ko");
  });

  test.each(["/billing", "/account"] as const)(
    "keeps an explicit language selection after leaving Preferences for %s",
    async (destination) => {
      const api = createFakeApi();
      api.accountPreferences.language = "en";
      await renderAppWithI18n("/account/preferences", { api });

      fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
      fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
      await waitFor(() => expect(document.documentElement.lang).toBe("ko"));

      fireEvent.click(document.querySelector(`a[href="${destination}"]`)!);
      await waitFor(() => expect(window.location.pathname).toBe(destination));
      expect(document.documentElement.lang).toBe("ko");
      expect(
        JSON.parse(window.localStorage.getItem("delino.language.selection")!)
          .lang,
      ).toBe("ko");
    },
  );

  test.each(["/billing", "/account"] as const)(
    "keeps an explicit language selection made before initial preferences load on %s",
    async (route) => {
      const api = createFakeApi();
      api.accountPreferences = {
        ...api.accountPreferences,
        language: "en",
        appearance: AccountAppearance.DARK,
      };
      let release: () => void = () => {};
      api.gates.set(
        "GetPreferences",
        new Promise<void>((resolve) => {
          release = resolve;
        }),
      );
      await renderAppWithI18n(route, { api });
      await waitFor(() => {
        expect(
          api.calls.filter((call) => call.method === "GetPreferences"),
        ).toHaveLength(1);
      });

      fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
      fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
      await waitFor(() => expect(document.documentElement.lang).toBe("ko"));

      await act(async () => {
        release();
      });
      await settle();
      await waitFor(() => {
        expect(document.documentElement.lang).toBe("ko");
        expect(document.documentElement.dataset.theme).toBe("dark");
        expect(window.localStorage.getItem("delino.appearance")).toBe("dark");
        expect(
          JSON.parse(window.localStorage.getItem("delino.language.selection")!)
            .lang,
        ).toBe("ko");
      });
    },
  );

  test("Preferences: keeps a language selected while loading over the delayed read", async () => {
    const api = createFakeApi();
    api.accountPreferences = {
      ...api.accountPreferences,
      language: "en",
    };
    let release: () => void = () => {};
    api.gates.set(
      "GetPreferences",
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    await renderAppWithI18n("/account/preferences", { api });
    await waitFor(() => {
      expect(
        api.calls.filter((call) => call.method === "GetPreferences"),
      ).toHaveLength(1);
    });

    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    fireEvent.click(await screen.findByRole("option", { name: "Deutsch" }));
    await waitFor(() => {
      expect(document.documentElement.lang).toBe("de");
      expect(
        JSON.parse(window.localStorage.getItem("delino.language.selection")!)
          .lang,
      ).toBe("de");
      expect(
        screen.getByRole("combobox", { name: "Sprache" }).textContent,
      ).toContain("Deutsch");
    });

    await act(async () => {
      release();
    });
    await settle();
    await waitFor(() => {
      expect(document.documentElement.lang).toBe("de");
      expect(
        JSON.parse(window.localStorage.getItem("delino.language.selection")!)
          .lang,
      ).toBe("de");
      expect(
        screen.getByRole("combobox", { name: "Sprache" }).textContent,
      ).toContain("Deutsch");
    });
    expect(
      api.calls.filter((call) => call.method === "UpdatePreferences"),
    ).toHaveLength(0);
    expect(
      api.calls.filter((call) => call.method === "GetPreferences"),
    ).toHaveLength(1);
  });

  test("applies a genuine saved-language update on authenticated pages", async () => {
    const api = createFakeApi();
    api.accountPreferences.language = "en";
    const { queryClient } = await renderAppWithI18n("/billing", { api });
    await waitFor(() => expect(document.documentElement.lang).toBe("en"));

    api.accountPreferences.language = "ko";
    await act(async () => {
      await queryClient.refetchQueries({ type: "active" });
    });
    await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
  });

  test("does not read account preferences on an unauthenticated Home page", async () => {
    const api = createFakeApi();
    await renderAppWithI18n("/", { api, signedIn: false });
    await settle();
    expect(
      api.calls.filter((call) => call.method === "GetPreferences"),
    ).toHaveLength(0);
  });

  const leavePreferences = async () => {
    fireEvent.click(screen.getByRole("link", { name: "Profile" }));
    await screen.findByRole("heading", { name: "Profile", level: 1 });
  };

  test("Preferences: discards an unsaved appearance preview when leaving the page", async () => {
    const api = createFakeApi();
    renderApp("/account/preferences", { api, strict: true });

    fireEvent.click(await screen.findByRole("radio", { name: "Dark" }));
    expect(document.documentElement.dataset.theme).toBe("dark");
    // A reload now must show the saved appearance.
    expect(window.localStorage.getItem("delino.appearance")).toBeNull();

    await leavePreferences();

    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(window.localStorage.getItem("delino.appearance")).toBeNull();
  });

  test("Preferences: restores the saved appearance over an unsaved preview, also when storage is blocked", async () => {
    const blocked = () => {
      throw new DOMException("blocked", "SecurityError");
    };
    // Spy on the instance: happy-dom binds each storage method on first use,
    // so replacing it on `Storage.prototype` no longer reaches that method.
    const spies: { mockRestore: () => void }[] = [];
    try {
      for (const storageBlocked of [false, true]) {
        if (storageBlocked) {
          for (const method of ["getItem", "setItem", "removeItem"] as const) {
            spies.push(
              rs.spyOn(window.localStorage, method).mockImplementation(blocked),
            );
          }
        }
        const api = createFakeApi();
        api.accountPreferences = {
          ...api.accountPreferences,
          appearance: AccountAppearance.DARK,
        };
        renderApp("/account/preferences", { api });
        await waitFor(() => {
          expect(document.documentElement.dataset.theme).toBe("dark");
        });

        fireEvent.click(screen.getByRole("radio", { name: "Light" }));
        expect(document.documentElement.dataset.theme).toBe("light");
        await leavePreferences();

        expect(document.documentElement.dataset.theme).toBe("dark");
        cleanup();
        delete document.documentElement.dataset.theme;
      }
    } finally {
      for (const spy of spies) spy.mockRestore();
    }
  });

  test("Preferences: keeps a saved appearance after leaving the page when storage writes fail", async () => {
    // A full quota rejects writes while reads still return the older value.
    window.localStorage.setItem("delino.appearance", "light");
    const setItem = rs
      .spyOn(window.localStorage, "setItem")
      .mockImplementation(() => {
        throw new DOMException("full", "QuotaExceededError");
      });
    try {
      const api = createFakeApi();
      api.accountPreferences = {
        ...api.accountPreferences,
        appearance: AccountAppearance.DARK,
      };
      renderApp("/account/preferences", { api });
      await waitFor(() => {
        expect(document.documentElement.dataset.theme).toBe("dark");
      });

      await leavePreferences();

      expect(window.localStorage.getItem("delino.appearance")).toBe("light");
      expect(document.documentElement.dataset.theme).toBe("dark");
    } finally {
      setItem.mockRestore();
    }
  });

  test("Preferences: keeps an explicitly saved appearance after leaving the page", async () => {
    const api = createFakeApi();
    renderApp("/account/preferences", { api });

    fireEvent.click(await screen.findByRole("radio", { name: "Dark" }));
    fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
    await waitFor(() => {
      expect(window.localStorage.getItem("delino.appearance")).toBe("dark");
    });
    await leavePreferences();

    expect(api.accountPreferences.appearance).toBe(AccountAppearance.DARK);
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(window.localStorage.getItem("delino.appearance")).toBe("dark");
  });

  test("Danger zone: blocks deletion while owning a billing account, exports data, and deletes once blockers clear", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const { signOuts } = renderApp("/account/danger", { api });

    expect(await screen.findByText("1 blocker")).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: /Open Acme Robotics/ })
        .getAttribute("href"),
    ).toBe(`/billing/${ACCOUNT_ID}/settings`);

    const deleteButton = screen.getByRole("button", {
      name: "Delete account",
    }) as HTMLButtonElement;
    expect(deleteButton.disabled).toBe(true);

    // Request personal data export.
    fireEvent.click(
      screen.getByRole("button", { name: "Request data export" }),
    );
    await waitFor(() => {
      expect(screen.queryByText("Last export: Never")).toBeNull();
    });
    expect(signOuts).toHaveLength(0);
  });

  test("Danger zone: enables deletion when user owns no billing accounts and signs out after confirmation", async () => {
    const api = createFakeApi();
    api.userId = ADMIN;
    const { signOuts } = renderApp("/account/danger", { api });

    const deleteButton = (await screen.findByRole("button", {
      name: "Delete account",
    })) as HTMLButtonElement;
    expect(deleteButton.disabled).toBe(false);

    fireEvent.click(deleteButton);
    const input = await screen.findByLabelText("Type DELETE to confirm");
    fireEvent.change(input, { target: { value: "wrong" } });
    fireEvent.click(
      screen.getByRole("button", { name: "Delete account permanently" }),
    );
    expect(
      await screen.findByText("Type DELETE to confirm account deletion."),
    ).toBeTruthy();

    fireEvent.change(input, { target: { value: "DELETE" } });
    fireEvent.click(
      screen.getByRole("button", { name: "Delete account permanently" }),
    );

    await waitFor(() => {
      expect(api.accountDeleted).toBe(true);
      expect(signOuts).toHaveLength(1);
    });
  });

  test("Danger zone: shows team ownership as the blocker when a team owner owns no billing account", async () => {
    const api = createFakeApi();
    api.userId = ADMIN;
    api.teamOwnerIds.add(ADMIN);
    renderApp("/account/danger", { api });

    const deleteButton = (await screen.findByRole("button", {
      name: "Delete account",
    })) as HTMLButtonElement;
    expect(deleteButton.disabled).toBe(true);

    const rows = within(
      screen.getByRole("list", { name: "Account deletion preconditions" }),
    ).getAllByRole("listitem");
    expect(rows).toHaveLength(3);
    expect(within(rows[0]).getByText("Team ownership")).toBeTruthy();
    expect(
      within(rows[0]).getByText(/You are the owner of a team organization/),
    ).toBeTruthy();
    expect(
      within(rows[0])
        .getByRole("link", { name: /Open Console/ })
        .getAttribute("href"),
    ).toBe("https://console.delino.io");
    expect(
      screen.queryByText("You do not own any active billing accounts."),
    ).toBeNull();
    expect(
      screen.getByText("Resolve the team ownership blocker above to continue."),
    ).toBeTruthy();
    expect(screen.queryByText(/billing ownership blocker/)).toBeNull();
  });

  test("Danger zone: shows the server refusal when team ownership starts after the status read", async () => {
    const api = createFakeApi();
    api.userId = ADMIN;
    const { signOuts } = renderApp("/account/danger", { api });

    fireEvent.click(
      await screen.findByRole("button", { name: "Delete account" }),
    );
    api.teamOwnerIds.add(ADMIN);
    fireEvent.change(await screen.findByLabelText("Type DELETE to confirm"), {
      target: { value: "DELETE" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Delete account permanently" }),
    );

    expect(
      await screen.findByText(
        "transfer or delete owned teams before deleting the account",
      ),
    ).toBeTruthy();
    expect(api.accountDeleted).toBe(false);
    expect(signOuts).toHaveLength(0);
  });

  test("Danger zone: signs out after deletion succeeds even if the dialog is canceled while pending", async () => {
    const api = createFakeApi();
    api.userId = ADMIN;
    let releaseDelete!: () => void;
    api.gates.set(
      "DeleteAccount",
      new Promise<void>((resolve) => {
        releaseDelete = resolve;
      }),
    );
    const { signOuts } = renderApp("/account/danger", { api });

    fireEvent.click(
      await screen.findByRole("button", { name: "Delete account" }),
    );
    fireEvent.change(await screen.findByLabelText("Type DELETE to confirm"), {
      target: { value: "DELETE" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Delete account permanently" }),
    );

    await waitFor(() => {
      expect(api.calls.some((call) => call.method === "DeleteAccount")).toBe(
        true,
      );
    });

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
    expect(signOuts).toHaveLength(0);

    releaseDelete();

    await waitFor(() => {
      expect(api.accountDeleted).toBe(true);
      expect(signOuts).toHaveLength(1);
    });
  });

  test("Danger zone: signs out after deletion succeeds even if the user navigates away while pending", async () => {
    const api = createFakeApi();
    api.userId = ADMIN;
    let releaseDelete!: () => void;
    api.gates.set(
      "DeleteAccount",
      new Promise<void>((resolve) => {
        releaseDelete = resolve;
      }),
    );
    const { signOuts } = renderApp("/account/danger", { api });

    fireEvent.click(
      await screen.findByRole("button", { name: "Delete account" }),
    );
    fireEvent.change(await screen.findByLabelText("Type DELETE to confirm"), {
      target: { value: "DELETE" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Delete account permanently" }),
    );

    await waitFor(() => {
      expect(api.calls.some((call) => call.method === "DeleteAccount")).toBe(
        true,
      );
    });

    fireEvent.click(screen.getByRole("link", { name: "Profile" }));
    expect(
      await screen.findByRole("heading", { name: "Profile", level: 1 }),
    ).toBeTruthy();
    expect(signOuts).toHaveLength(0);

    releaseDelete();

    await waitFor(() => {
      expect(api.accountDeleted).toBe(true);
      expect(signOuts).toHaveLength(1);
    });
  });

  test("Sidebar navigation switches cleanly across all six account sections", async () => {
    renderApp("/account");
    expect(
      await screen.findByRole("heading", { name: "Profile", level: 1 }),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("link", { name: "Security" }));
    expect(
      await screen.findByRole("heading", { name: "Security", level: 1 }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/account/security");

    fireEvent.click(screen.getByRole("link", { name: "Sessions" }));
    expect(
      await screen.findByRole("heading", { name: "Sessions", level: 1 }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/account/sessions");

    fireEvent.click(screen.getByRole("link", { name: "Connected accounts" }));
    expect(
      await screen.findByRole("heading", {
        name: "Connected accounts",
        level: 1,
      }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/account/connections");

    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    expect(
      await screen.findByRole("heading", { name: "Preferences", level: 1 }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/account/preferences");

    fireEvent.click(screen.getByRole("link", { name: "Danger zone" }));
    expect(
      await screen.findByRole("heading", { name: "Danger zone", level: 1 }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/account/danger");
  });

  test("Sidebar navigation names the accounts navigation landmark", async () => {
    renderApp("/account");
    await screen.findByRole("heading", { name: "Profile", level: 1 });

    const nav = screen.getByRole("navigation", { name: "Accounts navigation" });
    expect(within(nav).getByRole("link", { name: "Profile" })).toBeTruthy();
    expect(
      screen.queryByRole("navigation", { name: "Billing account sections" }),
    ).toBeNull();
  });
});
