// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  durationFromMs,
  DurationSchema,
  timestampFromMs,
  TimestampSchema,
} from "@bufbuild/protobuf/wkt";
import { describe, expect, test } from "@rstest/core";
import {
  GuestOs,
  OwnSandLinkState,
  Priority,
  RequestState,
  Role,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  CreateRunnerProfileRequestSchema,
  UpdateRunnerProfileRequestSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { RequestSchema, RunnerSchema } from "@delino/sandrun-protos/v1/work_pb";
import { Translator } from "delino-i18n";
import { WatchQueueEventKind } from "sandrun-sdk";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import {
  nextSetupStep,
  setupChecklistSteps,
  SetupStep,
} from "./components/setup.tsx";
import { AuthMode, DEFAULT_API_ORIGIN, readConsoleConfig } from "./config.ts";
import {
  formatDuration,
  formatQueueWait,
  formatSpan,
  queueWaitMs,
} from "./format.ts";
import {
  clearedTtlComparisonError,
  emptyProfileForm,
  formatDurationText,
  formFromProfile,
  MAX_LINUX_WORKSPACE_PARENT_SEGMENT_BYTES,
  MAX_MACOS_WORKSPACE_PATH_BYTES,
  MAX_MACOS_WORKSPACE_PARENT_SEGMENT_UTF16_UNITS,
  MAX_WORKSPACE_FINAL_SEGMENT_BYTES,
  parseProfileDurationDraft,
  updatedTtlErrors,
  parseProfileDurationFieldDraft,
  parseProfileResourceDraft,
  type ProfileErrors,
  type ProfileFormValues,
  localizeProfileErrors,
  devSessionLimitError,
  localizeDevSessionLimitError,
  profileErrors as profileErrorDescriptors,
  profileFromForm,
  profileUpdateMask,
  readNumberText,
  recheckedTtlErrors,
  SourceKind,
  workspacePathIssue,
} from "./forms.ts";
import {
  parseGitHubCallback,
  stripCallbackFromAddress,
} from "./github-callback.ts";
import {
  applyQueueEvent,
  initialQueueView,
  LiveState,
  QueueViewActionKind,
  waitingInQueueOrder,
} from "./queue.ts";
import {
  can,
  canDeleteDevSession,
  canManageMember,
  Permission,
} from "./roles.ts";
import { type Localizer, type MessageKey, sourceLocalizer } from "./i18n.ts";
import { parseRoute, RouteId, routePath } from "./router.tsx";

/** The profile form errors in the source language. */
function profileErrors(
  values: ProfileFormValues,
  saved?: Pick<ProfileFormValues, "guestOs" | "sourceKind" | "templateId">,
) {
  return localizeProfileErrors(
    profileErrorDescriptors(values, false, saved),
    sourceLocalizer,
  );
}

describe("configuration", () => {
  const malformedAuthorities = [
    "https://ap\ti.test",
    "https://ap\ni.test",
    "https://ap\ri.test",
    "https://@api.test",
    // The URL parser strips these trailing C0 controls, so the written
    // authority must reject them even after a colon with no port.
    "https://api.test:\u0000",
    "https://api.test:\u0001",
    "https://api.test:\u001f",
    "https://api.test:\u0001\u0001",
    "https://api.test\u0001",
    "https://[::1]:\u0001",
  ];
  const emptyPorts = [
    "https://api.test:",
    "https://api.test:/",
    "https://[::1]:",
  ];
  const authorityError =
    "must use an authority without @ or control characters";

  describe.each([false, true])("production=%s", (production) => {
    test.each([
      ["\u00a0https://api.example.test/\u00a0", "https://api.example.test"],
      ["\u00a0", DEFAULT_API_ORIGIN],
    ])("resolves API origin %j to %s", (value, origin) => {
      expect(
        readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production })
          .apiOrigin,
      ).toBe(origin);
    });

    test.each([
      [
        "\u00a0https://api.example.test/path\u00a0",
        "must be an origin without a path, query or fragment",
      ],
      ["https://api.exa\u00a0mple.test", "is not a valid URL"],
    ])("rejects API origin %j", (value, error) => {
      expect(() =>
        readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production }),
      ).toThrow(new Error(`PUBLIC_API_ORIGIN ${error}`));
    });

    test("normalizes a complete Logto registration and requests sandrun:use", () => {
      const config = readConsoleConfig(
        {
          PUBLIC_LOGTO_ENDPOINT: " https://login.example/ ",
          PUBLIC_LOGTO_APP_ID: " app ",
          PUBLIC_LOGTO_SCOPES: "read:example sandrun:use",
        },
        { production },
      );
      expect(config.apiOrigin).toBe(DEFAULT_API_ORIGIN);
      expect(DEFAULT_API_ORIGIN).toBe("https://sandrun.api.delino.io");
      expect(config.logto).toEqual({
        endpoint: "https://login.example",
        appId: "app",
        scopes: ["sandrun:use", "read:example"],
      });
    });

    test.each(malformedAuthorities)("rejects API origin %j", (value) => {
      expect(() =>
        readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production }),
      ).toThrow(new Error(`PUBLIC_API_ORIGIN ${authorityError}`));
    });

    test.each(emptyPorts)(
      "rejects API origin %j with an empty port",
      (value) => {
        expect(() =>
          readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production }),
        ).toThrow(
          new Error("PUBLIC_API_ORIGIN must specify a port after the colon"),
        );
      },
    );

    test.each(emptyPorts)(
      "rejects Logto endpoint %j with an empty port",
      (value) => {
        expect(() =>
          readConsoleConfig({ PUBLIC_LOGTO_ENDPOINT: value }, { production }),
        ).toThrow(
          new Error(
            "PUBLIC_LOGTO_ENDPOINT must specify a port after the colon",
          ),
        );
      },
    );

    test.each(["https://api.test:8443", "https://api.test:8443/"])(
      "keeps the explicit port of API origin %j",
      (value) => {
        expect(
          readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production })
            .apiOrigin,
        ).toBe("https://api.test:8443");
      },
    );

    describe.each([undefined, "", "   ", "app"])("app ID %j", (appId) => {
      test.each(malformedAuthorities)("rejects Logto authority %j", (value) => {
        expect(() =>
          readConsoleConfig(
            { PUBLIC_LOGTO_ENDPOINT: value, PUBLIC_LOGTO_APP_ID: appId },
            { production },
          ),
        ).toThrow(new Error(`PUBLIC_LOGTO_ENDPOINT ${authorityError}`));
      });

      test.each([
        ["not-a-url", "is not a valid URL"],
        [
          "https://login.example/path",
          "must be an origin without a path, query or fragment",
        ],
      ])("rejects Logto endpoint %j", (endpoint, error) => {
        expect(() =>
          readConsoleConfig(
            { PUBLIC_LOGTO_ENDPOINT: endpoint, PUBLIC_LOGTO_APP_ID: appId },
            { production },
          ),
        ).toThrow(`PUBLIC_LOGTO_ENDPOINT ${error}`);
      });
    });

    test.each([undefined, "", "   "])(
      "leaves sign-in unconfigured with a valid endpoint and app ID %j",
      (appId) => {
        expect(
          readConsoleConfig(
            {
              PUBLIC_LOGTO_ENDPOINT: "https://login.example",
              PUBLIC_LOGTO_APP_ID: appId,
            },
            { production },
          ).logto,
        ).toBeUndefined();
      },
    );

    test.each([undefined, "", "   "])(
      "leaves sign-in unconfigured with an app ID and endpoint %j",
      (endpoint) => {
        expect(
          readConsoleConfig(
            { PUBLIC_LOGTO_ENDPOINT: endpoint, PUBLIC_LOGTO_APP_ID: "app" },
            { production },
          ).logto,
        ).toBeUndefined();
      },
    );
  });

  const pathError = "must be an origin without a path, query or fragment";

  test.each([
    ["https://api.test\\v1\\..", pathError],
    ["https://api.test\\", pathError],
    ["https:///api.test/v1/..", pathError],
    ["https:api.test/v1/..", pathError],
    ["https:/api.test/v1/..", pathError],
    ["https:////api.test/v1/..", pathError],
    ["https://api.test/v1/..", pathError],
    ["https://api.test/v1", pathError],
    ["https://api.test?x", pathError],
    ["https://api.test?", pathError],
    ["https://api.test#x", pathError],
    ["https://api.test#", pathError],
    ["https://u:p@api.test", "must not contain credentials"],
    ["ftp://api.test", "must use http or https"],
    ["nope", "is not a valid URL"],
  ])("rejects %s for both configured origins", (value, error) => {
    expect(() =>
      readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production: false }),
    ).toThrow(`PUBLIC_API_ORIGIN ${error}`);
    expect(() =>
      readConsoleConfig(
        { PUBLIC_LOGTO_ENDPOINT: value, PUBLIC_LOGTO_APP_ID: "app" },
        { production: false },
      ),
    ).toThrow(`PUBLIC_LOGTO_ENDPOINT ${error}`);
  });

  test.each([
    ["https://api.test", "https://api.test"],
    ["https://api.test/", "https://api.test"],
    ["http://localhost:8080", "http://localhost:8080"],
    [" \thttp://[::1]:18400/ \n", "http://[::1]:18400"],
    ["http://[::1]", "http://[::1]"],
    ["HTTPS://api.test", "https://api.test"],
    [" https://api.test/ ", "https://api.test"],
  ])("normalizes %j to a bare origin", (value, origin) => {
    const config = readConsoleConfig(
      {
        PUBLIC_API_ORIGIN: value,
        PUBLIC_LOGTO_ENDPOINT: value,
        PUBLIC_LOGTO_APP_ID: "app",
      },
      { production: false },
    );
    expect(config.apiOrigin).toBe(origin);
    expect(config.logto?.endpoint).toBe(origin);
  });

  test.each(["", "   ", "\t\n"])(
    "uses defaults for the blank value %j",
    (value) => {
      const config = readConsoleConfig(
        {
          PUBLIC_API_ORIGIN: value,
          PUBLIC_LOGTO_ENDPOINT: value,
          PUBLIC_LOGTO_APP_ID: "app",
        },
        { production: false },
      );
      expect(config.apiOrigin).toBe(DEFAULT_API_ORIGIN);
      expect(config.logto).toBeUndefined();
    },
  );

  test("gives the mock flag precedence over an invalid Logto endpoint", () => {
    const env = {
      PUBLIC_SANDRUN_MOCK_API: " true ",
      PUBLIC_LOGTO_ENDPOINT: "not-a-url",
      PUBLIC_LOGTO_APP_ID: "app",
    };
    expect(() => readConsoleConfig(env, { production: true })).toThrow(
      "PUBLIC_SANDRUN_MOCK_API must not be set for a production build",
    );
    expect(readConsoleConfig(env, { production: false })).toMatchObject({
      authMode: AuthMode.Mock,
      logto: undefined,
    });
  });

  test("shows sign-in as not configured without a Logto registration", () => {
    expect(readConsoleConfig({}, { production: true }).logto).toBeUndefined();
  });
});

