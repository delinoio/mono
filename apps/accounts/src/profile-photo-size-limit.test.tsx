// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import registry from "../i18n/locales.json";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

/**
 * A profile photo is sent as a base64 data URI and the API limits the whole
 * data URI to 512 KiB. The data URI prefix and base64 expansion reduce the
 * file limit to 393,198 bytes, so the 383 KiB guidance admits only files the
 * upload accepts.
 */

const catalogs: Record<string, Record<string, string>> = {
  en,
  ko,
  ja,
  "zh-Hans": zhHans,
  es,
  fr,
  de,
  "pt-BR": ptBR,
};

const languages = registry.locales.map(({ lang }) => lang);
const textEncoder = new TextEncoder();
const PNG_SIGNATURE = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10]);
const ONE_PIXEL_IHDR = new Uint8Array([0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0]);
// The IDAT chunk of a standard one-pixel transparent RGBA PNG.
const ONE_PIXEL_IDAT = new Uint8Array([
  0x78, 0xda, 0x63, 0x64, 0x60, 0xf8, 0x5f, 0x0f, 0x00, 0x02, 0x87, 0x01, 0x80,
]);

function crc32(bytes: Uint8Array): number {
  let crc = 0xffffffff;
  for (const byte of bytes) {
    crc ^= byte;
    for (let bit = 0; bit < 8; bit += 1) {
      crc = (crc >>> 1) ^ (0xedb88320 & -(crc & 1));
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function pngChunk(type: string, data: Uint8Array): Uint8Array {
  const chunk = new Uint8Array(12 + data.length);
  const view = new DataView(chunk.buffer);
  view.setUint32(0, data.length);
  chunk.set(textEncoder.encode(type), 4);
  chunk.set(data, 8);
  view.setUint32(8 + data.length, crc32(chunk.subarray(4, 8 + data.length)));
  return chunk;
}

/** A valid one-pixel RGBA PNG padded with a tEXt comment chunk to `size` bytes. */
function onePixelPng(size: number): Uint8Array<ArrayBuffer> {
  const header = pngChunk("IHDR", ONE_PIXEL_IHDR);
  const idat = pngChunk("IDAT", ONE_PIXEL_IDAT);
  const end = pngChunk("IEND", new Uint8Array());
  // A tEXt chunk adds 4 length, 4 type, "Comment\0" and 4 CRC bytes.
  const fixedLength =
    PNG_SIGNATURE.length + header.length + idat.length + end.length + 20;
  const comment = new Uint8Array(8 + size - fixedLength);
  comment.set(textEncoder.encode("Comment\0"), 0);
  comment.fill(0x61, 8);
  const text = pngChunk("tEXt", comment);
  const png = new Uint8Array(size);
  let offset = 0;
  for (const part of [PNG_SIGNATURE, header, text, idat, end]) {
    png.set(part, offset);
    offset += part.length;
  }
  expect(offset).toBe(size);
  return png;
}

afterEach(() => {
  rs.restoreAllMocks();
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

describe("profile photo size guidance", () => {
  test("covers every registered language", () => {
    expect(Object.keys(catalogs).sort()).toEqual([...languages].sort());
  });

  test.each(languages)(
    "states a usable file limit and checks the PNG boundary without saving (%s)",
    async (lang) => {
      rs.spyOn(HTMLImageElement.prototype, "decode").mockResolvedValue();
      const messages = catalogs[lang]!;
      window.localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang, generation: 1 }),
      );
      const api = createFakeApi();
      api.accountProfile.avatarUrl = "";
      api.accountPreferences = { ...api.accountPreferences, language: lang };
      await renderAppWithI18n("/account", { api });
      await screen.findByRole("button", {
        name: messages["account.profile.uploadPhoto"],
      });
      const fileInput = document.querySelector(
        'input[type="file"]',
      ) as HTMLInputElement;
      expect(fileInput).toBeTruthy();
      const avatarAlt = messages["account.profile.avatarAlt"]!.replace(
        "{name}",
        api.accountProfile.displayName,
      );

      const hint = screen.getByText(messages["account.profile.photoHint"]!);
      expect(hint.textContent).toMatch(/383/);
      expect(hint.textContent).toMatch(/KiB|Kio/);

      const select = (size: number) => {
        fireEvent.change(fileInput, {
          target: {
            files: [
              new File([onePixelPng(size)], `photo-${size}.png`, {
                type: "image/png",
              }),
            ],
          },
        });
      };

      for (const size of [390_000, 393_198]) {
        select(size);
        const remove = await screen.findByRole("button", {
          name: messages["account.profile.removePhoto"],
        });
        expect(
          screen.queryByText(messages["account.profile.photoTooLarge"]!),
        ).toBeNull();
        expect(screen.getByAltText(avatarAlt)).toBeTruthy();
        fireEvent.click(remove);
        await waitFor(() => {
          expect(screen.queryByAltText(avatarAlt)).toBeNull();
        });
      }

      select(393_199);
      const error = await screen.findByText(
        messages["account.profile.photoTooLarge"]!,
      );
      expect(error.textContent).toMatch(/383/);
      expect(screen.queryByAltText(avatarAlt)).toBeNull();
      expect(
        screen.queryByRole("button", {
          name: messages["account.profile.removePhoto"],
        }),
      ).toBeNull();
      expect(
        api.calls.filter(({ method }) => method === "UpdateProfile"),
      ).toHaveLength(0);
      expect(api.accountProfile.avatarUrl).toBe("");
    },
  );
});
