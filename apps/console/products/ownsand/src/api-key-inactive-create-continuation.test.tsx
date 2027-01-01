// SPDX-License-Identifier: Apache-2.0
// A successful personal API key creation refreshes the inactive personal list
// from the first page, also after its last continuation page failed.
import { create, isMessage } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  type ApiKey,
  ApiKeySchema,
  ApiKeyService,
  CreateApiKeyResponseSchema,
  ListApiKeysResponseSchema,
} from "@delino/ownsand-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/ownsand-protos/v1/common_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 20_000 };
const LONG_TEST_TIMEOUT_MS = 60_000;
const PERSONAL_PAGE_SIZE = 200;
const PERSONAL_NEXT_TOKEN = "personal-page-2";
const PERSONAL_HEADER = "Delino-Key-Scope";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/** A personal key row that the fake personal ListApiKeys returns. */
function personalKey(index: number, name = `personal-${index}`): ApiKey {
  return create(ApiKeySchema, {
    apiKeyId: `0193b000-0000-7000-8000-${String(index).padStart(12, "0")}`,
    organizationId: MOCK_IDS.acme,
    name,
    state: ApiKeyState.ACTIVE,
    createTime: timestampFromMs(Date.now()),
    keyPrefix: `osk_${String(index).padStart(4, "0")}`,
  });
}

/**
 * Serves the seeded organization and billing reads from the mock control
 * plane, and the personal key list separately. The personal list starts with
 * 200 keys and fails its second page with `failureCode` until a creation
 * succeeds; after that, its second page returns the newly created key.
 */
function personalContinuationTransport(failureCode: Code) {
  const base = createMockTransport();
  const rows: ApiKey[] = Array.from({ length: PERSONAL_PAGE_SIZE }, (_, i) =>
    personalKey(i),
  );
  const personalReads: string[] = [];
  let failSecondPage = true;
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      const header = args[2] as HeadersInit | undefined;
      const input = args[3] as { pageToken?: string };
      const scope = new Headers(header).get(PERSONAL_HEADER);
      if (method.parent === ApiKeyService) {
        if (method.name === "ListApiKeys" && scope === "personal") {
          const token = input.pageToken ?? "";
          personalReads.push(token);
          if (token === PERSONAL_NEXT_TOKEN) {
            if (failSecondPage) {
              throw new ConnectError("the personal page failed", failureCode);
            }
            // The first page is a valid request that returns the ListApiKeys response envelope.
            const probeInput = {
              ...(args[3] as object),
              pageToken: "",
            } as unknown as (typeof args)[3];
            const response = await base.unary(
              method,
              args[0],
              args[1],
              args[2],
              probeInput,
              args[4],
            );
            // The intercepted ListApiKeys response carries this method's message.
            const message = create(ListApiKeysResponseSchema, {
              apiKeys: rows.slice(PERSONAL_PAGE_SIZE),
              nextPageToken: "",
            }) as unknown as typeof response.message;
            return { ...response, message };
          }
          const response = await base.unary(method, ...args);
          // The intercepted ListApiKeys response carries this method's message.
          const message = create(ListApiKeysResponseSchema, {
            apiKeys: rows.slice(0, PERSONAL_PAGE_SIZE),
            nextPageToken: PERSONAL_NEXT_TOKEN,
          }) as unknown as typeof response.message;
          return { ...response, message };
        }
        if (method.name === "CreateApiKey" && scope === "personal") {
          const response = await base.unary(method, ...args);
          if (
            isMessage(response.message, CreateApiKeyResponseSchema) &&
            response.message.apiKey !== undefined
          ) {
            rows.push(response.message.apiKey);
            failSecondPage = false;
          }
          return response;
        }
      }
      return base.unary(method, ...args);
    },
  };
  return { transport, personalReads };
}

const personalRows = () =>
  within(screen.getByRole("list", { name: "API keys" })).getAllByRole(
    "listitem",
  );

const personalRadio = () =>
  screen.getByRole("radio", { name: "Personal API keys" });
const organizationRadio = () =>
  screen.getByRole("radio", { name: "Organization" });

describe.each([
  {
    name: "transient internal failure",
    code: Code.Internal,
    failureText: "Some API keys are not shown yet.",
  },
  {
    name: "terminal not_found failure",
    code: Code.NotFound,
    failureText: "This item was not found, or you no longer have access to it.",
  },
])("personal key list after $name", ({ code, failureText }) => {
  test(
    "a successful creation refreshes the inactive list from the first page",
    async () => {
      const { transport: base, personalReads } =
        personalContinuationTransport(code);
      const held = holdingTransport(["CreateApiKey"], () => true, base);
      const organizationId = MOCK_IDS.acme;
      renderConsole("/orgs/studio/ownsand/api-keys", {
        mount: { organizationPath: "/orgs/studio", organizationId },
        transport: held.transport,
      });

      fireEvent.click(
        await screen.findByRole("radio", { name: "Personal API keys" }, WAIT),
      );
      await screen.findByText(failureText, {}, WAIT);
      if (code === Code.Internal) {
        expect(personalRows()).toHaveLength(PERSONAL_PAGE_SIZE);
      }
      const readsBeforeCreation = personalReads.length;

      fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
      const form = await screen.findByRole(
        "dialog",
        { name: "Create an API key" },
        WAIT,
      );
      fireEvent.input(within(form).getByRole("textbox", { name: "Name" }), {
        target: { value: "late-personal" },
      });
      fireEvent.click(within(form).getByRole("button", { name: "Create key" }));
      await waitFor(
        () => expect(held.calls.CreateApiKey).toHaveLength(1),
        WAIT,
      );

      // Dismiss while the creation is pending, then leave the personal scope.
      fireEvent.keyDown(form, { key: "Escape" });
      await waitFor(
        () => expect(screen.queryByRole("dialog")).toBeNull(),
        WAIT,
      );
      await settle();
      fireEvent.click(organizationRadio());
      await screen.findByRole("heading", { name: "API keys", level: 1 }, WAIT);

      // The creation succeeds while the personal list is inactive.
      await act(async () => {
        held.calls.CreateApiKey![0]!.settle();
      });
      await waitFor(
        () => expect(held.calls.CreateApiKey![0]!.settled).toBe(true),
        WAIT,
      );
      await settle(60);
      // Invalidation marks the inactive list stale without reading it.
      expect(personalReads).toHaveLength(readsBeforeCreation);

      fireEvent.click(personalRadio());
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });

      await waitFor(
        () => expect(personalRows()).toHaveLength(PERSONAL_PAGE_SIZE + 1),
        WAIT,
      );
      const rows = personalRows();
      const createdRow = rows.at(-1)!;
      expect(createdRow.textContent).toContain("late-personal");
      expect(
        within(createdRow).getByRole("button", { name: /^Revoke/ }),
      ).toBeTruthy();
      expect(
        screen.queryByRole("dialog", { name: "Your new API key" }),
      ).toBeNull();
      expect(personalReads.slice(readsBeforeCreation)).toEqual([
        "",
        PERSONAL_NEXT_TOKEN,
      ]);
    },
    LONG_TEST_TIMEOUT_MS + TEST_SETUP_MS,
  );
});