describe("router", () => {
  test("parses every route of the contract", () => {
    const org = "o1";
    expect(parseRoute("/").id).toBe(RouteId.Organizations);
    expect(parseRoute("/invitations/accept").id).toBe(RouteId.Invitation);
    expect(parseRoute("/github/setup").id).toBe(RouteId.GitHubSetup);
    expect(parseRoute("/callback").id).toBe(RouteId.Callback);
    expect(parseRoute(`/orgs/${org}`)).toEqual({
      id: RouteId.Overview,
      organizationId: org,
    });
    for (const id of [
      RouteId.Requests,
      RouteId.Runners,
      RouteId.Profiles,
      RouteId.Integrations,
      RouteId.Members,
      RouteId.DevSessions,
      RouteId.ApiKeys,
      RouteId.Audit,
      RouteId.Settings,
    ] as const) {
      const path = routePath({ id, organizationId: org });
      expect(path).toBe(`/orgs/${org}/${id}`);
      expect(parseRoute(path)).toEqual({ id, organizationId: org });
    }
    expect(parseRoute("/orgs/o1/constructor").id).toBe(RouteId.NotFound);
    expect(parseRoute("/orgs/%/requests").id).toBe(RouteId.NotFound);
  });

  test("does not take a later segment as an empty organization ID", () => {
    for (const path of [
      "/orgs//requests",
      "/orgs//members",
      "/orgs//abc",
      "/orgs//",
    ]) {
      expect(parseRoute(path)).toEqual({ id: RouteId.NotFound });
    }
    // Empty segments after a nonempty organization ID are still ignored.
    expect(parseRoute("/orgs/abc/")).toEqual({
      id: RouteId.Overview,
      organizationId: "abc",
    });
    expect(parseRoute("/orgs/abc//members")).toEqual({
      id: RouteId.Members,
      organizationId: "abc",
    });
  });
});

describe("roles", () => {
  test("follows the authorization matrix", () => {
    expect(can(Role.MEMBER, Permission.ReadOrganization)).toBe(true);
    expect(can(Role.MEMBER, Permission.ManageOwnApiKeys)).toBe(true);
    expect(can(Role.MEMBER, Permission.ManageIntegrations)).toBe(false);
    expect(can(Role.MEMBER, Permission.ChangeSettings)).toBe(false);
    expect(can(Role.ADMIN, Permission.ManageRunnerProfiles)).toBe(true);
    expect(can(Role.ADMIN, Permission.DeleteOrganization)).toBe(false);
    expect(can(Role.OWNER, Permission.TransferOwnership)).toBe(true);
    expect(can(Role.OWNER, Permission.LeaveOrganization)).toBe(false);
    expect(can(undefined, Permission.ReadOrganization)).toBe(false);
  });

  test("lets the session owner and admins delete a dev session", () => {
    const session = { ownerUserId: "u1" };
    expect(canDeleteDevSession(Role.MEMBER, "u1", session)).toBe(true);
    expect(canDeleteDevSession(Role.MEMBER, "u2", session)).toBe(false);
    expect(canDeleteDevSession(Role.ADMIN, "u2", session)).toBe(true);
    expect(canDeleteDevSession(Role.OWNER, "u2", session)).toBe(true);
  });

  test("an admin cannot manage the owner or itself", () => {
    expect(
      canManageMember(Role.ADMIN, "a", { userId: "o", role: Role.OWNER }),
    ).toBe(false);
    expect(
      canManageMember(Role.ADMIN, "a", { userId: "a", role: Role.ADMIN }),
    ).toBe(false);
    expect(
      canManageMember(Role.ADMIN, "a", { userId: "m", role: Role.MEMBER }),
    ).toBe(true);
  });
});

describe("dev session limit", () => {
  test.each([1, 2_147_483_647])("accepts %s and a cleared field", (value) => {
    expect(devSessionLimitError(value)).toBeUndefined();
    expect(devSessionLimitError(null)).toBeUndefined();
  });

  test.each([0, -1, 1.5, 2_147_483_648, Number.NaN])(
    "rejects %s with the inclusive range",
    (value) => {
      const error = devSessionLimitError(value);
      expect(error).toEqual([
        "settings.devSessionLimit.invalid",
        { max: 2_147_483_647 },
      ]);
      expect(localizeDevSessionLimitError(error!, sourceLocalizer)).toBe(
        "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.",
      );
    },
  );

  test("formats the maximum for the selected language", () => {
    const error = devSessionLimitError(0)!;
    const t = (_key: string, values?: Record<string, string | number>) =>
      String(values?.max);
    expect(
      localizeDevSessionLimitError(error, { lang: "de", t: t as never }),
    ).toBe("2.147.483.647");
    expect(
      localizeDevSessionLimitError(error, { lang: "ko", t: t as never }),
    ).toBe("2,147,483,647");
  });
});

