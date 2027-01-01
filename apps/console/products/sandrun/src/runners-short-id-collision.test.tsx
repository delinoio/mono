// SPDX-License-Identifier: Apache-2.0
// Two runners whose UUIDs share the first 8 and last 4 characters showed the
// same shortened ID in the Runners list. Each colliding row now shows its full
// ID, and the delete confirmation identifies the selected runner.
import { clone } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  type ListRunnersResponse,
  RunnerSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { shortIdText } from "delino-ui/short-id";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const FIRST_ID = "0193b000-1111-7000-8000-0000000000f2";
const SECOND_ID = "0193b000-2222-7000-8000-0000000000f2";

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

/**
 * The mock API with two warm runners of one profile whose IDs share the same
 * shortened text.
 */
function collisionTransport() {
  const mock = createMockTransport();
  const deletions: string[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (
        method.parent === WorkService &&
        method.name === WorkService.method.deleteRunner.name
      ) {
        deletions.push(method.name);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name !== WorkService.method.listRunners.name) return response;
      const { runners } = response.message as ListRunnersResponse;
      const warm = runners.find(
        (runner) => runner.runnerId === MOCK_IDS.warmRunner,
      );
      if (warm === undefined) return response;
      const first = clone(RunnerSchema, warm);
      first.runnerId = FIRST_ID;
      const second = clone(RunnerSchema, warm);
      second.runnerId = SECOND_ID;
      return {
        ...response,
        message: {
          ...response.message,
          runners: [first, second],
          nextPageToken: "",
        },
      } as typeof response;
    },
  };
  return { transport, deletions };
}

function renderRunners(mobile: boolean, transport: Transport) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? mobile : false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  );
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/runners`);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

async function dismissDialog(dialog: HTMLElement) {
  await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
}

describe("runners that share a shortened ID", () => {
  test.each([
    ["table", false],
    ["cards", true],
  ] as const)(
    "shows distinct full runner IDs in the %s rows and delete confirmations",
    async (_layout, mobile) => {
      expect(shortIdText(FIRST_ID)).toBe(shortIdText(SECOND_ID));
      const { transport, deletions } = collisionTransport();
      renderRunners(mobile, transport);

      const container = mobile
        ? await screen.findByRole("list", { name: "Runners" })
        : await screen.findByRole("table", { name: "Runners" });
      expect(
        within(container).queryAllByText(shortIdText(FIRST_ID)),
      ).toHaveLength(0);

      const firstButton = within(container).getByRole("button", {
        name: `Delete runner ${FIRST_ID}`,
      });
      const secondButton = within(container).getByRole("button", {
        name: `Delete runner ${SECOND_ID}`,
      });
      const firstRow = firstButton.closest(mobile ? "li" : "tr");
      const secondRow = secondButton.closest(mobile ? "li" : "tr");
      expect(firstRow).not.toBeNull();
      expect(secondRow).not.toBeNull();
      expect(firstRow?.textContent).toContain(FIRST_ID);
      expect(firstRow?.textContent).not.toContain(SECOND_ID);
      expect(secondRow?.textContent).toContain(SECOND_ID);
      expect(secondRow?.textContent).not.toContain(FIRST_ID);
      expect(firstRow?.textContent).not.toBe(secondRow?.textContent);

      await act(async () => {
        fireEvent.click(firstButton);
      });
      const firstDialog = await screen.findByRole("alertdialog", {
        name: "Delete this runner?",
      });
      const firstText = firstDialog.textContent ?? "";
      expect(firstText).toContain(FIRST_ID);
      expect(firstText).not.toContain(SECOND_ID);
      await dismissDialog(firstDialog);

      await act(async () => {
        fireEvent.click(secondButton);
      });
      const secondDialog = await screen.findByRole("alertdialog", {
        name: "Delete this runner?",
      });
      const secondText = secondDialog.textContent ?? "";
      expect(secondText).toContain(SECOND_ID);
      expect(secondText).not.toContain(FIRST_ID);
      expect(secondText).not.toBe(firstText);
      expect(deletions).toEqual([]);
    },
  );
});
