// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { Translator } from "delino-i18n";
import {
  AMOUNT_INPUT_EXAMPLE_USD_MICROS,
  AUTO_TOP_UP_MIN_AMOUNT_USD_MICROS,
  AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS,
  checkAccountName,
  checkAlertThreshold,
  checkAmount,
  checkAutoTopUp,
  checkEmail,
  checkTopUpAmount,
  MONTHLY_CAP_INPUT_EXAMPLE_USD_MICROS,
  TOP_UP_MAX_USD_MICROS,
  TOP_UP_MIN_USD_MICROS,
} from "./forms.ts";
import locales from "../i18n/locales.json";
import source from "../i18n/messages/en.json";
import de from "../i18n/messages/de.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import type { MessageKey } from "./text.ts";
import {
  addMonths,
  formatCount,
  formatDate,
  formatIsoDate,
  formatIsoDateTime,
  formatMonth,
  formatQuantity,
  formatTime,
  meterLabel,
} from "./format.ts";
import {
  formatCredits,
  formatCreditInputSyntax,
  parseCredits,
  usd,
  withAmountInputGuidance,
} from "./money.ts";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { Meter } from "@delino/accounts-protos/v1/usage_pb";
import {
  PENDING_INVITATION_KEY,
  pendingInvitation,
  openInvitationFromAddress,
  takeTokenFromAddress,
  tokenFromFragment,
} from "./invitation.ts";
import { can, canManageMember, Permission } from "./roles.ts";
import {
  AccountSection,
  BillingSection,
  parseRoute,
  RouteId,
  routePath,
} from "./router.tsx";
import { sameBillingAccountId, uuidV7 } from "./uuid.ts";

describe("routes", () => {
  test.each([
    ["/", { id: RouteId.Home }],
    ["/billing", { id: RouteId.Billing }],
    ["/billing/", { id: RouteId.Billing }],
    ["/billing/invitations/accept", { id: RouteId.BillingInvitation }],
    ["/billing/invitations", { id: RouteId.NotFound }],
    [
      "/billing/abc",
      {
        id: RouteId.BillingAccount,
        billingAccountId: "abc",
        section: BillingSection.Overview,
      },
    ],
    [
      "/billing/abc/usage",
      {
        id: RouteId.BillingAccount,
        billingAccountId: "abc",
        section: BillingSection.Usage,
      },
    ],
    [
      "/billing/abc/organizations",
      {
        id: RouteId.BillingAccount,
        billingAccountId: "abc",
        section: BillingSection.Organizations,
      },
    ],
    [
      "/billing/abc/members",
      {
        id: RouteId.BillingAccount,
        billingAccountId: "abc",
        section: BillingSection.Members,
      },
    ],
    [
      "/billing/abc/invoices",
      {
        id: RouteId.BillingAccount,
        billingAccountId: "abc",
        section: BillingSection.Invoices,
      },
    ],
    [
      "/billing/abc/settings",
      {
        id: RouteId.BillingAccount,
        billingAccountId: "abc",
        section: BillingSection.Settings,
      },
    ],
    ["/billing/abc/def", { id: RouteId.NotFound }],
    ["/callback", { id: RouteId.Callback }],
    ["/account", { id: RouteId.Account, section: AccountSection.Profile }],
    [
      "/account/profile",
      { id: RouteId.Account, section: AccountSection.Profile },
    ],
    [
      "/account/security",
      { id: RouteId.Account, section: AccountSection.Security },
    ],
    [
      "/account/sessions",
      { id: RouteId.Account, section: AccountSection.Sessions },
    ],
    [
      "/account/connections",
      { id: RouteId.Account, section: AccountSection.Connections },
    ],
    [
      "/account/preferences",
      { id: RouteId.Account, section: AccountSection.Preferences },
    ],
    [
      "/account/danger",
      { id: RouteId.Account, section: AccountSection.Danger },
    ],
    ["/account/unknown", { id: RouteId.NotFound }],
    ["/billing/%E0%A4%A", { id: RouteId.NotFound }],
  ])("parses %s", (path, route) => {
    expect(parseRoute(path)).toEqual(route);
  });

  test("builds paths that parse back to the same route", () => {
    for (const route of [
      { id: RouteId.Home },
      { id: RouteId.Account, section: AccountSection.Profile },
      { id: RouteId.Account, section: AccountSection.Security },
      { id: RouteId.Account, section: AccountSection.Sessions },
      { id: RouteId.Account, section: AccountSection.Connections },
      { id: RouteId.Account, section: AccountSection.Preferences },
      { id: RouteId.Account, section: AccountSection.Danger },
      { id: RouteId.Billing },
      { id: RouteId.BillingInvitation },
      { id: RouteId.Callback },
      {
        id: RouteId.BillingAccount,
        billingAccountId: "a/b c",
        section: BillingSection.Overview,
      },
      {
        id: RouteId.BillingAccount,
        billingAccountId: "a/b c",
        section: BillingSection.Usage,
      },
      {
        id: RouteId.BillingAccount,
        billingAccountId: "a/b c",
        section: BillingSection.Settings,
      },
    ] as const) {
      expect(parseRoute(routePath(route))).toEqual(route);
    }
  });
});