describe("runner profile form", () => {
  const windowsTemplateId = "0193a000-0000-7000-8000-0000000000ca";
  /**
   * The field errors without the Windows guest OS rejection. The workspace
   * path rules of a legacy Windows profile still apply while its form is open.
   */
  const withoutGuestOsError = (
    values: Parameters<typeof profileErrors>[0],
  ): Record<string, unknown> =>
    Object.fromEntries(
      Object.entries(profileErrors(values)).filter(
        ([field]) => field !== "guestOs",
      ),
    );

  test.each([
    ["", null],
    ["0.000", 0],
    ["-1.5", -1.5],
    ["1", 1],
    ["001.000", 1],
    ["1.024e+3", 1024],
    [".1E1", 1],
    ["1677721600e-2", 16777216],
    ["1.5", NaN],
    ["1.0000000000000001", NaN],
    ["16777216.000000001", NaN],
    ["1048576.0000000001", NaN],
    ["10000000000000001e-16", NaN],
    ["1e-400", NaN],
  ])("parses the exact whole resource draft %j", (draft, expected) => {
    expect(parseProfileResourceDraft(draft)).toBe(expected);
  });

  test.each([
    ["", 60_000, null],
    ["1", 60_000, 1],
    ["1.001", 60_000, 1.001],
    ["1001e-3", 60_000, 1.001],
    ["0.001", 3_600_000, 0.001],
    ["-1.5", 60_000, -1.5],
    ["1e400", 60_000, Infinity],
  ])(
    "keeps the whole millisecond duration draft %j",
    (draft, unitMs, expected) => {
      expect(parseProfileDurationDraft(draft, unitMs)).toBe(expected);
    },
  );

  test.each([
    // Saved values whose displayed minutes or hours have no terminating decimal.
    [1, 60_000],
    [1000, 60_000],
    [1, 3_600_000],
    [1000, 3_600_000],
    [1500, 3_600_000],
    [1001, 60_000],
  ])(
    "restores the displayed text of a saved %i ms duration in %i ms units",
    (savedMs, unitMs) => {
      const saved = savedMs / unitMs;
      const draft = String(saved);
      // Without the saved value the draft is a fractional millisecond.
      expect(
        Number.isInteger(parseProfileDurationDraft(draft, unitMs)! * unitMs),
      ).toBe(false);
      expect(parseProfileDurationFieldDraft(draft, unitMs, saved)).toBe(saved);
      expect(
        profileUpdateMask(
          { ...emptyProfileForm(), idleTtlMinutes: saved },
          {
            ...emptyProfileForm(),
            idleTtlMinutes: parseProfileDurationFieldDraft(
              draft,
              unitMs,
              saved,
            ),
          },
        ).paths,
      ).toEqual([]);
    },
  );

  test.each([
    ["", 60_000, 1 / 60_000],
    ["1", 60_000, null],
    ["1", 60_000, 2],
    ["0.0000166", 60_000, 1 / 60_000],
    // Distinct decimals that Number rounds to the saved value.
    ["1.0000000000000001", 60_000, 1],
    ["1.00000000000000000001", 3_600_000, 1],
    ["0.0166833333333333350000001", 60_000, 1001 / 60_000],
  ])(
    "parses the changed duration draft %j like a new draft",
    (draft, unitMs, saved) => {
      expect(parseProfileDurationFieldDraft(draft, unitMs, saved)).toBe(
        parseProfileDurationDraft(draft, unitMs),
      );
    },
  );

  test.each([
    ["1.0010000000000001", 60_000],
    ["1.00000000000000000001", 60_000],
    ["1.0000000000000001", 3_600_000],
    ["0.0000166", 60_000],
    ["1001000000000000001e-18", 60_000],
  ])("marks the fractional millisecond duration draft %j", (draft, unitMs) => {
    const value = parseProfileDurationDraft(draft, unitMs)!;
    expect(Number.isInteger(value * unitMs)).toBe(false);
    expect(
      profileErrors({
        ...emptyProfileForm(),
        name: "linux-build",
        maxTtlHours: 100,
        idleTtlMinutes: unitMs === 60_000 ? value : 1,
        ...(unitMs === 3_600_000 && { maxTtlHours: value }),
      }),
    ).toMatchObject({
      [unitMs === 60_000 ? "idleTtlMinutes" : "maxTtlHours"]:
        "Enter a duration in whole milliseconds.",
    });
  });

  describe.each([60_000, 3_600_000])(
    "the duration draft exponent cutoff in %i ms units",
    (unitMs) => {
      const zeros = (count: number) => "0".repeat(count);

      test.each([
        // Fractions of a millisecond on either side of the former cutoff.
        ["1.5e-999"],
        ["1.5e-1000"],
        ["1.5e-1001"],
        ["1e-1001"],
        ["1e-99999999999"],
        ["1e-" + "9".repeat(400)],
        [`0.${zeros(1000)}1`],
        [`0.${zeros(1100)}1`],
        // A long fraction part that moves the exponent across the cutoff.
        [`1.${zeros(1100)}1`],
        [`1.${zeros(1100)}1e-1001`],
        // Ten fraction digits are never a whole number of milliseconds here.
        ["1.0000000001e-1001"],
        ["12345.6789e-1000"],
      ])("marks the fractional millisecond draft %#", (draft) => {
        const value = parseProfileDurationDraft(draft, unitMs)!;
        expect(Number.isFinite(value)).toBe(true);
        expect(Number.isInteger(value * unitMs)).toBe(false);
        expect(value).toBeGreaterThan(0);
      });

      test.each([["1e-1001"], ["1.5e-1001"]])(
        "marks %j as half a millisecond, not as zero",
        (draft) => {
          expect(
            parseProfileDurationDraft(draft, unitMs)! * unitMs,
          ).toBeCloseTo(0.5, 6);
        },
      );

      test.each([
        // Whole milliseconds, with and without trailing zeros, beyond the
        // former cutoff.
        [`1${zeros(1001)}e-1001`, 1],
        [`1${zeros(1001)}.${zeros(1001)}e-1001`, 1],
        [`0.${zeros(1100)}e1001`, 0],
        [`0${zeros(1100)}`, 0],
        [`0e-1001`, 0],
        [`5${zeros(1500)}e-1500`, 5],
        // A value that overflows Number stays Infinity for the range check.
        ["1e1001", Infinity],
        [`1.${zeros(1100)}1e1001`, Infinity],
        ["0e-99999999999", 0],
      ])("keeps the whole millisecond draft %#", (draft, expected) => {
        expect(parseProfileDurationDraft(draft, unitMs)).toBe(expected);
      });
    },
  );

  test.each([
    // One minute is 60000 = 2^5 * 3 * 5^4 ms and one hour is
    // 3600000 = 2^7 * 3^2 * 5^5 ms, so the digits decide the exact scale.
    ["1.0001", 60_000, true], // 60006 ms
    ["1.00001", 60_000, false], // 60000.6 ms
    ["0.00001", 60_000, false], // 0.6 ms
    ["0.0016", 60_000, true], // 96 ms
    ["0.0000166", 60_000, false],
    ["1.00001e-1000", 60_000, false],
    ["1e-1000", 3_600_000, false],
    ["0.00001", 3_600_000, true], // 36 ms
    ["0.00032", 3_600_000, true], // 1152 ms
    ["0.000001", 3_600_000, false], // 3.6 ms
    ["0.000008", 3_600_000, false], // 28.8 ms
    [`1${"0".repeat(1002)}e-1002`, 60_000, true],
  ])(
    "decides whether the draft %j in %i ms units is whole",
    (draft, unitMs, whole) => {
      const value = parseProfileDurationDraft(draft, unitMs)!;
      expect(Number.isInteger(value * unitMs)).toBe(whole);
      if (whole) expect(value).toBe(Number(draft));
    },
  );

  test("checks a long duration draft in linear time", () => {
    const length = 200_000;
    const started = performance.now();
    expect(
      parseProfileDurationDraft(`1.${"0".repeat(length)}1`, 60_000),
    ).not.toBe(1);
    expect(parseProfileDurationDraft(`1.${"0".repeat(length)}`, 60_000)).toBe(
      1,
    );
    expect(
      parseProfileDurationDraft(`${"0".repeat(length)}1e-${length}`, 60_000),
    ).not.toBe(Number(`1e-${length}`));
    expect(performance.now() - started).toBeLessThan(2000);
  });

  test.each([
    ["en", "1.5", "1.5"],
    ["en", " 1.5 ", "1.5"],
    ["en", "1.000", "1.000"],
    ["en", "-1.5", "-1.5"],
    ["en", ".5", ".5"],
    ["en", "1001e-3", "1001e-3"],
    ["ko", "1.5", "1.5"],
    ["ja", "1.5", "1.5"],
    ["zh-Hans", "1.5", "1.5"],
    ["de", "1,5", "1.5"],
    ["de", "1.5", "1.5"],
    ["de", "0.005", "0.005"],
    ["de", "1,000", "1.000"],
    ["de", "1,5e-1000", "1.5e-1000"],
    ["es", "1,5", "1.5"],
    ["fr", "1,5", "1.5"],
    // A period does not group thousands in French.
    ["fr", "1.000", "1.000"],
    ["pt-BR", "1,5", "1.5"],
  ])("reads the number text in %s: %j", (lang, text, expected) => {
    expect(readNumberText(text, lang)).toBe(expected);
  });

  test.each([
    ["en", "e"],
    ["en", "-"],
    ["en", "."],
    ["en", " "],
    ["en", "1,5"],
    ["en", "1,000"],
    ["en", "1h"],
    ["en", "0x10"],
    ["en", "Infinity"],
    ["ko", "1,5"],
    // Periods that can mean thousands in a decimal comma language.
    ["de", "1.000"],
    ["de", "12.345.678"],
    ["es", "1.000"],
    ["pt-BR", "1.000"],
    ["de", "1.000,5"],
    ["de", "1,000.5"],
    ["de", "1,5,0"],
    ["fr", "1 000"],
    ["de", ","],
  ])("rejects the number text in %s: %j", (lang, text) => {
    expect(readNumberText(text, lang)).toBeUndefined();
  });

  test("keeps only an empty number text empty", () => {
    for (const lang of ["en", "de"]) {
      expect(readNumberText("", lang)).toBe("");
    }
  });

  test.each(["de", "fr"])(
    "reads a resource decimal comma in %s as a fraction",
    (lang) => {
      const draft = readNumberText("1,5", lang);
      expect(draft).toBe("1.5");
      expect(parseProfileResourceDraft(draft!)).toBeNaN();
    },
  );

  test.each(["en", "ko", "es", "fr", "de", "pt-BR"])(
    "reads the duration text that it shows in %s as the saved value",
    (lang) => {
      expect(formatDurationText(null, lang)).toBe("");
      // 1 ms and 1001 ms in hours and minutes have long decimals, and very
      // small values use an exponent.
      for (const value of [1.5, 1.001, 1 / 60_000, 1 / 3_600_000, 1e-7, 30]) {
        const shown = formatDurationText(value, lang);
        const draft = readNumberText(shown, lang);
        expect(draft).toBe(String(value));
        expect(parseProfileDurationFieldDraft(draft!, 3_600_000, value)).toBe(
          value,
        );
      }
    },
  );

  test("formats the resource maxima for the selected language", () => {
    const form = {
      ...emptyProfileForm(),
      name: "linux-build",
      vcpuCount: 1025,
      memoryMib: 16_777_217,
      diskGib: 1_048_577,
    };
    const errors = profileErrorDescriptors(form);
    // Echo the interpolated values so that only the formatting is observed.
    const t = (_key: string, values?: Record<string, string | number>) =>
      String(values?.max);
    expect(
      localizeProfileErrors(errors, { lang: "de", t: t as never }),
    ).toEqual({
      vcpuCount: "1.024",
      memoryMib: "16.777.216",
      diskGib: "1.048.576",
    });
    expect(
      localizeProfileErrors(errors, { lang: "en", t: t as never }),
    ).toEqual({
      vcpuCount: "1,024",
      memoryMib: "16,777,216",
      diskGib: "1,048,576",
    });
    // The stored validation results keep the numbers.
    expect(errors.vcpuCount).toEqual([
      "profiles.form.vcpuRange",
      { max: 1024 },
    ]);
  });

  test("formats the workspace path byte limit for the selected language", () => {
    const german: Localizer = {
      lang: "de",
      t: (() => {
        const translator = new Translator<MessageKey>("de", de, en);
        return (key, values) => translator.t(key, values);
      })(),
    };
    const workspacePathError = (
      guestOs: GuestOs,
      workspacePath: string,
      localizer: Localizer,
    ) =>
      localizeProfileErrors(
        { workspacePath: workspacePathIssue(guestOs, workspacePath) },
        localizer,
      ).workspacePath;

    // 1,025 and 960 bytes, one over the limit of the guest OS.
    const linux = "/" + "a".repeat(1024);
    const windows = "C:\\" + "a".repeat(1022);
    const macos = "/" + "a".repeat(959);
    for (const [guestOs, path, germanLimit, englishLimit] of [
      [GuestOs.LINUX, linux, "1.024", "1,024"],
      [GuestOs.WINDOWS, windows, "1.024", "1,024"],
      [GuestOs.MACOS, macos, "959", "959"],
    ] as const) {
      expect(workspacePathError(guestOs, path, german)).toBe(
        `Verwenden Sie einen Arbeitsbereichspfad mit höchstens ${germanLimit} UTF-8-Bytes.`,
      );
      expect(workspacePathError(guestOs, path, sourceLocalizer)).toBe(
        `Use a workspace path of at most ${englishLimit} UTF-8 bytes.`,
      );
    }
  });

  test.each([
    {
      field: "vcpuCount",
      max: 1024,
      oversized: 3_000_000_000,
      requiredMessage: "Enter at least 1 vCPU.",
      rangeMessage: "Enter a whole number of vCPUs from 1 to 1,024.",
    },
    {
      field: "memoryMib",
      max: 16_777_216,
      oversized: 1e19,
      requiredMessage: "Enter the memory in MiB.",
      rangeMessage: "Enter a whole number of MiB from 1 to 16,777,216.",
    },
    {
      field: "diskGib",
      max: 1_048_576,
      oversized: 1e19,
      requiredMessage: "Enter the disk size in GiB.",
      rangeMessage: "Enter a whole number of GiB from 1 to 1,048,576.",
    },
  ] as const)(
    "validates whole numbers and limits for $field",
    ({ field, max, oversized, requiredMessage, rangeMessage }) => {
      const form = { ...emptyProfileForm(), name: "linux-build" };
      for (const value of [null, 0, -1]) {
        expect(profileErrors({ ...form, [field]: value })).toEqual({
          [field]: requiredMessage,
        });
      }
      for (const value of [1.5, max + 1, oversized]) {
        expect(profileErrors({ ...form, [field]: value })).toEqual({
          [field]: rangeMessage,
        });
      }
      for (const value of [1, max]) {
        expect(profileErrors({ ...form, [field]: value })).toEqual({});
      }
    },
  );

  test.each([
    ["linux-build", true],
    ["a", true],
    ["a".repeat(40), true],
    ["-linux", false],
    ["linux-", false],
    ["linux--build", false],
    ["Linux", false],
    ["", false],
    ["a".repeat(41), false],
  ])(
    "checks the runner profile name %j against the stated rule",
    (name, ok) => {
      const message =
        "Use 1 to 40 lowercase letters (a–z), digits and single hyphens. The name must start and end with a letter or digit, for example linux-build.";
      expect(profileErrors({ ...emptyProfileForm(), name })).toEqual(
        ok ? {} : { name: message },
      );
    },
  );

  test("clears the idle TTL comparison error when the maximum TTL is corrected", () => {
    const form = {
      ...emptyProfileForm(),
      name: "linux-build",
      idleTtlMinutes: 60,
      maxTtlHours: 0.5,
    };
    const errors = profileErrorDescriptors(form);
    expect(errors.idleTtlMinutes?.[0]).toBe("profiles.form.idleTtlTooLong");
    // A still-invalid combination keeps the error object as it is.
    expect(
      clearedTtlComparisonError(errors, { ...form, maxTtlHours: 0.75 }),
    ).toBe(errors);
    const corrected = clearedTtlComparisonError(
      { ...errors, name: ["profiles.form.nameInvalid", { example: "x" }] },
      { ...form, maxTtlHours: 2 },
    );
    expect(corrected.idleTtlMinutes).toBeUndefined();
    // Unrelated errors stay.
    expect(corrected.name).toEqual([
      "profiles.form.nameInvalid",
      { example: "x" },
    ]);
    // The error stays while the maximum TTL is still invalid, for example
    // when a half-typed draft is empty or zero.
    for (const maxTtlHours of [null, 0, 200]) {
      expect(clearedTtlComparisonError(errors, { ...form, maxTtlHours })).toBe(
        errors,
      );
    }
  });

  test("updates the idle TTL comparison message when a maximum TTL is added or removed", () => {
    const form = {
      ...emptyProfileForm(),
      name: "linux-build",
      workloadKind: WorkloadKind.DEV_SESSION,
      workspacePath: "/work",
      idleTtlMinutes: 10081,
      maxTtlHours: null,
    };
    const withoutMax = profileErrorDescriptors(form);
    expect(withoutMax.idleTtlMinutes?.[0]).toBe(
      "profiles.form.idleTtlTooLongWithoutMaxTtl",
    );
    const added = clearedTtlComparisonError(withoutMax, {
      ...form,
      maxTtlHours: 1,
    });
    expect(added.idleTtlMinutes?.[0]).toBe("profiles.form.idleTtlTooLong");
    const removed = clearedTtlComparisonError(added, form);
    expect(removed.idleTtlMinutes?.[0]).toBe(
      "profiles.form.idleTtlTooLongWithoutMaxTtl",
    );
    expect(
      updatedTtlErrors(withoutMax, "maxTtlHours", {
        ...form,
        maxTtlHours: 1,
      }).idleTtlMinutes?.[0],
    ).toBe("profiles.form.idleTtlTooLong");
    expect(
      updatedTtlErrors(added, "maxTtlHours", form).idleTtlMinutes?.[0],
    ).toBe("profiles.form.idleTtlTooLongWithoutMaxTtl");

    // A still-applicable message keeps the existing error object.
    const withMax = profileErrorDescriptors({
      ...form,
      idleTtlMinutes: 100,
      maxTtlHours: 1,
    });
    expect(
      clearedTtlComparisonError(withMax, {
        ...form,
        idleTtlMinutes: 100,
        maxTtlHours: 0.5,
      }),
    ).toBe(withMax);
  });

  test("keeps an idle TTL comparison error while an edited idle TTL still exceeds the maximum", () => {
    const form = {
      ...emptyProfileForm(),
      name: "linux-build",
      idleTtlMinutes: 100,
      maxTtlHours: 1,
    };
    const errors = profileErrorDescriptors(form);
    expect(
      updatedTtlErrors(errors, "idleTtlMinutes", {
        ...form,
        idleTtlMinutes: 61,
      }),
    ).toEqual(errors);
    expect(
      updatedTtlErrors(errors, "idleTtlMinutes", {
        ...form,
        idleTtlMinutes: 60,
      }).idleTtlMinutes,
    ).toBeUndefined();
    expect(
      updatedTtlErrors(
        { idleTtlMinutes: ["profiles.form.idleTtlRequired"] },
        "idleTtlMinutes",
        { ...form, idleTtlMinutes: 60 },
      ).idleTtlMinutes,
    ).toBeUndefined();
  });

  test("restores the idle TTL comparison error after a typed idle TTL passes through a valid value", () => {
    const form = {
      ...emptyProfileForm(),
      name: "linux-build",
      idleTtlMinutes: 90,
      maxTtlHours: 1,
    };
    const errors = profileErrorDescriptors(form);
    expect(errors.idleTtlMinutes?.[0]).toBe("profiles.form.idleTtlTooLong");

    // Replacing 90 with 80 types 8 first, which fits the maximum.
    const intermediate = updatedTtlErrors(errors, "idleTtlMinutes", {
      ...form,
      idleTtlMinutes: 8,
    });
    expect(intermediate.idleTtlMinutes).toBeUndefined();
    const invalidAgain = updatedTtlErrors(intermediate, "idleTtlMinutes", {
      ...form,
      idleTtlMinutes: 80,
    });
    expect(invalidAgain.idleTtlMinutes).toEqual([
      "profiles.form.idleTtlTooLong",
    ]);

    // Changing the maximum TTL updates the comparison without another save.
    const corrected = updatedTtlErrors(invalidAgain, "maxTtlHours", {
      ...form,
      idleTtlMinutes: 80,
      maxTtlHours: 2,
    });
    expect(corrected.idleTtlMinutes).toBeUndefined();
    expect(
      updatedTtlErrors(corrected, "maxTtlHours", {
        ...form,
        idleTtlMinutes: 80,
        maxTtlHours: 1,
      }).idleTtlMinutes,
    ).toEqual(["profiles.form.idleTtlTooLong"]);
  });

  test("leaves other idle TTL errors when a TTL field changes", () => {
    const form = { ...emptyProfileForm(), name: "linux-build", maxTtlHours: 1 };
    for (const error of [
      ["profiles.form.idleTtlRequired"],
      ["profiles.form.wholeMilliseconds"],
    ] satisfies NonNullable<ProfileErrors["idleTtlMinutes"]>[]) {
      const errors = { idleTtlMinutes: error };
      expect(
        clearedTtlComparisonError(errors, { ...form, idleTtlMinutes: 30 }),
      ).toBe(errors);
    }
    const none = {};
    expect(clearedTtlComparisonError(none, form)).toBe(none);
  });

  test("compares the idle TTL only when both TTLs are valid", () => {
    const form = { ...emptyProfileForm(), name: "linux-build", maxTtlHours: 1 };
    expect(profileErrors({ ...form, idleTtlMinutes: 61 })).toEqual({
      idleTtlMinutes: "The idle TTL must not be longer than the maximum TTL.",
    });
    for (const idleTtlMinutes of [59.5, 60]) {
      expect(profileErrors({ ...form, idleTtlMinutes })).toEqual({});
    }
    for (const maxTtlHours of [null, 0, -1, 1.0000001, 200]) {
      expect(
        profileErrors({ ...form, maxTtlHours, idleTtlMinutes: 1_000_000 }),
      ).toEqual({
        maxTtlHours: expect.any(String),
      });
    }
    expect(profileErrors({ ...form, idleTtlMinutes: null })).toEqual({
      idleTtlMinutes: "Enter an idle TTL greater than zero.",
    });
    expect(
      profileErrors({
        ...form,
        idleTtlMinutes: 1 / 60_000,
        maxTtlHours: 1 / 3_600_000,
      }),
    ).toEqual({});
  });

  test.each([
    ["idleTtlMinutes", "idleTtl", "idle_ttl", 1.001, 60_060],
    ["maxTtlHours", "maxTtl", "max_ttl", 1.001, 3_603_600],
    ["maxQueueWaitMinutes", "maxQueueWait", "max_queue_wait", 1.001, 60_060],
    ["idleTtlMinutes", "idleTtl", "idle_ttl", 1, 60_000],
  ] as const)(
    "serializes whole milliseconds for %s",
    (field, duration, maskPath, value, ms) => {
      const form = {
        ...emptyProfileForm(),
        name: "linux-build",
        [field]: value,
      };
      expect(profileErrors(form)).toEqual({});
      const profile = profileFromForm(form);
      const createRequest = create(CreateRunnerProfileRequestSchema, {
        profile,
      });
      const updateRequest = create(UpdateRunnerProfileRequestSchema, {
        profile,
        updateMask: profileUpdateMask(emptyProfileForm(), form),
      });
      expect(
        fromBinary(
          CreateRunnerProfileRequestSchema,
          toBinary(CreateRunnerProfileRequestSchema, createRequest),
        ).profile?.[duration],
      ).toEqual(durationFromMs(ms));
      const decodedUpdate = fromBinary(
        UpdateRunnerProfileRequestSchema,
        toBinary(UpdateRunnerProfileRequestSchema, updateRequest),
      );
      expect(decodedUpdate.profile?.[duration]).toEqual(durationFromMs(ms));
      // The server applies only masked fields, so the duration is saved only
      // when the mask selects its field. Only this field and the name differ
      // from the empty form.
      expect(decodedUpdate.updateMask?.paths).toEqual(["name", maskPath]);
    },
  );

  test.each([
    [{}, []],
    [{ name: "linux-large" }, ["name"]],
    [{ vcpuCount: 4 }, ["resources.vcpu_count"]],
    [{ memoryMib: 8192 }, ["resources.memory_mib"]],
    [{ diskGib: 64 }, ["resources.disk_gib"]],
    [
      { vcpuCount: 4, memoryMib: 8192, diskGib: 64 },
      ["resources.vcpu_count", "resources.memory_mib", "resources.disk_gib"],
    ],
  ] as const)("masks only the fields changed by %j", (changes, paths) => {
    const before = {
      ...emptyProfileForm(),
      name: "linux-build",
      vcpuCount: 2,
      memoryMib: 4096,
      diskGib: 32,
    };
    expect(profileUpdateMask(before, { ...before, ...changes }).paths).toEqual(
      paths,
    );
  });

  test("serializes a resource-only update with a stored whole-millisecond TTL", () => {
    const idleTtl = durationFromMs(60_060);
    const before = formFromProfile({
      ...profileFromForm({ ...emptyProfileForm(), name: "linux-build" }),
      idleTtl,
    });
    const after = { ...before, vcpuCount: 3 };
    expect(profileErrors(after)).toEqual({});
    const request = create(UpdateRunnerProfileRequestSchema, {
      profile: profileFromForm(after),
      updateMask: profileUpdateMask(before, after),
    });
    const decoded = fromBinary(
      UpdateRunnerProfileRequestSchema,
      toBinary(UpdateRunnerProfileRequestSchema, request),
    );
    expect(decoded.profile?.idleTtl).toEqual(idleTtl);
    expect(decoded.profile?.resources?.vcpuCount).toBe(3);
    expect(decoded.updateMask?.paths).toEqual(["resources.vcpu_count"]);
  });

  test("treats an unset profile source as unknown until a source is chosen", () => {
    const profile = profileFromForm({
      ...emptyProfileForm(),
      name: "linux-build",
    });
    profile.source = { case: undefined };
    const form = formFromProfile(profile);
    expect(form.sourceKind).toBe(SourceKind.Unknown);
    expect(profileErrors(form)).toEqual({ sourceKind: "Select a source." });
    const chosen = { ...form, sourceKind: SourceKind.BaseImage };
    expect(profileUpdateMask(form, chosen).paths).toEqual(["base_image"]);
  });

  test.each([
    ["idleTtlMinutes", 1.000001],
    ["maxTtlHours", 1.0000001],
    ["maxQueueWaitMinutes", 1.000001],
  ] as const)("rejects sub-millisecond precision for %s", (field, value) => {
    const form = { ...emptyProfileForm(), name: "linux-build", [field]: value };
    expect(profileErrors(form)).toEqual({
      [field]: "Enter a duration in whole milliseconds.",
    });
  });

  test.each([
    { vcpuCount: 1, memoryMib: 1, diskGib: 1 },
    { vcpuCount: 1024, memoryMib: 16_777_216, diskGib: 1_048_576 },
  ])(
    "serializes create and update at resource limits ($vcpuCount vCPUs)",
    (resources) => {
      const form = {
        ...emptyProfileForm(),
        name: "linux-build",
        idleTtlMinutes: 59.5,
        maxQueueWaitMinutes: 1.5,
        ...resources,
      };
      expect(profileErrors(form)).toEqual({});
      const profile = profileFromForm(form);
      const createRequest = create(CreateRunnerProfileRequestSchema, {
        profile,
      });
      const updateRequest = create(UpdateRunnerProfileRequestSchema, {
        profile,
        updateMask: profileUpdateMask(emptyProfileForm(), form),
      });
      const decodedCreate = fromBinary(
        CreateRunnerProfileRequestSchema,
        toBinary(CreateRunnerProfileRequestSchema, createRequest),
      );
      const decodedUpdate = fromBinary(
        UpdateRunnerProfileRequestSchema,
        toBinary(UpdateRunnerProfileRequestSchema, updateRequest),
      );

      const expectedResources = {
        vcpuCount: resources.vcpuCount,
        memoryMib: BigInt(resources.memoryMib),
        diskGib: BigInt(resources.diskGib),
      };
      expect(decodedCreate.profile?.resources).toMatchObject(expectedResources);
      expect(decodedUpdate.profile?.resources).toMatchObject(expectedResources);
      expect(decodedUpdate.updateMask?.paths).toEqual([
        "name",
        "resources.vcpu_count",
        "resources.memory_mib",
        "resources.disk_gib",
        "idle_ttl",
        "max_queue_wait",
      ]);
    },
  );

  test("requires workspace_path for DEV_SESSION profiles in the guest OS syntax", () => {
    const values = {
      ...emptyProfileForm(),
      name: "win-dev",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: GuestOs.WINDOWS,
    };
    expect(profileErrors(values).workspacePath).toContain("workspace path");
    expect(
      profileErrors({ ...values, workspacePath: "/home/dev" }).workspacePath,
    ).toContain("Windows");
    expect(
      withoutGuestOsError({ ...values, workspacePath: "C:\\work" }),
    ).toEqual({});
    const linux = { ...values, guestOs: GuestOs.LINUX, workspacePath: "work" };
    expect(profileErrors(linux).workspacePath).toBeDefined();
  });

  test("flags an unsupported guest OS instead of the workspace path", () => {
    const values = {
      ...emptyProfileForm(),
      name: "newer-dev",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: 999 as GuestOs,
      workspacePath: "/workspace",
    };
    expect(profileErrors(values)).toEqual({
      guestOs: "This guest OS is not supported. Select Linux or macOS.",
    });
    expect(workspacePathIssue(999 as GuestOs, "/workspace")).toBeUndefined();
    expect(profileErrors({ ...values, guestOs: GuestOs.UNSPECIFIED })).toEqual({
      guestOs: "Select a guest OS.",
    });
  });

  test.each([
    [GuestOs.LINUX, ["/work/", "/a//b", "//work", "/work/../repo"]],
    [GuestOs.MACOS, ["/", "/Users/dev/./work"]],
    [
      GuestOs.WINDOWS,
      [
        "C:\\",
        "\\\\host\\share",
        "C:\\work/nested",
        "C:\\work\\\\nested",
        "C:\\work\\..",
        "C:\\work\\nUl.tar.gz",
        "C:\\AUX\\app",
        "C:\\work\\COM¹.log",
        "C:\\work\\lPt².log",
        "C:\\work\\conout$.log",
        "C:\\work\\conın$.log",
        "C:\\work\\PRN .log",
        "C:\\work\\name.",
        "C:\\work\\name ",
        "C:\\work\\name:stream",
      ],
    ],
  ] as const)(
    "rejects invalid workspace paths for guest OS %s",
    (guestOs, paths) => {
      const form = {
        ...emptyProfileForm(),
        name: "dev-session",
        workloadKind: WorkloadKind.DEV_SESSION,
        guestOs,
      };
      for (const workspacePath of paths) {
        expect(withoutGuestOsError({ ...form, workspacePath })).toEqual({
          workspacePath: expect.any(String),
        });
      }
    },
  );

  // 1,024 bytes in total, with a final segment of the largest allowed size
  // and parent segments of at most 255 UTF-8 bytes. The first parent holds
  // 127 two-byte characters, so the path is 897 UTF-16 code units long and
  // only a UTF-8 byte count reaches the total limit.
  const maxWorkspacePath =
    "/" +
    "é".repeat(127) +
    "a/" +
    "b".repeat(255) +
    "/" +
    "c".repeat(255) +
    "/" +
    "d".repeat(63) +
    "/" +
    "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES);
  // One byte over the total limit, added to a parent segment that stays below
  // 255 bytes, so the final segment still has exactly 191 bytes and only the
  // total limit can reject the path.
  const overTotalLimitWorkspacePath = maxWorkspacePath.replace(
    "/" + "d".repeat(63) + "/",
    "/" + "d".repeat(64) + "/",
  );
  test("limits a Linux workspace path to 1,024 UTF-8 bytes in total", () => {
    const utf8Length = (path: string) => new TextEncoder().encode(path).length;
    expect(utf8Length(maxWorkspacePath)).toBe(1024);
    expect(maxWorkspacePath.length).toBeLessThan(1024);
    expect(utf8Length(overTotalLimitWorkspacePath)).toBe(1025);
    expect(overTotalLimitWorkspacePath.length).toBeLessThan(1024);
    expect(overTotalLimitWorkspacePath.split("/").pop()).toHaveLength(
      MAX_WORKSPACE_FINAL_SEGMENT_BYTES,
    );

    expect(workspacePathIssue(GuestOs.LINUX, maxWorkspacePath)).toBeUndefined();
    expect(
      workspacePathIssue(GuestOs.LINUX, overTotalLimitWorkspacePath),
    ).toEqual(["profiles.form.workspacePath.tooLong", { limit: 1024 }]);
  });

  // `/System/Volumes/Data/private/tmp`, four 228-byte parents and a leaf. A
  // 10-byte leaf makes 959 UTF-8 bytes, the macOS limit: the guest looks a
  // path up in 1,024 bytes including the NUL, and sync adds up to 64 bytes.
  const macosSyncWorkspacePath = (leaf: string) =>
    "/System/Volumes/Data/private/tmp" +
    ["a", "b", "c", "d"].map((c) => "/" + c.repeat(228)).join("") +
    "/" +
    leaf;
  test("limits a macOS workspace path to 959 UTF-8 bytes in total", () => {
    const utf8Length = (path: string) => new TextEncoder().encode(path).length;
    const at = macosSyncWorkspacePath("l".repeat(10));
    const over = macosSyncWorkspacePath("l".repeat(11));
    // Nine ASCII bytes and "é" are 960 bytes but only 959 UTF-16 code units.
    const overWithAccent = macosSyncWorkspacePath("l".repeat(9) + "é");
    expect(MAX_MACOS_WORKSPACE_PATH_BYTES).toBe(959);
    expect(utf8Length(at)).toBe(959);
    expect(utf8Length(over)).toBe(960);
    expect(utf8Length(overWithAccent)).toBe(960);
    expect(overWithAccent.length).toBe(959);

    expect(workspacePathIssue(GuestOs.MACOS, at)).toBeUndefined();
    const issue = ["profiles.form.workspacePath.tooLong", { limit: 959 }];
    expect(workspacePathIssue(GuestOs.MACOS, over)).toEqual(issue);
    expect(workspacePathIssue(GuestOs.MACOS, overWithAccent)).toEqual(issue);
    // A path over the total limit of 1,024 bytes also names the macOS limit.
    expect(
      workspacePathIssue(GuestOs.MACOS, macosSyncWorkspacePath("l".repeat(76))),
    ).toEqual(issue);
    // Linux and Windows keep 1,024 bytes.
    expect(workspacePathIssue(GuestOs.LINUX, over)).toBeUndefined();
    expect(
      workspacePathIssue(GuestOs.LINUX, macosSyncWorkspacePath("l".repeat(75))),
    ).toBeUndefined();
    expect(
      workspacePathIssue(GuestOs.LINUX, macosSyncWorkspacePath("l".repeat(76))),
    ).toEqual(["profiles.form.workspacePath.tooLong", { limit: 1024 }]);
  });

  test("reports the macOS workspace path limit in the profile form errors", () => {
    const form = {
      ...emptyProfileForm(),
      name: "dev-session",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: GuestOs.MACOS,
      workspacePath: macosSyncWorkspacePath("l".repeat(11)),
    };
    expect(withoutGuestOsError(form).workspacePath).toContain("959");
    expect(
      withoutGuestOsError({
        ...form,
        workspacePath: macosSyncWorkspacePath("l".repeat(10)),
      }).workspacePath,
    ).toBeUndefined();
  });

  test("rejects a Linux final component over the limit below the total limit", () => {
    expect(
      workspacePathIssue(
        GuestOs.LINUX,
        "/work/" + "e".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES + 1),
      ),
    ).toEqual([
      "profiles.form.workspacePath.finalSegmentTooLong",
      { limit: String(MAX_WORKSPACE_FINAL_SEGMENT_BYTES) },
    ]);
  });

  test("rejects control characters and unpaired surrogates in a workspace path", () => {
    const form = {
      ...emptyProfileForm(),
      name: "linux-dev",
      workloadKind: WorkloadKind.DEV_SESSION,
    };
    for (const workspacePath of [
      "/work/\u001f",
      "/work/\u007f",
      "/work/\ud800",
    ]) {
      expect(profileErrors({ ...form, workspacePath })).toEqual({
        workspacePath: expect.any(String),
      });
    }
  });

  test.each([
    [GuestOs.LINUX, "/".concat("a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES))],
    [
      GuestOs.WINDOWS,
      "C:\\work\\".concat("a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES)),
    ],
    [GuestOs.MACOS, "/" + "é".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES >> 1)],
  ] as const)(
    "accepts a final workspace path segment at the limit for guest OS %s",
    (guestOs, workspacePath) => {
      const form = {
        ...emptyProfileForm(),
        name: "dev-session",
        workloadKind: WorkloadKind.DEV_SESSION,
        guestOs,
        workspacePath,
      };
      expect(withoutGuestOsError(form)).toEqual({});
    },
  );

  test.each([
    [GuestOs.LINUX, "/home/" + "a".repeat(250)],
    [GuestOs.LINUX, "/" + "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES + 1)],
    [
      GuestOs.MACOS,
      "/" + "é".repeat((MAX_WORKSPACE_FINAL_SEGMENT_BYTES >> 1) + 1),
    ],
    [
      GuestOs.WINDOWS,
      "C:\\work\\" + "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES + 1),
    ],
  ] as const)(
    "rejects a final workspace path segment over the limit for guest OS %s",
    (guestOs, workspacePath) => {
      const form = {
        ...emptyProfileForm(),
        name: "dev-session",
        workloadKind: WorkloadKind.DEV_SESSION,
        guestOs,
        workspacePath,
      };
      expect(profileErrors(form).workspacePath).toContain(
        `${MAX_WORKSPACE_FINAL_SEGMENT_BYTES} UTF-8 bytes`,
      );
    },
  );

  // The cases are the boundaries a native check on APFS (macOS 27.2.1)
  // measured; the SandRun API applies the same limits.
  test.each([
    ["255 ASCII characters", "/" + "a".repeat(255) + "/work", true],
    ["256 ASCII characters", "/" + "a".repeat(256) + "/work", false],
    ["255 two-byte characters", "/" + "é".repeat(255) + "/work", true],
    ["256 two-byte characters", "/" + "é".repeat(256) + "/work", false],
    [
      "150 two-byte characters (300 bytes)",
      "/" + "é".repeat(150) + "/work",
      true,
    ],
    ["255 three-byte characters", "/" + "€".repeat(255) + "/work", true],
    ["256 three-byte characters", "/" + "€".repeat(256) + "/work", false],
    ["127 emoji (254 units)", "/" + "\u{1F600}".repeat(127) + "/work", true],
    [
      "127 emoji and 1 ASCII character",
      "/" + "\u{1F600}".repeat(127) + "a/work",
      true,
    ],
    [
      "127 emoji and 2 ASCII characters",
      "/" + "\u{1F600}".repeat(127) + "ab/work",
      false,
    ],
    ["128 emoji (256 units)", "/" + "\u{1F600}".repeat(128) + "/work", false],
    // 800 bytes of emoji and "/w" stay under the total limit of 959 bytes.
    ["200 emoji (400 units)", "/" + "\u{1F600}".repeat(200) + "/w", false],
    [
      "127 decomposed accents (254 units)",
      "/" + "e\u0301".repeat(127) + "/work",
      true,
    ],
    [
      "128 decomposed accents (256 units)",
      "/" + "e\u0301".repeat(128) + "/work",
      false,
    ],
    [
      "a long parent below a valid parent",
      "/home/" + "a".repeat(256) + "/work/project",
      false,
    ],
    [
      "a 191 byte final component below a 255 unit parent",
      "/" +
        "a".repeat(255) +
        "/" +
        "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES),
      true,
    ],
  ] as const)(
    "limits each macOS workspace path parent component to 255 UTF-16 code units: %s",
    (_name, workspacePath, valid) => {
      const form = {
        ...emptyProfileForm(),
        name: "dev-session",
        workloadKind: WorkloadKind.DEV_SESSION,
        guestOs: GuestOs.MACOS,
        workspacePath,
      };
      const errors = withoutGuestOsError(form);
      if (valid) {
        expect(errors).toEqual({});
        return;
      }
      expect(errors.workspacePath).toContain(
        `${MAX_MACOS_WORKSPACE_PARENT_SEGMENT_UTF16_UNITS} UTF-16 code units`,
      );
    },
  );

  test("keeps the macOS final component and the long parents of other guest OSes", () => {
    const form = {
      ...emptyProfileForm(),
      name: "dev-session",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: GuestOs.MACOS,
      workspacePath:
        "/" +
        "a".repeat(255) +
        "/" +
        "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES + 1),
    };
    expect(withoutGuestOsError(form).workspacePath).toContain(
      `${MAX_WORKSPACE_FINAL_SEGMENT_BYTES} UTF-8 bytes`,
    );
    expect(
      withoutGuestOsError({
        ...form,
        guestOs: GuestOs.WINDOWS,
        workspacePath: "C:\\" + "a".repeat(300) + "\\work",
      }),
    ).toEqual({});
  });

  // The SandRun API applies the same limits. The Linux limit
  // counts UTF-8 bytes, the file name limit of ext4.
  test.each([
    ["255 ASCII characters", "/" + "a".repeat(255) + "/work", true],
    ["256 ASCII characters", "/" + "a".repeat(256) + "/work", false],
    ["300 ASCII characters", "/" + "a".repeat(300) + "/work", false],
    [
      "127 two-byte characters and 1 ASCII character (255 bytes)",
      "/" + "é".repeat(127) + "a/work",
      true,
    ],
    [
      "128 two-byte characters (256 bytes)",
      "/" + "é".repeat(128) + "/work",
      false,
    ],
    [
      "150 two-byte characters (300 bytes)",
      "/" + "é".repeat(150) + "/work",
      false,
    ],
    [
      "85 three-byte characters (255 bytes)",
      "/" + "€".repeat(85) + "/work",
      true,
    ],
    [
      "86 three-byte characters (258 bytes)",
      "/" + "€".repeat(86) + "/work",
      false,
    ],
    [
      "63 emoji and 3 ASCII characters (255 bytes)",
      "/" + "\u{1F600}".repeat(63) + "aaa/work",
      true,
    ],
    [
      "63 emoji and 4 ASCII characters (256 bytes)",
      "/" + "\u{1F600}".repeat(63) + "aaaa/work",
      false,
    ],
    ["64 emoji (256 bytes)", "/" + "\u{1F600}".repeat(64) + "/work", false],
    [
      "85 decomposed accents (255 bytes)",
      "/" + "e\u0301".repeat(85) + "/work",
      true,
    ],
    [
      "86 decomposed accents (258 bytes)",
      "/" + "e\u0301".repeat(86) + "/work",
      false,
    ],
    [
      "a long parent below a valid parent",
      "/home/" + "a".repeat(256) + "/work/project",
      false,
    ],
    [
      "a 191 byte final component below a 255 byte parent",
      "/" +
        "a".repeat(255) +
        "/" +
        "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES),
      true,
    ],
  ] as const)(
    "limits each Linux workspace path parent component to 255 UTF-8 bytes: %s",
    (_name, workspacePath, valid) => {
      const form = {
        ...emptyProfileForm(),
        name: "dev-session",
        workloadKind: WorkloadKind.DEV_SESSION,
        guestOs: GuestOs.LINUX,
        workspacePath,
      };
      const errors = withoutGuestOsError(form);
      if (valid) {
        expect(errors).toEqual({});
        return;
      }
      expect(errors.workspacePath).toContain(
        `${MAX_LINUX_WORKSPACE_PARENT_SEGMENT_BYTES} UTF-8 bytes`,
      );
    },
  );

  test("keeps the Linux final component limit below a 255 byte parent", () => {
    const form = {
      ...emptyProfileForm(),
      name: "dev-session",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: GuestOs.LINUX,
      workspacePath:
        "/" +
        "a".repeat(255) +
        "/" +
        "a".repeat(MAX_WORKSPACE_FINAL_SEGMENT_BYTES + 1),
    };
    expect(withoutGuestOsError(form).workspacePath).toContain(
      `${MAX_WORKSPACE_FINAL_SEGMENT_BYTES} UTF-8 bytes`,
    );
  });

  test("keeps the total workspace path limit with Linux parents at the limit", () => {
    const form = {
      ...emptyProfileForm(),
      name: "dev-session",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: GuestOs.LINUX,
      workspacePath:
        ["a", "b", "c", "d"].map((c) => "/" + c.repeat(255)).join("") + "/w",
    };
    expect(withoutGuestOsError(form).workspacePath).toContain("1,024");
  });

  test("keeps long parent components of a Windows workspace path", () => {
    const form = {
      ...emptyProfileForm(),
      name: "dev-session",
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs: GuestOs.WINDOWS,
      workspacePath: "C:\\" + "a".repeat(300) + "\\work",
    };
    expect(withoutGuestOsError(form)).toEqual({});
  });

  test.each([
    [GuestOs.LINUX, "/work/NUL"],
    [GuestOs.LINUX, maxWorkspacePath],
    [GuestOs.MACOS, "/work/NUL"],
    [GuestOs.MACOS, "/My work/📁 "],
    [GuestOs.WINDOWS, "C:\\work\\console.txt"],
    [GuestOs.WINDOWS, "d:\\My Work\\COM10"],
  ] as const)(
    "serializes valid workspace paths for guest OS %s verbatim",
    (guestOs, workspacePath) => {
      const form = {
        ...emptyProfileForm(),
        name: "dev-session",
        workloadKind: WorkloadKind.DEV_SESSION,
        guestOs,
        workspacePath,
      };
      expect(withoutGuestOsError(form)).toEqual({});
      const request = create(CreateRunnerProfileRequestSchema, {
        profile: profileFromForm(form),
      });
      const decoded = fromBinary(
        CreateRunnerProfileRequestSchema,
        toBinary(CreateRunnerProfileRequestSchema, request),
      );
      expect(decoded.profile?.workspacePath).toBe(workspacePath);
    },
  );

  test.each([WorkloadKind.GITHUB_JOB])(
    "does not send workspace_path for workload kind %s",
    (workloadKind) => {
      const form = {
        ...emptyProfileForm(),
        name: "linux-build",
        workloadKind,
        workspacePath: "/ignored/",
      };
      expect(profileErrors(form)).toEqual({});
      const request = create(CreateRunnerProfileRequestSchema, {
        profile: profileFromForm(form),
      });
      const withoutPath = { ...request.profile!, workspacePath: "" };
      expect(toBinary(CreateRunnerProfileRequestSchema, request)).toEqual(
        toBinary(CreateRunnerProfileRequestSchema, {
          ...request,
          profile: withoutPath,
        }),
      );
      expect(
        profileUpdateMask({ ...form, workspacePath: "" }, form).paths,
      ).toEqual([]);
    },
  );

  test("rejects a Windows guest with either source and keeps the supported guests", () => {
    const form = { ...emptyProfileForm(), name: "windows-build" };
    const windowsError = {
      guestOs: expect.stringContaining(
        "Windows runner profiles are not supported yet",
      ),
    };
    const windowsBase = { ...form, guestOs: GuestOs.WINDOWS };
    expect(profileErrors(windowsBase)).toEqual(windowsError);
    expect(
      profileErrors({
        ...windowsBase,
        sourceKind: SourceKind.Template,
        templateId: windowsTemplateId,
      }),
    ).toEqual(windowsError);
    for (const guestOs of [GuestOs.LINUX, GuestOs.MACOS]) {
      expect(profileErrors({ ...form, guestOs })).toEqual({});
    }
    // Moving a saved Windows profile to a supported guest clears the error.
    expect(profileErrors({ ...windowsBase, guestOs: GuestOs.LINUX })).toEqual(
      {},
    );
    // A template still needs a valid UUID v7.
    expect(
      profileErrors({
        ...windowsBase,
        guestOs: GuestOs.LINUX,
        sourceKind: SourceKind.Template,
        templateId: "not-a-uuid",
      }),
    ).toEqual({ templateId: expect.any(String) });
  });

  test("requires a matching source when a saved template profile changes guest OS", () => {
    const saved = {
      ...emptyProfileForm(),
      name: "windows-dev",
      workloadKind: WorkloadKind.DEV_SESSION,
      workspacePath: "C:\\work",
      guestOs: GuestOs.WINDOWS,
      sourceKind: SourceKind.Template,
      templateId: windowsTemplateId,
    };
    const migrated = {
      ...saved,
      guestOs: GuestOs.LINUX,
      workspacePath: "/linux",
    };
    const mismatch = {
      templateId: expect.stringContaining("inherited Windows template"),
    };
    expect(profileErrors(migrated, saved)).toEqual(mismatch);
    // Case and surrounding whitespace do not change the template identity.
    expect(
      profileErrors(
        { ...migrated, templateId: ` ${windowsTemplateId.toUpperCase()} ` },
        saved,
      ),
    ).toEqual(mismatch);
    // A template ID for the selected guest OS or a base image is accepted.
    expect(
      profileErrors(
        {
          ...migrated,
          templateId: "0193a000-0000-7000-8000-0000000000cb",
        },
        saved,
      ),
    ).toEqual({});
    expect(
      profileErrors({ ...migrated, sourceKind: SourceKind.BaseImage }, saved),
    ).toEqual({});
    // Returning to the saved guest OS or leaving the saved template ID keeps
    // only the regular field errors.
    expect(profileErrors(saved, saved)).toEqual({
      guestOs: expect.stringContaining("Windows runner profiles"),
    });
    const savedLinux = {
      ...saved,
      guestOs: GuestOs.LINUX,
      workspacePath: "/work",
    };
    expect(
      profileErrors({ ...savedLinux, guestOs: GuestOs.MACOS }, savedLinux),
    ).toEqual({
      templateId: expect.stringContaining("inherited Linux template"),
    });
  });

  test("checks the profile name", () => {
    const base = { ...emptyProfileForm(), name: "Bad Name" };
    expect(profileErrors(base).name).toBeDefined();
  });

  test("masks only the changed mutable fields", () => {
    const before = formFromProfile(
      profileFromForm({ ...emptyProfileForm(), name: "linux-build" }),
    );
    expect(profileUpdateMask(before, before).paths).toEqual([]);
    const after = {
      ...before,
      warmCount: 2,
      priority: Priority.LOW,
      sourceKind: SourceKind.Template,
      templateId: "t1",
    };
    expect(profileUpdateMask(before, after).paths).toEqual([
      "ownsand_template_id",
      "priority",
      "warm_count",
    ]);
  });

  test("ignores case and whitespace edits of a template ID", () => {
    const saved = {
      ...emptyProfileForm(),
      sourceKind: SourceKind.Template,
      templateId: windowsTemplateId,
    };
    const edited = {
      ...saved,
      templateId: "  " + windowsTemplateId.toUpperCase() + " ",
    };
    expect(profileUpdateMask(saved, edited).paths).toEqual([]);
    expect(profileUpdateMask(saved, emptyProfileForm()).paths).toEqual([
      "base_image",
    ]);
    expect(profileFromForm(edited).source).toEqual(
      profileFromForm(saved).source,
    );
    expect(
      profileUpdateMask(saved, {
        ...saved,
        templateId: "0193A000-0000-7000-8000-0000000000CB",
      }).paths,
    ).toEqual(["ownsand_template_id"]);
  });
});

describe("queue view", () => {
  const request = (
    id: string,
    state: RequestState,
    priority = Priority.NORMAL,
    queuedMs = 0,
  ) =>
    create(RequestSchema, {
      requestId: id,
      state,
      priority,
      queuedAt: timestampFromMs(queuedMs),
    });

  test("builds the snapshot and then applies changes", () => {
    let view = initialQueueView();
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Request,
      request: request("a", RequestState.QUEUED),
    });
    expect(view.live).toBe(LiveState.Connecting);
    expect(view.requests.size).toBe(0);
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    expect(view.live).toBe(LiveState.Live);
    expect([...view.requests.keys()]).toEqual(["a"]);
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Request,
      request: request("a", RequestState.CANCELED),
    });
    expect(view.requests.size).toBe(0);
  });

  test("discards an incomplete first snapshot when the stream fails", () => {
    let view = applyQueueEvent(initialQueueView(), {
      kind: WatchQueueEventKind.Request,
      request: request("partial", RequestState.QUEUED),
    });
    view = applyQueueEvent(view, { kind: QueueViewActionKind.StreamFailed });
    expect(view.live).toBe(LiveState.Disconnected);
    expect(view.hasSnapshot).toBe(false);
    expect(view.pending).toBeUndefined();
    expect(view.requests.size).toBe(0);

    view = applyQueueEvent(view, { kind: QueueViewActionKind.Restart });
    expect(view.live).toBe(LiveState.Connecting);
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    expect(view.live).toBe(LiveState.Live);
    expect(view.hasSnapshot).toBe(true);
    expect(view.requests.size).toBe(0);
  });

  test("keeps the last state across a gap and replaces it with the new snapshot", () => {
    let view = initialQueueView();
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Runner,
      runner: create(RunnerSchema, { runnerId: "w1", state: RunnerState.WARM }),
    });
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Gap,
      failures: 0,
      delayMs: 1000,
      cause: undefined,
    });
    expect(view.live).toBe(LiveState.Reconnecting);
    expect([...view.runners.keys()]).toEqual(["w1"]);
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Runner,
      runner: create(RunnerSchema, { runnerId: "w2", state: RunnerState.BUSY }),
    });
    expect([...view.runners.keys()]).toEqual(["w1"]);
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    expect(view.live).toBe(LiveState.Live);
    expect([...view.runners.keys()]).toEqual(["w2"]);
    expect(view.failures).toBe(0);
  });

  test("counts failed attempts before the first snapshot and clears them on retry or completion", () => {
    let view = applyQueueEvent(initialQueueView(), {
      kind: WatchQueueEventKind.Gap,
      failures: 1,
      delayMs: 1000,
      cause: undefined,
    });
    expect(view.live).toBe(LiveState.Reconnecting);
    expect(view.hasSnapshot).toBe(false);
    expect(view.failures).toBe(1);

    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Gap,
      failures: 2,
      delayMs: 2000,
      cause: undefined,
    });
    expect(view.live).toBe(LiveState.Reconnecting);
    expect(view.failures).toBe(2);

    view = applyQueueEvent(view, { kind: QueueViewActionKind.Restart });
    expect(view.live).toBe(LiveState.Connecting);
    expect(view.failures).toBe(0);

    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Gap,
      failures: 3,
      delayMs: 4000,
      cause: undefined,
    });
    view = applyQueueEvent(view, { kind: QueueViewActionKind.StreamFailed });
    expect(view.live).toBe(LiveState.Disconnected);
    expect(view.failures).toBe(0);

    view = applyQueueEvent(initialQueueView(), {
      kind: WatchQueueEventKind.Gap,
      failures: 1,
      delayMs: 1000,
      cause: undefined,
    });
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    expect(view.live).toBe(LiveState.Live);
    expect(view.hasSnapshot).toBe(true);
    expect(view.failures).toBe(0);
  });

  test("a restart replaces the last state with the snapshot of the new stream", () => {
    let view = initialQueueView();
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Runner,
      runner: create(RunnerSchema, { runnerId: "w1", state: RunnerState.WARM }),
    });
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    // A manual retry opens a new iterator, which sends no gap.
    view = applyQueueEvent(view, { kind: QueueViewActionKind.Restart });
    expect(view.live).toBe(LiveState.Reconnecting);
    expect([...view.runners.keys()]).toEqual(["w1"]);
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.Runner,
      runner: create(RunnerSchema, { runnerId: "w2", state: RunnerState.BUSY }),
    });
    view = applyQueueEvent(view, {
      kind: WatchQueueEventKind.SnapshotComplete,
    });
    expect(view.live).toBe(LiveState.Live);
    expect([...view.runners.keys()]).toEqual(["w2"]);
    expect(view.failures).toBe(0);
  });

  test("orders waiting requests by priority, queue time and ID", () => {
    const order = waitingInQueueOrder([
      request("n-old", RequestState.QUEUED, Priority.NORMAL, 1),
      request("h-new", RequestState.QUEUED, Priority.HIGH, 50),
      request("running", RequestState.RUNNING, Priority.HIGH, 0),
      request("n-b", RequestState.QUEUED, Priority.NORMAL, 9),
      request("n-a", RequestState.QUEUED, Priority.NORMAL, 9),
      request("low", RequestState.QUEUED, Priority.LOW, 0),
    ]).map((r) => r.requestId);
    expect(order).toEqual(["h-new", "n-old", "n-a", "n-b", "low"]);
  });

  test("orders waiting requests within the same millisecond by queue time", () => {
    const later = create(RequestSchema, {
      requestId: "n-a",
      state: RequestState.QUEUED,
      priority: Priority.NORMAL,
      queuedAt: { seconds: 1_700_000_000n, nanos: 123_900_000 },
    });
    const earlier = create(RequestSchema, {
      requestId: "n-b",
      state: RequestState.QUEUED,
      priority: Priority.NORMAL,
      queuedAt: { seconds: 1_700_000_000n, nanos: 123_100_000 },
    });

    expect(
      waitingInQueueOrder([later, earlier]).map((r) => r.requestId),
    ).toEqual(["n-b", "n-a"]);
  });

  test("treats a missing queue timestamp as the Unix epoch", () => {
    const missing = create(RequestSchema, {
      requestId: "a-missing",
      state: RequestState.QUEUED,
      priority: Priority.NORMAL,
    });
    const order = waitingInQueueOrder([
      request("b-epoch", RequestState.QUEUED),
      missing,
      request("c-before-epoch", RequestState.QUEUED, Priority.NORMAL, -1),
    ]).map((r) => r.requestId);
    expect(order).toEqual(["c-before-epoch", "a-missing", "b-epoch"]);
  });

  test("rounds elapsed queue waits to whole seconds", () => {
    expect(formatSpan(300, sourceLocalizer)).toBe("0 s");
    expect(formatSpan(500, sourceLocalizer)).toBe("1 s");
    expect(formatQueueWait(undefined, sourceLocalizer)).toBe("—");
    expect(formatQueueWait(300, sourceLocalizer)).toBe("0 s");
  });

  test("measures the queue wait until start, end or now", () => {
    expect(queueWaitMs({}, 5)).toBeUndefined();
    expect(queueWaitMs({ queuedAt: timestampFromMs(1000) }, 61_000)).toBe(
      60_000,
    );
    expect(
      queueWaitMs(
        {
          queuedAt: timestampFromMs(0),
          startedAt: timestampFromMs(5000),
          endedAt: timestampFromMs(9000),
        },
        99_999,
      ),
    ).toBe(5000);
    expect(
      queueWaitMs(
        { queuedAt: timestampFromMs(1000), endedAt: timestampFromMs(5000) },
        61_000,
      ),
    ).toBe(4000);
    expect(formatSpan(3_900_000, sourceLocalizer)).toBe("1 h 5 min");
  });

  test("preserves sub-millisecond queue timestamps and clamps negative waits", () => {
    const queuedAt = create(TimestampSchema, { nanos: 999_600_000 });
    expect(queueWaitMs({ queuedAt }, 2000)).toBeCloseTo(1000.4, 6);
    expect(queueWaitMs({ queuedAt, endedAt: timestampFromMs(999) }, 2000)).toBe(
      0,
    );
  });

  test("rounds equal queue waits from the full enqueue-to-start interval", () => {
    const baseNanos = 1_700_000_000n * 1_000_000_000n;
    const timestampAt = (nanos: bigint) =>
      create(TimestampSchema, {
        seconds: nanos / 1_000_000_000n,
        nanos: Number(nanos % 1_000_000_000n),
      });
    const cases = [
      [499_600_000n, "0 s"],
      [59_499_600_000n, "59 s"],
      [59_500_000_000n, "1 min"],
    ] as const;
    for (const [durationNanos, expected] of cases) {
      for (const offsetNanos of [0n, 800_000n]) {
        const queuedNanos = baseNanos + offsetNanos;
        const wait = queueWaitMs(
          {
            queuedAt: timestampAt(queuedNanos),
            startedAt: timestampAt(queuedNanos + durationNanos),
          },
          0,
        );
        expect(formatQueueWait(wait, sourceLocalizer)).toBe(expected);
      }
    }
  });
});

