// SPDX-License-Identifier: Apache-2.0

import { trimGoSpace } from "./go-space.ts";

// Invitation email addresses follow the Accounts API rules
// (servers/accounts-api/internal/api/validate.go, invitationEmail) and the
// checks of the Accounts web app (apps/accounts/src/forms.ts, checkEmail).
// Keep this module equal to the Accounts check: an address that Accounts
// accepts must reach the API, and an address that Accounts rejects must not be
// sent.

/** Upper limit of an email address in bytes (UTF-8). */
const MAX_EMAIL_BYTES = 254;

// Go's net/mail allows RFC 5322 dot-atoms, including non-ASCII Unicode
// scalar values, in both parts of a plain address.
const EMAIL_ATOM =
  /^[a-z0-9!#$%&'*+/=?^`_{|}~\u0080-\uD7FF\uE000-\u{10FFFF}-]+$/iu;
const IPV4_ADDRESS = /^(?:0|[1-9][0-9]{0,2})(?:\.(?:0|[1-9][0-9]{0,2})){3}$/;
const IPV6_CHARACTERS = /^[0-9a-f:.]+$/i;

/** Removes the white space at the start and the end like `strings.TrimSpace`. */
export function trimInvitationEmail(input: string): string {
  return trimGoSpace(input);
}

function isEmailDotAtom(value: string): boolean {
  return value.split(".").every((atom) => EMAIL_ATOM.test(atom));
}

function isEmailDomain(domain: string): boolean {
  if (isEmailDotAtom(domain)) return true;
  if (!domain.startsWith("[") || !domain.endsWith("]")) return false;

  // The Go version in go.mod parses the bracket contents as a bare IP address.
  const address = domain.slice(1, -1);
  if (IPV4_ADDRESS.test(address)) {
    return address.split(".").every((octet) => Number(octet) <= 255);
  }
  if (!IPV6_CHARACTERS.test(address)) return false;

  try {
    new URL(`http://[${address}]/`);
    return true;
  } catch {
    return false;
  }
}

export type InvitationEmailCheck =
  { ok: true; value: string } | { ok: false; reason: "required" | "invalid" };

/** Checks an invitation address like the Accounts API. */
export function checkInvitationEmail(input: string): InvitationEmailCheck {
  const email = trimInvitationEmail(input);
  if (email === "") {
    return { ok: false, reason: "required" };
  }
  const [local = "", domain = "", extra] = email.split("@", 3);
  // Pasted angle quotes can wrap an address. Go treats these Unicode
  // characters as part of the address and would send to a different mailbox.
  const hasAngleQuotes = email.startsWith("‹") && email.endsWith("›");
  if (
    new TextEncoder().encode(email).length > MAX_EMAIL_BYTES ||
    extra !== undefined ||
    hasAngleQuotes ||
    !isEmailDotAtom(local) ||
    !isEmailDomain(domain)
  ) {
    return { ok: false, reason: "invalid" };
  }
  return { ok: true, value: email };
}