describe("account API dates", () => {
  test("formats a date string and keeps a value that is not a date", () => {
    expect(formatIsoDate("2026-03-05T12:00:00Z", "en")).toBe("Mar 5, 2026");
    expect(formatIsoDate("2026-03-05T12:00:00Z", "ko")).toBe("2026년 3월 5일");
    expect(formatIsoDate(undefined, "en")).toBe("");
    expect(formatIsoDate("", "en")).toBe("");
    expect(formatIsoDate("not a date", "en")).toBe("not a date");
  });

  test("formats a date string with its local time and keeps a value that is not a date", () => {
    expect(formatIsoDateTime("2026-03-05T12:00:00Z", "en")).toBe(
      "Mar 5, 2026, 12:00 PM",
    );
    expect(formatIsoDateTime("2026-03-05T12:00:00Z", "ko")).toBe(
      "2026. 3. 5. 오후 12:00",
    );
    expect(formatIsoDateTime(undefined, "en")).toBe("");
    expect(formatIsoDateTime("", "en")).toBe("");
    expect(formatIsoDateTime("not a date", "en")).toBe("not a date");
  });
});

describe("roles", () => {
  const { OWNER, ADMIN, VIEWER, UNSPECIFIED } = BillingAccountRole;

  test.each([
    [Permission.DeleteAccount, [OWNER]],
    [Permission.TransferOwnership, [OWNER]],
    [Permission.ManagePayments, [OWNER, ADMIN]],
    [Permission.ManageMembers, [OWNER, ADMIN]],
    [Permission.ReadInvoices, [OWNER, ADMIN]],
    [Permission.Leave, [ADMIN, VIEWER]],
  ])("%s is allowed only for %j", (permission, allowed) => {
    for (const role of [OWNER, ADMIN, VIEWER, UNSPECIFIED]) {
      expect(can(role, permission)).toBe(
        (allowed as BillingAccountRole[]).includes(role),
      );
    }
    expect(can(undefined, permission)).toBe(false);
  });

  test("owners and admins manage admins and viewers, never the owner", () => {
    expect(canManageMember(OWNER, ADMIN)).toBe(true);
    expect(canManageMember(ADMIN, VIEWER)).toBe(true);
    expect(canManageMember(ADMIN, OWNER)).toBe(false);
    expect(canManageMember(OWNER, OWNER)).toBe(false);
    expect(canManageMember(VIEWER, VIEWER)).toBe(false);
  });
});