describe("configured durations", () => {
  test("rounds a duration across the one-second display boundary", () => {
    const duration = create(DurationSchema, { nanos: 999_600_000 });
    expect(formatDuration(duration, sourceLocalizer)).toBe("1 s");
  });

  test.each([
    [undefined, "—"],
    [0, "0 s"],
    [1, "1 ms"],
    [300, "300 ms"],
    [499, "499 ms"],
    [500, "500 ms"],
    [999, "999 ms"],
    [1000, "1 s"],
    [1500, "1.5 s"],
    [1001, "1.001 s"],
    [59_999, "59.999 s"],
    [60_000, "1 min"],
    [60_060, "1 min 0.06 s"],
    [90_000, "1 min 30 s"],
    [300_000, "5 min"],
    [3_600_000, "1 h"],
    [3_690_000, "1 h 1 min 30 s"],
    [3_900_000, "1 h 5 min"],
    [3_901_500, "1 h 5 min 1.5 s"],
    [86_400_000, "24 h"],
  ] as const)("formats %s milliseconds as %s", (ms, expected) => {
    const duration = ms === undefined ? undefined : durationFromMs(ms);
    expect(formatDuration(duration, sourceLocalizer)).toBe(expected);
  });
});

describe("setup guide", () => {
  test("names the steps in the contract order", () => {
    const none = {
      linkState: null,
      hasGitHubInstallation: false,
      hasRunnerProfile: false,
    };
    expect(nextSetupStep(none)).toBe(SetupStep.LinkOwnSand);
    expect(nextSetupStep({ ...none, linkState: OwnSandLinkState.ACTIVE })).toBe(
      SetupStep.ConnectWorkSource,
    );
    expect(
      nextSetupStep({
        ...none,
        linkState: OwnSandLinkState.ACTIVE,
        hasGitHubInstallation: true,
      }),
    ).toBe(SetupStep.CreateRunnerProfile);
    expect(
      nextSetupStep({
        linkState: OwnSandLinkState.ACTIVE,
        hasGitHubInstallation: true,
        hasRunnerProfile: true,
      }),
    ).toBe(SetupStep.Done);
  });

  const unknown = {
    linkState: undefined,
    hasGitHubInstallation: undefined,
    hasRunnerProfile: undefined,
  };

  test.each([
    ["no OwnSand link", { linkState: null }, SetupStep.LinkOwnSand],
    [
      "an invalid link and completed later steps",
      {
        linkState: OwnSandLinkState.INVALID,
        hasGitHubInstallation: true,
        hasRunnerProfile: true,
      },
      SetupStep.LinkOwnSand,
    ],
    [
      "no GitHub installation",
      {
        linkState: OwnSandLinkState.ACTIVE,
        hasGitHubInstallation: false,
      },
      SetupStep.ConnectWorkSource,
    ],
    [
      "a GitHub installation and no profile",
      {
        linkState: OwnSandLinkState.ACTIVE,
        hasGitHubInstallation: true,
        hasRunnerProfile: false,
      },
      SetupStep.CreateRunnerProfile,
    ],
    [
      "a profile without GitHub",
      {
        linkState: OwnSandLinkState.ACTIVE,
        hasGitHubInstallation: false,
        hasRunnerProfile: true,
      },
      SetupStep.Done,
    ],
    ["an unknown link", { hasGitHubInstallation: true }, undefined],
    [
      "an unknown profile list",
      { linkState: OwnSandLinkState.ACTIVE, hasGitHubInstallation: true },
      undefined,
    ],
  ] as const)("resolves partial setup data with %s", (_name, facts, step) => {
    expect(nextSetupStep({ ...unknown, ...facts })).toBe(step);
  });

  test("hides checklist steps whose prerequisite lookup is unknown", () => {
    const known = {
      linkState: OwnSandLinkState.ACTIVE,
      hasGitHubInstallation: false,
      hasRunnerProfile: false,
    };
    expect(
      setupChecklistSteps(
        { ...known, hasGitHubInstallation: undefined },
        false,
      ),
    ).toEqual([SetupStep.LinkOwnSand, SetupStep.CreateRunnerProfile]);
    expect(
      setupChecklistSteps({ ...known, hasRunnerProfile: undefined }, false),
    ).toEqual([SetupStep.LinkOwnSand, SetupStep.ConnectWorkSource]);
    expect(
      setupChecklistSteps(
        {
          linkState: OwnSandLinkState.ACTIVE,
          hasGitHubInstallation: false,
          hasRunnerProfile: undefined,
        },
        true,
      ),
    ).toEqual([SetupStep.ConnectWorkSource]);
    expect(
      setupChecklistSteps(
        {
          linkState: OwnSandLinkState.INVALID,
          hasGitHubInstallation: undefined,
          hasRunnerProfile: false,
        },
        false,
      ),
    ).toEqual([SetupStep.LinkOwnSand, SetupStep.CreateRunnerProfile]);
  });
});

