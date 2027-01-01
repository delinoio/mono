// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { checkInvitationEmail } from "./invitation-email.ts";

test("checks invitation email addresses like Accounts", () => {
  expect(checkInvitationEmail(" \tA@example.com\u0085")).toEqual({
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
    expect(checkInvitationEmail(email)).toEqual({ ok: true, value: email });
  }

  expect(checkInvitationEmail(" \t\u0085 ")).toEqual({
    ok: false,
    reason: "required",
  });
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
    expect(checkInvitationEmail(email)).toEqual({
      ok: false,
      reason: "invalid",
    });
  }
});