describe("forms", () => {
  test("checks billing account names like the server", () => {
    expect(checkAccountName("  Acme  ")).toEqual({ ok: true, value: "Acme" });
    expect(checkAccountName("é".repeat(100)).ok).toBe(true);
    // 100 code points, 200 UTF-16 units.
    expect(checkAccountName("😀".repeat(100)).ok).toBe(true);
    expect(checkAccountName("😀".repeat(101)).ok).toBe(false);
    expect(checkAccountName("").ok).toBe(false);
    expect(checkAccountName("a\u0007b").ok).toBe(false);
  });

  test("trims the white space of Go's strings.TrimSpace from account names", () => {
    // U+0085 is white space for Go but not for String.prototype.trim.
    expect(checkAccountName("\u0085Acme")).toEqual({
      ok: true,
      value: "Acme",
    });
    expect(checkAccountName("Acme\u0085")).toEqual({
      ok: true,
      value: "Acme",
    });
    expect(checkAccountName("\u0085").ok).toBe(false);
    expect(checkAccountName("\u0085")).toEqual({
      ok: false,
      error: "Enter a name.",
    });
    // Every other member of unicode.IsSpace.
    const spaces =
      "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000";
    expect(checkAccountName(`${spaces}Acme${spaces}`)).toEqual({
      ok: true,
      value: "Acme",
    });
    expect(checkAccountName(spaces)).toEqual({
      ok: false,
      error: "Enter a name.",
    });
    // Inside the name, U+0085 is a control character and still rejected.
    expect(checkAccountName("A\u0085c")).toEqual({
      ok: false,
      error: "Remove control characters from the name.",
    });
    expect(checkAccountName("A\u00a0c")).toEqual({
      ok: true,
      value: "A\u00a0c",
    });
    // U+FEFF is not white space for Go: it is kept, counted, and (as a
    // format character, not a control character) accepted.
    expect(checkAccountName("\ufeffAcme\ufeff")).toEqual({
      ok: true,
      value: "\ufeffAcme\ufeff",
    });
    expect(checkAccountName("\ufeff".repeat(100)).ok).toBe(true);
    expect(checkAccountName("\ufeff".repeat(101)).ok).toBe(false);
    expect(checkAccountName("\ufeff")).toEqual({
      ok: true,
      value: "\ufeff",
    });
  });

  test("checks invitation email addresses", () => {
    expect(checkEmail(" \tA@example.com\u0085")).toEqual({
      ok: true,
      value: "A@example.com",
    });
    for (const email of [
      "first.last+tag@example.co.uk",
      "a@b",
      "o'neil@host_name",
      "用户@例子.测试",
      "a@[192.0.2.1]",
      "a@[2001:db8::1]",
      "a@[::ffff:c000:201]",
      `${"é".repeat(126)}@b`,
    ]) {
      expect(checkEmail(email)).toEqual({ ok: true, value: email });
    }

    for (const email of [
      "nobody",
      "a@",
      "@b",
      "a@b@c",
      "a b@c",
      "a..b@example.test",
      ".a@b",
      "a.@b",
      "a@b..c",
      "a@.b",
      "a@b.",
      "<a@b>",
      "‹a@b›",
      "Someone <a@b>",
      '"a"@b',
      "a@[01.2.3.4]",
      "a@[256.2.3.4]",
      "a@[2001:db8::x]",
      "a@[IPv6:2001:db8::1]",
      "a@[fe80::1%eth0]",
      `${"a".repeat(250)}@b.co`,
      `${"é".repeat(126)}@bb`,
    ]) {
      expect(checkEmail(email)).toEqual({
        ok: false,
        error: "Enter an email address like name@example.com.",
      });
    }
  });

  test("checks the manual top-up limits with bigint micro-USD", () => {
    expect(checkTopUpAmount("25000")).toEqual({ ok: true, value: 25_000_000n });
    expect(checkTopUpAmount("10,000,000")).toEqual({
      ok: true,
      value: 10_000_000_000n,
    });
    expect(checkTopUpAmount("24990").ok).toBe(false);
    expect(checkTopUpAmount("10000010").ok).toBe(false);
    expect(checkTopUpAmount("30005").ok).toBe(false);
  });

  test("checks automatic top-up settings when enabled", () => {
    expect(
      checkAutoTopUp({
        enabled: true,
        threshold: "10000",
        amount: "25000",
        monthlyCap: "25000",
      }),
    ).toEqual({
      ok: true,
      value: {
        enabled: true,
        thresholdUsdMicros: 10_000_000n,
        amountUsdMicros: 25_000_000n,
        monthlyCapUsdMicros: 25_000_000n,
      },
    });
    const result = checkAutoTopUp({
      enabled: true,
      threshold: "9990",
      amount: "24990",
      monthlyCap: "",
    });
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(Object.keys(result.errors).sort()).toEqual([
        "amount",
        "monthlyCap",
        "threshold",
      ]);
    }
  });

  test("limits an enabled automatic top-up to 10,000,000 credits", () => {
    const withAmount = (amount: string, enabled = true) =>
      checkAutoTopUp({
        enabled,
        threshold: "10000",
        amount,
        monthlyCap: "20000000",
      });
    expect(withAmount("10000000")).toEqual({
      ok: true,
      value: {
        enabled: true,
        thresholdUsdMicros: 10_000_000n,
        amountUsdMicros: 10_000_000_000n,
        monthlyCapUsdMicros: 20_000_000_000n,
      },
    });
    expect(withAmount("10000010")).toEqual({
      ok: false,
      errors: { amount: "Enter at most 10,000,000." },
    });
    // A disabled setting keeps any whole-cent amount for a later enable.
    expect(withAmount("15000000", false)).toEqual({
      ok: true,
      value: {
        enabled: false,
        thresholdUsdMicros: 10_000_000n,
        amountUsdMicros: 15_000_000_000n,
        monthlyCapUsdMicros: 20_000_000_000n,
      },
    });
  });

  test("keeps disabled automatic top-up values with zero for empty fields", () => {
    expect(
      checkAutoTopUp({
        enabled: false,
        threshold: "",
        amount: "5000",
        monthlyCap: "",
      }),
    ).toEqual({
      ok: true,
      value: {
        enabled: false,
        thresholdUsdMicros: 0n,
        amountUsdMicros: 5_000_000n,
        monthlyCapUsdMicros: 0n,
      },
    });
    expect(
      checkAutoTopUp({
        enabled: false,
        threshold: "1001",
        amount: "",
        monthlyCap: "",
      }).ok,
    ).toBe(false);
  });

  test("limits every amount to the largest whole-cent int64 value", () => {
    const atMost = "Enter at most 9,223,372,036,854,770.";
    expect(checkAmount("9223372036854770")).toEqual({
      ok: true,
      value: 9_223_372_036_854_770_000n,
    });
    expect(checkAmount("9223372036854780")).toEqual({
      ok: false,
      error: atMost,
    });
    expect(checkAmount("99999999999999000")).toEqual({
      ok: false,
      error: atMost,
    });
    expect(checkAlertThreshold("9223372036854770").ok).toBe(true);
    expect(checkAlertThreshold("9223372036854780")).toEqual({
      ok: false,
      error: atMost,
    });
    // A smaller limit wins: the top-up amount keeps its 10,000,000-credit maximum.
    expect(checkAmount("10001000", { max: usd(10_000n) })).toEqual({
      ok: false,
      error: "Enter at most 10,000,000.",
    });
    expect(checkTopUpAmount("10001000")).toEqual({
      ok: false,
      error: "Enter at most 10,000,000.",
    });
    // A limit above the int64 bound does not raise it.
    expect(checkAmount("9223372036854780", { max: 10n ** 19n })).toEqual({
      ok: false,
      error: atMost,
    });
  });

  test("limits every automatic top-up amount to the int64 bound", () => {
    const atMost = "Enter at most 9,223,372,036,854,770.";
    const big = "9223372036854780";
    expect(
      checkAutoTopUp({
        enabled: true,
        threshold: big,
        amount: "25000",
        monthlyCap: big,
      }),
    ).toEqual({
      ok: false,
      errors: { threshold: atMost, monthlyCap: atMost },
    });
    expect(
      checkAutoTopUp({
        enabled: true,
        threshold: "10000",
        amount: "10001000",
        monthlyCap: "99999999999999000",
      }),
    ).toEqual({
      ok: false,
      errors: { amount: "Enter at most 10,000,000.", monthlyCap: atMost },
    });
    // The bound also applies to the kept values of a disabled setting.
    expect(
      checkAutoTopUp({
        enabled: false,
        threshold: "",
        amount: "",
        monthlyCap: big,
      }),
    ).toEqual({ ok: false, errors: { monthlyCap: atMost } });
    expect(
      checkAutoTopUp({
        enabled: false,
        threshold: "9223372036854770",
        amount: "",
        monthlyCap: "9223372036854770",
      }),
    ).toEqual({
      ok: true,
      value: {
        enabled: false,
        thresholdUsdMicros: 9_223_372_036_854_770_000n,
        amountUsdMicros: 0n,
        monthlyCapUsdMicros: 9_223_372_036_854_770_000n,
      },
    });
  });

  test("accepts alert thresholds of zero or multiples of 10 credits", () => {
    expect(checkAlertThreshold("0")).toEqual({ ok: true, value: 0n });
    expect(checkAlertThreshold("10500")).toEqual({
      ok: true,
      value: 10_500_000n,
    });
    expect(checkAlertThreshold("-1").ok).toBe(false);
    expect(checkAlertThreshold("1").ok).toBe(false);
  });
});