describe("GitHub callback", () => {
  test("parses installation_id, code and state", () => {
    expect(
      parseGitHubCallback(
        "?installation_id=42&code=c1&state=s1&setup_action=install",
      ),
    ).toEqual({ githubInstallationId: 42n, code: "c1", state: "s1" });
    expect(parseGitHubCallback("?installation_id=42&state=s1")).toBeUndefined();
    expect(
      parseGitHubCallback("?installation_id=x&code=c&state=s"),
    ).toBeUndefined();
  });

  test("accepts installation IDs through the signed int64 limit", () => {
    expect(
      parseGitHubCallback(
        "?installation_id=9223372036854775807&code=c&state=s",
      ),
    ).toEqual({
      githubInstallationId: 9_223_372_036_854_775_807n,
      code: "c",
      state: "s",
    });
    expect(
      parseGitHubCallback(
        "?installation_id=9223372036854775808&code=c&state=s",
      ),
    ).toBeUndefined();
  });

  test.each([
    ["ASCII code", "code", "a", 512],
    ["multibyte code", "code", "é", 512],
    ["ASCII state", "state", "a", 128],
    ["multibyte state", "state", "€", 128],
  ] as const)("limits the %s by UTF-8 bytes", (_name, param, char, limit) => {
    const bytes = new TextEncoder().encode(char).length;
    const atLimit =
      char.repeat(Math.floor(limit / bytes)) + "a".repeat(limit % bytes);
    expect(new TextEncoder().encode(atLimit).length).toBe(limit);
    // One more character crosses the limit, even when its character count is
    // far below the byte limit.
    const overLimit = atLimit + char;
    const query = (value: string) =>
      new URLSearchParams({
        installation_id: "42",
        code: param === "code" ? value : "c",
        state: param === "state" ? value : "s",
      }).toString();
    expect(parseGitHubCallback(query(atLimit))).toBeDefined();
    expect(parseGitHubCallback(query(overLimit))).toBeUndefined();
  });

  test("removes the query from the address bar", () => {
    const calls: string[] = [];
    stripCallbackFromAddress(
      {
        origin: "https://sandrun.delino.io",
        pathname: "//github/setup",
        search: "?code=c&state=s",
        hash: "#return",
      },
      { replaceState: (_d, _u, url) => calls.push(String(url)) },
    );
    expect(calls).toEqual(["https://sandrun.delino.io//github/setup#return"]);
  });
});

