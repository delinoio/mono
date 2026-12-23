// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const GLOBEX = MOCK_IDS.globex;
const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

beforeEach(() => {
  toast.dismiss();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  window.localStorage.clear();
});

/**
 * Opens the settings page of an organization whose dev session limit is 5.
 * `hold` makes the transport observe the control plane at once but keep the
 * reply until the test releases it.
 */
async function openSettings() {
  const mock = createMockTransport();
  const client = createClient(OrganizationService, mock);
  const writeLimit = async (value: number) => {
    await client.updateOrganizationSettings({
      organizationId: GLOBEX,
      settings: { maxDevSessionsPerUser: value },
      updateMask: { paths: ["max_dev_sessions_per_user"] },
    });
  };
  await writeLimit(5);

  const hold = {
    reads: false,
    saves: false,
    readName: undefined as string | undefined,
  };
  const held = {
    reads: [] as ((error?: Error) => void)[],
    saves: [] as ((error?: Error) => void)[],
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      const isRead = method.name === "GetOrganization";
      const isSave = method.name === "UpdateOrganizationSettings";
      let response = await mock.unary(method, ...args);
      if (isRead && hold.readName !== undefined) {
        const { organization } = response.message as unknown as {
          organization: object;
        };
        response = {
          ...response,
          message: {
            ...response.message,
            organization: { ...organization, name: hold.readName },
          },
        };
      }
      const queue =
        isRead && hold.reads
          ? held.reads
          : isSave && hold.saves
            ? held.saves
            : undefined;
      if (queue) {
        await new Promise<void>((resolve, reject) =>
          queue.push((error) => (error ? reject(error) : resolve())),
        );
      }
      return response as never;
    },
  };

  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  const initial = await loadInitialLanguage(["en-US"]);
  window.history.replaceState(null, "", `/orgs/${GLOBEX}/settings`);
  render(
    <AuthContextProvider value={auth}>
      <I18nProvider initial={initial}>
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={transport}
          queryClient={queryClient}
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
  const input = await screen.findByRole<HTMLInputElement>("textbox", {
    name: "Limit per user",
  });
  const queryKey = createConnectQueryKey({
    schema: OrganizationService.method.getOrganization,
    input: { organizationId: GLOBEX },
    transport,
    cardinality: "finite",
  });
  const cached = () => queryClient.getQueryData(queryKey)?.organization;

  return {
    input,
    hold,
    held,
    writeLimit,
    cachedLimit: () => cached()?.settings?.maxDevSessionsPerUser,
    cachedName: () => cached()?.name,
    async save(value: string) {
      await act(async () => {
        fireEvent.input(input, { target: { value } });
      });
      hold.saves = true;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Save limit" }));
      });
      await waitFor(() => expect(held.saves).toHaveLength(1));
    },
    /**
     * Starts a read, which observes the control plane now, and holds its
     * reply. The returned function resolves the read but does not let it
     * write the cache until the function that it returns runs. TanStack Query
     * writes a result some microtasks after `queryFn` returns, and a save can
     * be applied in that gap, which no test can reach by timing alone.
     */
    async startRead() {
      const query = queryClient.getQueryCache().find({ queryKey });
      if (query === undefined) throw new Error("no organization query");
      const write = query.setData.bind(query);
      let commit: (() => void) | undefined;
      query.setData = (data, options) => {
        // `setQueryData` marks its writes as manual; a read does not.
        if (options?.manual || commit !== undefined) {
          return write(data, options);
        }
        commit = () => write(data, options);
        return data;
      };
      hold.reads = true;
      void queryClient.refetchQueries({ queryKey, type: "active" });
      await waitFor(() => expect(held.reads).toHaveLength(1));
      hold.reads = false;
      return async () => {
        await act(async () => held.reads.shift()!());
        await waitFor(() => expect(commit).toBeDefined());
        return async () => {
          await act(async () => commit!());
        };
      };
    },
    /**
     * Releases the save and keeps the follow-up read pending until the
     * returned function fails it.
     */
    async releaseSaveWithPendingFollowUp() {
      hold.reads = true;
      await act(async () => held.saves.shift()!());
      await waitFor(() => expect(held.reads).toHaveLength(1));
      return async () => {
        await act(async () => held.reads.shift()!(new Error("read failed")));
        await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      };
    },
  };
}

describe("an organization read that commits after a settings save", () => {
  test("keeps the saved limit and takes the other fields of an older read", async () => {
    const page = await openSettings();
    page.hold.readName = "Globex renamed";
    const resolveRead = await page.startRead();
    page.hold.readName = undefined;
    await page.save("4");
    const commitRead = await resolveRead();
    const failFollowUp = await page.releaseSaveWithPendingFollowUp();
    expect(page.cachedLimit()).toBe(4);

    await commitRead();
    await failFollowUp();

    expect(page.cachedLimit()).toBe(4);
    expect(page.input.value).toBe("4");
    expect(page.cachedName()).toBe("Globex renamed");
  });

  test("applies the settings of a newer read", async () => {
    const page = await openSettings();
    await page.save("4");
    // Another admin writes 2 after the save committed.
    await page.writeLimit(2);
    const commitRead = await (await page.startRead())();
    const failFollowUp = await page.releaseSaveWithPendingFollowUp();
    expect(page.cachedLimit()).toBe(4);

    await commitRead();
    await failFollowUp();

    expect(page.cachedLimit()).toBe(2);
    await waitFor(() => expect(page.input.value).toBe("2"));
  });
});