describe("credit increment guidance", () => {
  const wholeCents = source["validation.amountNotWholeCents"];

  test("explains the credit increment in every form on the first submission", () => {
    for (const typed of ["25001", "25005", "25,009"]) {
      expect(checkTopUpAmount(typed)).toEqual({ ok: false, error: wholeCents });
      expect(checkAlertThreshold(typed)).toEqual({
        ok: false,
        error: wholeCents,
      });
      expect(
        checkAutoTopUp({
          enabled: true,
          threshold: typed,
          amount: typed,
          monthlyCap: typed,
        }),
      ).toEqual({
        ok: false,
        errors: {
          threshold: wholeCents,
          amount: wholeCents,
          monthlyCap: wholeCents,
        },
      });
    }
  });

  test("accepts grouped and plain credits", () => {
    for (const typed of ["25000", "25,000"]) {
      expect(checkTopUpAmount(typed)).toEqual({ ok: true, value: 25_000_000n });
      expect(checkAlertThreshold(typed)).toEqual({
        ok: true,
        value: 25_000_000n,
      });
      expect(
        checkAutoTopUp({
          enabled: true,
          threshold: typed,
          amount: typed,
          monthlyCap: typed,
        }),
      ).toEqual({
        ok: true,
        value: {
          enabled: true,
          thresholdUsdMicros: 25_000_000n,
          amountUsdMicros: 25_000_000n,
          monthlyCapUsdMicros: 25_000_000n,
        },
      });
    }
  });

  test("keeps the required, invalid, minimum and maximum messages", () => {
    expect(checkTopUpAmount("")).toEqual({
      ok: false,
      error: source["validation.amountRequired"],
    });
    expect(checkTopUpAmount("abc")).toEqual({
      ok: false,
      error: source["validation.amountInvalid"],
    });
    expect(checkTopUpAmount("24990").ok).toBe(false);
    expect(checkTopUpAmount("10000010").ok).toBe(false);
  });
});