describe("dev session profiles without a maximum TTL", () => {
  const form = {
    ...emptyProfileForm(),
    name: "linux-dev",
    workloadKind: WorkloadKind.DEV_SESSION,
    workspacePath: "/home/dev/work",
    maxTtlHours: null,
  };

  test("accepts an empty maximum TTL only for dev sessions", () => {
    expect(profileErrorDescriptors(form)).toEqual({});
    expect(profileFromForm(form).maxTtl).toBeUndefined();
    for (const workloadKind of [WorkloadKind.GITHUB_JOB]) {
      expect(
        profileErrorDescriptors({ ...form, workloadKind }).maxTtlHours,
      ).toEqual(["profiles.form.maxTtlRequired"]);
    }
    for (const maxTtlHours of [0, -1, Number.NaN]) {
      expect(
        profileErrorDescriptors({ ...form, maxTtlHours }).maxTtlHours,
      ).toEqual(["profiles.form.maxTtlRequired"]);
    }
  });

  test("limits the idle TTL to 7 days", () => {
    expect(
      profileErrorDescriptors({ ...form, idleTtlMinutes: 10_080 }),
    ).toEqual({});
    const long = { ...form, idleTtlMinutes: 10_081 };
    const errors = profileErrorDescriptors(long);
    expect(errors).toEqual({
      idleTtlMinutes: [
        "profiles.form.idleTtlTooLongWithoutMaxTtl",
        { max: 10080 },
      ],
    });
    // The error goes away with the idle TTL that caused it. Adding a maximum
    // TTL keeps the error and names the maximum rule instead.
    expect(
      clearedTtlComparisonError(errors, { ...long, maxTtlHours: 168 }),
    ).toEqual({
      idleTtlMinutes: ["profiles.form.idleTtlTooLong"],
    });
    expect(
      clearedTtlComparisonError(errors, form).idleTtlMinutes,
    ).toBeUndefined();
  });

  test("masks only a changed maximum TTL", () => {
    const limited = { ...form, maxTtlHours: 6 };
    expect(profileUpdateMask(limited, form).paths).toEqual(["max_ttl"]);
    expect(profileUpdateMask(form, limited).paths).toEqual(["max_ttl"]);
    expect(profileUpdateMask(form, form).paths).toEqual([]);
    expect(formFromProfile(profileFromForm(form)).maxTtlHours).toBeNull();
  });
});

