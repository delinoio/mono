// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  createLogtoAccountClient,
  LogtoAccountApiError,
  SessionBrowser,
  SessionDeviceKind,
  SessionOperatingSystem,
} from "./logto-account.tsx";

describe("createLogtoAccountClient", () => {
  afterEach(() => {
    rs.restoreAllMocks();
  });

  test("revokeSession passes revokeGrantsTarget=all when deleting a session", async () => {
    const calls: { url: string; method?: string }[] = [];
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      calls.push({ url: String(input), method: init?.method });
      return new Response(null, { status: 204 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    await client.revokeSession("sess-other/1");

    expect(calls).toEqual([
      {
        url: "https://auth.delino.test/api/my-account/sessions/sess-other%2F1?revokeGrantsTarget=all",
        method: "DELETE",
      },
    ]);
  });

  const networkError = new TypeError("Failed to fetch");

  test.each([
    { name: "all deletions succeed", results: [204, 204, 204], attempts: 3 },
    {
      name: "one session is already gone",
      results: [404, 204, 204],
      attempts: 3,
    },
    {
      name: "server errors keep the first failure",
      results: [500, 503, 204],
      attempts: 3,
      failure: { status: 500, requiresVerification: false },
    },
    {
      name: "a network error keeps the first failure",
      results: [networkError, 500, 204],
      attempts: 3,
      failure: networkError,
    },
    {
      name: "403 stops revocation for verification",
      results: [403, 204, 204],
      attempts: 1,
      failure: { status: 403, requiresVerification: true },
    },
    {
      name: "401 takes precedence over an earlier failure",
      results: [500, 401, 204],
      attempts: 2,
      failure: { status: 401, requiresVerification: true },
    },
  ])(
    "revokeOtherSessions when $name",
    async ({ results, attempts, failure }) => {
      const deletes: string[] = [];
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
        const url = String(input);
        if (init?.method === "DELETE") {
          const result = results[deletes.length];
          deletes.push(url);
          if (result instanceof Error) throw result;
          return new Response(null, { status: result });
        }
        if (url.endsWith("/api/my-account/sessions")) {
          return new Response(
            JSON.stringify({
              sessions: [
                { payload: { uid: "sess-other-1" }, isCurrent: false },
                { payload: { uid: "sess-current" }, isCurrent: true },
                { payload: { uid: "sess-other-2" }, isCurrent: false },
                { payload: { uid: "sess-other-3" }, isCurrent: false },
              ],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );
      const result = client.revokeOtherSessions();
      if (failure instanceof Error) {
        await expect(result).rejects.toBe(failure);
      } else if (failure) {
        await expect(result).rejects.toBeInstanceOf(LogtoAccountApiError);
        await expect(result).rejects.toMatchObject(failure);
      } else {
        await expect(result).resolves.toBeUndefined();
      }

      const expectedDeletes = [
        "https://auth.delino.test/api/my-account/sessions/sess-other-1?revokeGrantsTarget=all",
        "https://auth.delino.test/api/my-account/sessions/sess-other-2?revokeGrantsTarget=all",
        "https://auth.delino.test/api/my-account/sessions/sess-other-3?revokeGrantsTarget=all",
      ];
      expect(deletes).toEqual(expectedDeletes.slice(0, attempts));
    },
  );

  test("getSessions decodes nested signInContext metadata and payload.loginTs", async () => {
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account/sessions")) {
        return new Response(
          JSON.stringify({
            sessions: [
              {
                payload: {
                  uid: "uid-mac",
                  accountId: "user-1",
                  loginTs: 1_735_200_000,
                },
                lastSubmission: {
                  interactionEvent: "SignIn",
                  userId: "user-1",
                  signInContext: {
                    userAgent:
                      "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
                    ip: "203.0.113.42",
                    city: "Seoul",
                    country: "KR",
                  },
                },
                isCurrent: true,
              },
              {
                payload: {
                  uid: "uid-iphone",
                  accountId: "user-1",
                  loginTs: 1_735_100_000_000,
                },
                lastSubmission: {
                  interactionEvent: "SignIn",
                  userId: "user-1",
                  signInContext: {
                    userAgent:
                      "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1",
                    ip: "198.51.100.18",
                    country: "JP",
                  },
                },
                isCurrent: false,
              },
              {
                payload: {
                  uid: "uid-fallback",
                  accountId: "user-1",
                  iat: 1_735_000_000,
                },
                lastSubmission: null,
                isCurrent: false,
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/my-account/grants")) {
        return new Response(JSON.stringify({ grants: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(null, { status: 404 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    const result = await client.getSessions();

    expect(result.apiAvailable).toBe(true);
    expect(result.sessions).toEqual([
      {
        id: "uid-mac",
        device: {
          browser: SessionBrowser.Chrome,
          os: SessionOperatingSystem.MacOS,
        },
        kind: SessionDeviceKind.Browser,
        location: "Seoul, KR",
        ip: "203.0.113.42",
        lastActiveAt: new Date(1_735_200_000 * 1000).toISOString(),
        current: true,
      },
      {
        id: "uid-iphone",
        device: {
          browser: SessionBrowser.Safari,
          os: SessionOperatingSystem.IPhone,
        },
        kind: SessionDeviceKind.Mobile,
        location: "JP",
        ip: "198.51.100.18",
        lastActiveAt: new Date(1_735_100_000_000).toISOString(),
        current: false,
      },
      {
        id: "uid-fallback",
        device: { browser: SessionBrowser.WebBrowser },
        kind: SessionDeviceKind.Browser,
        location: undefined,
        ip: undefined,
        lastActiveAt: new Date(1_735_000_000 * 1000).toISOString(),
        current: false,
      },
    ]);
  });

  const iosAgent = (device: string, tokens: string) =>
    `Mozilla/5.0 (${device}; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) ${tokens} Mobile/15E148 Safari/604.1`;
  const androidAgent = (tokens: string) =>
    `Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) ${tokens} Mobile Safari/537.36`;
  const desktopAgent = (platform: string, override = "") =>
    `Mozilla/5.0 (${platform}) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36${override ? ` ${override}` : ""}`;

  async function getDecodedSessions(userAgent: string) {
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const body = String(input).endsWith("/api/my-account/sessions")
        ? {
            sessions: [{ lastSubmission: { signInContext: { userAgent } } }],
          }
        : { grants: [] };
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    return (await client.getSessions()).sessions;
  }

  test.each([
    {
      browser: SessionBrowser.Chrome,
      os: SessionOperatingSystem.Android,
      userAgent: androidAgent("Chrome/131.0.0.0"),
    },
    {
      browser: SessionBrowser.Chrome,
      os: SessionOperatingSystem.IPhone,
      userAgent: iosAgent("iPhone", "CriOS/131.0.0.0"),
    },
    {
      browser: SessionBrowser.Chrome,
      os: SessionOperatingSystem.IPad,
      userAgent: iosAgent("iPad", "CriOS/131.0.0.0"),
    },
    {
      browser: SessionBrowser.Edge,
      os: SessionOperatingSystem.Android,
      userAgent: androidAgent("Chrome/131.0.0.0 EdgA/131.0.0.0"),
    },
    {
      browser: SessionBrowser.Edge,
      os: SessionOperatingSystem.IPhone,
      userAgent: iosAgent("iPhone", "EdgiOS/131.0.0.0 Version/17.0"),
    },
    {
      browser: SessionBrowser.Firefox,
      os: SessionOperatingSystem.Android,
      userAgent:
        "Mozilla/5.0 (Android 14; Mobile; rv:131.0) Gecko/131.0 Firefox/131.0",
    },
    {
      browser: SessionBrowser.Firefox,
      os: SessionOperatingSystem.IPhone,
      userAgent: iosAgent("iPhone", "FxiOS/131.0"),
    },
    {
      browser: SessionBrowser.Opera,
      os: SessionOperatingSystem.Android,
      userAgent: androidAgent("Chrome/120.0.0.0 OPR/85.0.0.0"),
    },
    {
      browser: SessionBrowser.Opera,
      os: SessionOperatingSystem.IPhone,
      userAgent: iosAgent("iPhone", "OPT/4.0.0"),
    },
    {
      browser: SessionBrowser.OperaMini,
      os: SessionOperatingSystem.Android,
      userAgent:
        "Opera/9.80 (Android 14; Opera Mini/78.0/123.456; U; en) Presto/2.12.423 Version/12.16",
    },
    {
      browser: SessionBrowser.SamsungInternet,
      os: SessionOperatingSystem.Android,
      userAgent: androidAgent("SamsungBrowser/25.0 Chrome/121.0.0.0"),
    },
    {
      browser: SessionBrowser.Safari,
      os: SessionOperatingSystem.IPad,
      userAgent: iosAgent("iPad", "Version/17.5"),
    },
    {
      browser: SessionBrowser.MobileBrowser,
      os: SessionOperatingSystem.Android,
      userAgent: "Dalvik/2.1.0 (Linux; U; Android 14)",
    },
  ])(
    "getSessions classifies a mobile session as $browser on $os",
    async ({ browser, os, userAgent }) => {
      const sessions = await getDecodedSessions(userAgent);

      expect(sessions).toEqual([
        expect.objectContaining({
          device: { browser, os },
          kind: SessionDeviceKind.Mobile,
        }),
      ]);
    },
  );

  test.each(
    [
      {
        name: "Linux",
        platform: "X11; Linux x86_64",
        os: SessionOperatingSystem.Linux,
      },
      {
        name: "Windows",
        platform: "Windows NT 10.0; Win64; x64",
        os: SessionOperatingSystem.Windows,
      },
      {
        name: "macOS",
        platform: "Macintosh; Intel Mac OS X 10_15_7",
        os: SessionOperatingSystem.MacOS,
      },
    ].flatMap(({ name, platform, os }) => [
      {
        platform: name,
        browser: SessionBrowser.Chrome,
        os,
        userAgent: desktopAgent(platform),
      },
      {
        platform: name,
        browser: SessionBrowser.Edge,
        os,
        userAgent: desktopAgent(platform, "Edg/131.0.0.0"),
      },
      {
        platform: name,
        browser: SessionBrowser.Opera,
        os,
        userAgent: desktopAgent(platform, "OPR/114.0.0.0"),
      },
    ]),
  )(
    "getSessions classifies a desktop session on $platform as $browser on $os",
    async ({ browser, os, userAgent }) => {
      const sessions = await getDecodedSessions(userAgent);

      expect(sessions).toEqual([
        expect.objectContaining({
          device: { browser, os },
          kind: SessionDeviceKind.Browser,
        }),
      ]);
    },
  );

  test("getSessions reads authorized application display names from grant.application.name", async () => {
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account/sessions")) {
        return new Response(JSON.stringify({ sessions: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/api/my-account/grants")) {
        return new Response(
          JSON.stringify({
            grants: [
              {
                id: "grant-1",
                expiresAt: 1_760_000_000_000,
                application: {
                  id: "app-cli-id",
                  name: "Delino CLI",
                },
                payload: {
                  jti: "grant-1",
                  kind: "Grant",
                  clientId: "app-cli-id",
                  accountId: "user-1",
                  iat: 1_735_200_000,
                  exp: 1_760_000_000,
                  openid: { scope: "openid profile offline_access" },
                },
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(null, { status: 404 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    const result = await client.getSessions();

    expect(result.authorizedApps).toEqual([
      {
        id: "grant-1",
        name: "Delino CLI",
        scopes: "openid profile offline_access",
        authorizedAt: new Date(1_735_200_000 * 1000).toISOString(),
      },
    ]);
  });

  test("getSessions leaves an unnamed grant without a fabricated name", async () => {
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account/sessions")) {
        return new Response(JSON.stringify({ sessions: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/api/my-account/grants")) {
        return new Response(
          JSON.stringify({
            grants: [
              {
                id: "grant-unnamed",
                payload: {
                  jti: "grant-unnamed",
                  openid: { scope: "openid profile" },
                },
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(null, { status: 404 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    const result = await client.getSessions();

    expect(result.authorizedApps).toHaveLength(1);
    expect(result.authorizedApps[0]?.name).toBeUndefined();
    expect(result.authorizedApps[0]?.scopes).toBe("openid profile");
  });

  test("getSecurity keeps a supplied passkey name and leaves an unnamed passkey without a fabricated name", async () => {
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account")) {
        return new Response(JSON.stringify({}), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/api/my-account/mfa-verifications")) {
        return new Response(
          JSON.stringify([
            {
              id: "passkey-unnamed",
              type: "WebAuthn",
              createdAt: "2026-01-14T00:00:00Z",
            },
            {
              id: "passkey-named",
              type: "WebAuthn",
              name: "Sample Passkey",
              createdAt: "2026-01-15T00:00:00Z",
            },
          ]),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/my-account/mfa-settings")) {
        return new Response(
          JSON.stringify({
            skipMfaOnSignIn: false,
            enabled: true,
            required: false,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(null, { status: 404 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    const result = await client.getSecurity();

    expect(result.passkeys.map((passkey) => passkey.id)).toEqual([
      "passkey-unnamed",
      "passkey-named",
    ]);
    expect(result.passkeys[0]?.name).toBeUndefined();
    expect(result.passkeys[1]?.name).toBe("Sample Passkey");
  });

  test.each([
    ["sessions", 403],
    ["sessions", 500],
    ["grants", 403],
    ["grants", 500],
  ] as const)(
    "getSessions marks apiAvailable false when only %s returns %i",
    async (failingResource, status) => {
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/my-account/sessions")) {
          if (failingResource === "sessions") {
            return new Response(JSON.stringify({ message: "failed" }), {
              status,
              headers: { "Content-Type": "application/json" },
            });
          }
          return new Response(
            JSON.stringify({
              sessions: [{ payload: { uid: "sess-1" }, isCurrent: true }],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.endsWith("/api/my-account/grants")) {
          if (failingResource === "grants") {
            return new Response(JSON.stringify({ message: "failed" }), {
              status,
              headers: { "Content-Type": "application/json" },
            });
          }
          return new Response(
            JSON.stringify({
              grants: [
                {
                  id: "grant-1",
                  application: { id: "app-1", name: "Delino CLI" },
                },
              ],
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );
      const result = await client.getSessions();

      expect(result).toEqual({
        apiAvailable: false,
        sessions: [],
        authorizedApps: [],
      });
    },
  );

  test.each([
    [401, true],
    [403, true],
    [500, false],
  ] as const)(
    "revokeOtherSessions throws LogtoAccountApiError when sessions read returns %i",
    async (status, requiresVerification) => {
      const calls: string[] = [];
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        calls.push(url);
        if (url.endsWith("/api/my-account/sessions")) {
          return new Response(JSON.stringify({ message: "failed" }), {
            status,
            headers: { "Content-Type": "application/json" },
          });
        }
        if (url.endsWith("/api/my-account/grants")) {
          return new Response(JSON.stringify({ grants: [] }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );

      let caught: unknown;
      try {
        await client.revokeOtherSessions();
      } catch (error) {
        caught = error;
      }

      expect(caught).toBeInstanceOf(LogtoAccountApiError);
      const apiError = caught as LogtoAccountApiError;
      expect(apiError.status).toBe(status);
      expect(apiError.requiresVerification).toBe(requiresVerification);
      expect(calls).toEqual([
        "https://auth.delino.test/api/my-account/sessions",
      ]);
    },
  );

  test.each([401, 403])(
    "getSecurity marks apiAvailable false when only mfa-verifications returns %i",
    async (mfaStatus) => {
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/my-account")) {
          return new Response(
            JSON.stringify({ hasPassword: true, identities: { github: {} } }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.endsWith("/api/my-account/mfa-verifications")) {
          return new Response(JSON.stringify({ message: "denied" }), {
            status: mfaStatus,
            headers: { "Content-Type": "application/json" },
          });
        }
        if (url.endsWith("/api/my-account/mfa-settings")) {
          return new Response(
            JSON.stringify({
              skipMfaOnSignIn: false,
              enabled: true,
              required: false,
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );
      const result = await client.getSecurity();

      expect(result).toEqual({
        apiAvailable: false,
        hasPassword: false,
        passkeys: [],
        mfaEnabled: false,
        connectedProviderCount: 0,
      });
    },
  );

  test.each([401, 403])(
    "getSecurity marks apiAvailable false when only mfa-settings returns %i",
    async (settingsStatus) => {
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/my-account")) {
          return new Response(
            JSON.stringify({ hasPassword: true, identities: { github: {} } }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.endsWith("/api/my-account/mfa-verifications")) {
          return new Response(
            JSON.stringify([
              { id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" },
            ]),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.endsWith("/api/my-account/mfa-settings")) {
          return new Response(JSON.stringify({ message: "denied" }), {
            status: settingsStatus,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );
      const result = await client.getSecurity();

      expect(result).toEqual({
        apiAvailable: false,
        hasPassword: false,
        passkeys: [],
        mfaEnabled: false,
        connectedProviderCount: 0,
      });
    },
  );

  test.each([
    {
      name: "optional skip overrides configured TOTP",
      mfas: [{ id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" }],
      settings: { skipMfaOnSignIn: true, enabled: false, required: false },
      expected: false,
    },
    {
      name: "skipMfaOnSignIn alone disables MFA even with TOTP",
      mfas: [{ id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" }],
      settings: { skipMfaOnSignIn: true },
      expected: false,
    },
    {
      name: "explicit enabled=false disables MFA even with TOTP",
      mfas: [{ id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" }],
      settings: { skipMfaOnSignIn: false, enabled: false, required: false },
      expected: false,
    },
    {
      name: "required=true overrides skipMfaOnSignIn and enabled=false",
      mfas: [{ id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" }],
      settings: { skipMfaOnSignIn: true, enabled: false, required: true },
      expected: true,
    },
    {
      name: "enabled=true without skip enables MFA",
      mfas: [{ id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" }],
      settings: { skipMfaOnSignIn: false, enabled: true, required: false },
      expected: true,
    },
    {
      name: "omitted enabled falls back to configured factor presence (present)",
      mfas: [{ id: "totp-1", type: "Totp", createdAt: "2026-01-01T00:00:00Z" }],
      settings: { skipMfaOnSignIn: false },
      expected: true,
    },
    {
      name: "omitted enabled falls back to configured factor presence (absent)",
      mfas: [],
      settings: { skipMfaOnSignIn: false },
      expected: false,
    },
  ])(
    "getSecurity derives mfaEnabled from /api/my-account/mfa-settings: $name",
    async ({ mfas, settings, expected }) => {
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/my-account")) {
          return new Response(
            JSON.stringify({ hasPassword: true, identities: {} }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (url.endsWith("/api/my-account/mfa-verifications")) {
          return new Response(JSON.stringify(mfas), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        if (url.endsWith("/api/my-account/mfa-settings")) {
          return new Response(JSON.stringify(settings), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );
      const result = await client.getSecurity();

      expect(result.apiAvailable).toBe(true);
      expect(result.mfaEnabled).toBe(expected);
      expect(result.mfaSettings).toEqual(settings);
    },
  );

  test.each([401, 403, 500])(
    "getConnections returns apiAvailable false without synthetic disconnected providers when /api/my-account returns %i",
    async (status) => {
      rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/my-account")) {
          return new Response(JSON.stringify({ message: "unavailable" }), {
            status,
            headers: { "Content-Type": "application/json" },
          });
        }
        if (url.endsWith("/api/my-account/mfa-verifications")) {
          return new Response(JSON.stringify([]), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(null, { status: 404 });
      });

      const client = createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      );
      const result = await client.getConnections();

      expect(result).toEqual({
        apiAvailable: false,
        providers: [],
        otherSignInMethodCount: 0,
      });
    },
  );

  test("getConnections labels linked accounts with available identity details", async () => {
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account")) {
        return new Response(
          JSON.stringify({
            identities: {
              github: { details: { name: "sampleName" } },
              google: { details: { username: "sampleGoogle" } },
              custom: { details: { username: "sampleCustom" } },
            },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/my-account/mfa-verifications")) {
        return new Response(JSON.stringify([]), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(null, { status: 404 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    const result = await client.getConnections();

    expect(result).toEqual({
      apiAvailable: true,
      providers: [
        {
          target: "github",
          name: "GitHub",
          connected: true,
          identityLabel: "sampleName",
        },
        {
          target: "google",
          name: "Google",
          connected: true,
          identityLabel: "sampleGoogle",
        },
        { target: "apple", name: "Apple", connected: false },
        {
          target: "custom",
          name: "Custom",
          connected: true,
          identityLabel: "sampleCustom",
        },
      ],
      otherSignInMethodCount: 0,
    });
  });
});