describe("format", () => {
  // Guards the TZ pin in rstest.config.ts: fixtures use UTC-midnight
  // timestamps that `formatDate` renders in the process time zone.
  test("runs in UTC", () => {
    // Check the zone, not the current offset: Europe/London also has offset 0
    // in winter.
    expect(Intl.DateTimeFormat().resolvedOptions().timeZone).toBe("UTC");
    expect(
      formatDate(timestampFromDate(new Date("2026-12-01T00:00:00Z"))),
    ).toBe("Dec 1, 2026");
  });

  test("keeps a timestamp just before midnight on the same day", () => {
    const beforeMidnight = timestampFromDate(new Date("2026-11-30T23:59:59Z"));
    for (const nanos of [999_000_000, 999_499_999, 999_500_000, 999_999_999]) {
      const timestamp = { ...beforeMidnight, nanos };
      expect(formatDate(timestamp)).toBe("Nov 30, 2026");
      expect(formatTime(timestamp)).toBe("Nov 30, 2026, 11:59 PM UTC");
    }
  });

  test("shows the time zone of a formatted time", () => {
    const zone = process.env.TZ;
    try {
      process.env.TZ = "America/Los_Angeles";
      expect(
        formatTime(timestampFromDate(new Date("2026-11-01T08:30:00Z")), "en"),
      ).toBe("Nov 1, 2026, 1:30 AM PDT");
      expect(
        formatTime(timestampFromDate(new Date("2026-11-01T09:30:00Z")), "en"),
      ).toBe("Nov 1, 2026, 1:30 AM PST");
      process.env.TZ = "UTC";
      expect(
        formatTime(timestampFromDate(new Date("2026-11-01T08:30:00Z")), "en"),
      ).toBe("Nov 1, 2026, 8:30 AM UTC");
    } finally {
      if (zone === undefined) delete process.env.TZ;
      else process.env.TZ = zone;
    }
  });

  test("moves across UTC years", () => {
    expect(addMonths({ year: 2026, month: 1 }, -1)).toEqual({
      year: 2025,
      month: 12,
    });
    expect(addMonths({ year: 2026, month: 12 }, 1)).toEqual({
      year: 2027,
      month: 1,
    });
  });

  test("formats UTC months with their full year in the selected language", () => {
    expect(formatMonth({ year: 99, month: 1 })).toBe("January 99");
    expect(formatMonth({ year: 2026, month: 1 })).toBe("January 2026");
    expect(formatMonth({ year: 2026, month: 11 })).toBe("November 2026");
    expect(formatMonth({ year: 2027, month: 12 })).toBe("December 2027");
    expect(formatMonth({ year: 2026, month: 11 }, "ja")).toBe("2026年11月");
  });

  test("formats the UTC month in a time zone west of UTC", () => {
    const zone = process.env.TZ;
    try {
      // The suite pins UTC, which hides a missing `timeZone` in formatMonth.
      process.env.TZ = "America/Los_Angeles";
      expect(Intl.DateTimeFormat().resolvedOptions().timeZone).not.toBe("UTC");
      expect(
        new Intl.DateTimeFormat("en", {
          year: "numeric",
          month: "long",
        }).format(new Date("2026-11-01T00:00:00Z")),
      ).toBe("October 2026");
      expect(formatMonth({ year: 2026, month: 11 })).toBe("November 2026");
    } finally {
      if (zone === undefined) delete process.env.TZ;
      else process.env.TZ = zone;
    }
  });

  test.each([
    [0n, "0"],
    [999n, "999"],
    [1_000n, "1,000"],
    [-1_000n, "-1,000"],
    [1_234_567n, "1,234,567"],
    [-1_234_567n, "-1,234,567"],
    [9_223_372_036_854_775_807n, "9,223,372,036,854,775,807"],
  ])("formats the exact count %s", (count, formatted) => {
    expect(formatCount(count)).toBe(formatted);
  });

  test("formats quantities with the unit of the meter", () => {
    expect(formatQuantity(1_048_576n, Meter.OWNSAND_RELAY_EGRESS)).toBe(
      "1,048,576 bytes",
    );
    expect(formatQuantity(5n, undefined)).toBe("5");
    expect(formatQuantity(1n, Meter.OWNSAND_CLASS_A_RPC)).toBe("1 call");
    expect(meterLabel("ownsand.class_b_rpc")).toBe("Class B API calls");
    expect(formatQuantity(1n, Meter.SANDRUN_CI_JOB)).toBe("1 job");
    expect(formatQuantity(2n, Meter.SANDFLOW_STEP)).toBe("2 steps");
    expect(formatQuantity(10000n, Meter.GATEWAY_INFERENCE)).toBe(
      "10,000 requests",
    );
    expect(formatQuantity(300n, Meter.SANDFLOW_R2_STORAGE)).toBe(
      "300 byte-seconds",
    );
    expect(meterLabel("sandflow.r2_storage")).toBe("Run history storage");
    expect(meterLabel("other.meter")).toBe("other.meter");
  });

  const quantityText = (lang: string, messages: typeof source) =>
    new Translator<MessageKey>(lang, messages, source);

  // Rounded to a `number`, these counts look like `1e18`, which ICU
  // classifies as `one` in French and Portuguese.
  test.each([
    1_000_000_000_000_000_000n,
    1_000_000_000_000_000_001n,
    -1_000_000_000_000_000_001n,
    2_000_000_000_000_000_000n,
    9_223_372_036_854_775_807n,
  ])("uses the plural unit for the large quantity %s", (quantity) => {
    for (const [lang, messages, unit] of [
      ["en", source, "byte-seconds"],
      ["fr", fr, "octets-secondes"],
      ["pt-BR", ptBR, "bytes-segundo"],
    ] as const) {
      const text = quantityText(lang, messages);
      expect(formatQuantity(quantity, Meter.OWNSAND_R2_STORAGE, text)).toBe(
        `${formatCount(quantity, lang)} ${unit}`,
      );
    }
  });

  test("keeps the singular unit for one", () => {
    for (const [lang, messages, unit] of [
      ["en", source, "byte-second"],
      ["fr", fr, "octet-seconde"],
      ["pt-BR", ptBR, "byte-segundo"],
    ] as const) {
      const text = quantityText(lang, messages);
      expect(formatQuantity(1n, Meter.OWNSAND_R2_STORAGE, text)).toBe(
        `1 ${unit}`,
      );
    }
  });
});