describe("TTL errors after a workload kind change", () => {
  const form = { ...emptyProfileForm(), name: "linux-build" };
  const devSession = {
    workloadKind: WorkloadKind.DEV_SESSION,
    workspacePath: "/work",
  };
  const blankMaximum = { ...form, maxTtlHours: null };

  test("removes the GitHub-only maximum TTL error for a dev session", () => {
    const errors = profileErrorDescriptors(blankMaximum);
    expect(errors.maxTtlHours).toEqual(["profiles.form.maxTtlRequired"]);
    expect(
      recheckedTtlErrors(errors, { ...blankMaximum, ...devSession })
        .maxTtlHours,
    ).toBeUndefined();
  });

  test("removes the dev session idle TTL limit error for a GitHub job", () => {
    const longIdle = { ...blankMaximum, idleTtlMinutes: 20_000 };
    const errors = profileErrorDescriptors({ ...longIdle, ...devSession });
    expect(errors.idleTtlMinutes).toEqual([
      "profiles.form.idleTtlTooLongWithoutMaxTtl",
      { max: 10080 },
    ]);
    expect(recheckedTtlErrors(errors, longIdle)).toEqual({
      idleTtlMinutes: undefined,
    });
  });

  test("keeps errors that apply to both kinds and adds none", () => {
    const tooLong = { ...form, maxTtlHours: 200 };
    const errors = profileErrorDescriptors(tooLong);
    expect(
      recheckedTtlErrors(errors, { ...tooLong, ...devSession }).maxTtlHours,
    ).toEqual(["profiles.form.maxTtlTooLong", { max: 168 }]);
    expect(recheckedTtlErrors({}, blankMaximum)).toEqual({});
  });
});