describe("invitation token", () => {
  test("reads the token from the fragment and removes the fragment", () => {
    const replaced: string[] = [];
    const token = takeTokenFromAddress(
      {
        hash: "#token=bai_abc",
        origin: "https://accounts.delino.io",
        pathname: "/billing/invitations/accept",
        search: "",
      },
      { replaceState: (_d, _t, url) => void replaced.push(String(url)) },
    );
    expect(token).toBe("bai_abc");
    expect(replaced).toEqual([
      "https://accounts.delino.io/billing/invitations/accept",
    ]);
    expect(tokenFromFragment("#other=1")).toBeUndefined();
    expect(tokenFromFragment("#token=")).toBeUndefined();
  });

  test("drops the stored token only when the address carries a new one", () => {
    const history = { replaceState: () => {} };
    const at = (hash: string) => ({
      hash,
      origin: "https://accounts.delino.io",
      pathname: "/billing/invitations/accept",
      search: "",
    });
    window.sessionStorage.clear();
    pendingInvitation.save("bai_old");
    expect(openInvitationFromAddress(at(""), history)).toBeUndefined();
    expect(pendingInvitation.read()).toBe("bai_old");
    expect(openInvitationFromAddress(at("#other=1"), history)).toBeUndefined();
    expect(pendingInvitation.read()).toBe("bai_old");
    expect(openInvitationFromAddress(at("#token="), history)).toBeUndefined();
    expect(pendingInvitation.read()).toBe("bai_old");
    expect(openInvitationFromAddress(at("#token=bai_new"), history)).toBe(
      "bai_new",
    );
    expect(pendingInvitation.read()).toBeUndefined();
    window.sessionStorage.clear();
  });

  test("stores the pending token under one key and clears it", () => {
    const map = new Map<string, string>();
    const storage = {
      getItem: (k: string) => map.get(k) ?? null,
      setItem: (k: string, v: string) => void map.set(k, v),
      removeItem: (k: string) => void map.delete(k),
    };
    pendingInvitation.save("bai_x", storage);
    expect([...map.keys()]).toEqual([PENDING_INVITATION_KEY]);
    expect(pendingInvitation.read(storage)).toBe("bai_x");
    pendingInvitation.clear(storage);
    expect(pendingInvitation.read(storage)).toBeUndefined();
  });
});

describe("uuidV7", () => {
  test("encodes the time and the version", () => {
    const id = uuidV7(0x0193a1b2c3d4);
    expect(id).toMatch(
      /^0193a1b2-c3d4-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
    );
  });
});

describe("sameBillingAccountId", () => {
  const id = "0193a1b2-c3d4-7abc-8def-0123456789ab";
  test("matches the same UUID regardless of letter case", () => {
    expect(sameBillingAccountId(id, id)).toBe(true);
    expect(sameBillingAccountId(id.toUpperCase(), id)).toBe(true);
    expect(
      sameBillingAccountId(id, "0193A1B2-c3d4-7ABC-8def-0123456789AB"),
    ).toBe(true);
  });
  test("rejects a different UUID", () => {
    expect(
      sameBillingAccountId(id, "0193a1b2-c3d4-7abc-8def-0123456789ac"),
    ).toBe(false);
  });
  test("reads a mixed-case path through parseRoute", () => {
    const route = parseRoute("/billing/0193A1B2-c3d4-7ABC-8def-0123456789AB");
    expect(route.id).toBe(RouteId.BillingAccount);
    if (route.id === RouteId.BillingAccount) {
      expect(sameBillingAccountId(route.billingAccountId, id)).toBe(true);
    }
  });
});

describe("amount input guidance in every language", () => {
  const catalogs = {
    en: source,
    ko,
    ja,
    "zh-Hans": zhHans,
    es,
    fr,
    de,
    "pt-BR": ptBR,
  } as const;
  const registered = locales.locales.map(({ lang }) => lang).sort();
  test("covers every registered language", () => {
    expect(Object.keys(catalogs).sort()).toEqual(registered);
  });

  describe.each(Object.entries(catalogs))("%s", (lang, messages) => {
    const text = new Translator<MessageKey>(lang, messages, source);

    test("shows an example that the matching validator accepts", () => {
      const example = AMOUNT_INPUT_EXAMPLE_USD_MICROS;
      const guidance = withAmountInputGuidance(undefined, example, text);
      expect(guidance).toContain("25,000");
      expect(guidance).not.toContain("{");
      const typed = "25,000";
      expect(checkTopUpAmount(typed, text)).toEqual({
        ok: true,
        value: 25_000_000n,
      });
      expect(checkAlertThreshold(typed, text)).toEqual({
        ok: true,
        value: 25_000_000n,
      });
      const cap = MONTHLY_CAP_INPUT_EXAMPLE_USD_MICROS;
      // Every field example, with or without grouping, is a valid entry.
      for (const micros of [example, cap]) {
        for (const entry of [
          formatCreditInputSyntax(micros),
          formatCreditInputSyntax(micros).replaceAll(",", ""),
        ]) {
          expect(parseCredits(entry)).toEqual({ ok: true, micros });
        }
      }
      // The automatic top-up example values pass together, and the cap
      // example is at least the largest allowed top-up amount.
      expect(
        checkAutoTopUp(
          {
            enabled: true,
            threshold: "25,000",
            amount: "25,000",
            monthlyCap: formatCreditInputSyntax(cap),
          },
          text,
        ),
      ).toEqual({
        ok: true,
        value: {
          enabled: true,
          thresholdUsdMicros: 25_000_000n,
          amountUsdMicros: 25_000_000n,
          monthlyCapUsdMicros: cap,
        },
      });
      expect(cap).toBe(TOP_UP_MAX_USD_MICROS);
    });

    test("suggests the monthly cap example in the invalid-format error", () => {
      const cap = MONTHLY_CAP_INPUT_EXAMPLE_USD_MICROS;
      const expected = formatCreditInputSyntax(cap);
      const suggested =
        messages["validation.amountInvalid"].match(/\d[\d,]*/gu) ?? [];
      expect(suggested).toEqual([expected]);
      const typed = suggested[0]!;
      expect(parseCredits(typed)).toEqual({ ok: true, micros: cap });
      expect(
        checkAutoTopUp(
          {
            enabled: true,
            threshold: formatCreditInputSyntax(
              AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS,
            ),
            amount: expected,
            monthlyCap: typed,
          },
          text,
        ),
      ).toEqual({
        ok: true,
        value: {
          enabled: true,
          thresholdUsdMicros: AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS,
          amountUsdMicros: cap,
          monthlyCapUsdMicros: cap,
        },
      });
    });

    test("shows limits in the error as amounts the parser accepts", () => {
      const errors = {
        topUpMin: checkTopUpAmount("24990", text),
        topUpMax: checkTopUpAmount("10,000,010", text),
        threshold: checkAutoTopUp(
          {
            enabled: true,
            threshold: "9990",
            amount: "25000",
            monthlyCap: "25000",
          },
          text,
        ),
        cap: checkAutoTopUp(
          {
            enabled: true,
            threshold: "10000",
            amount: "50000",
            monthlyCap: "40000",
          },
          text,
        ),
      };
      const shown = (value: unknown): string => {
        const checked = value as {
          error?: string;
          errors?: Record<string, string>;
        };
        return checked.error ?? Object.values(checked.errors ?? {}).join(" ");
      };
      for (const [micros, message] of [
        [TOP_UP_MIN_USD_MICROS, shown(errors.topUpMin)],
        [TOP_UP_MAX_USD_MICROS, shown(errors.topUpMax)],
        [AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS, shown(errors.threshold)],
        [usd(50n), shown(errors.cap)],
      ] as const) {
        const typed = formatCreditInputSyntax(micros);
        expect(message).toContain(typed);
        expect(parseCredits(typed)).toEqual({ ok: true, micros });
      }
      expect(AUTO_TOP_UP_MIN_AMOUNT_USD_MICROS).toBe(TOP_UP_MIN_USD_MICROS);
    });

    test("keeps the displayed limits localized", () => {
      expect(formatCredits(TOP_UP_MAX_USD_MICROS, text)).toContain(
        new Intl.NumberFormat(lang).format(10_000_000n),
      );
    });
  });
});
