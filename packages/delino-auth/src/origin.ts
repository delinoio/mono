// SPDX-License-Identifier: Apache-2.0

/** Validates the written form of an HTTP or HTTPS origin and returns its normalized origin. */
export function resolveOrigin(
  name: string,
  value: string | undefined,
  fallback: string,
): string {
  const input = value?.trim() || fallback;
  let url: URL;
  try {
    url = new URL(input);
  } catch {
    throw new Error(`${name} is not a valid URL`);
  }
  if (url.username !== "" || url.password !== "") {
    throw new Error(`${name} must not contain credentials`);
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") {
    throw new Error(`${name} must use http or https`);
  }
  // URL parsing can remove dot segments and treat backslashes as slashes.
  // Check the written form so a value that hides a path still fails.
  const authority = /^https?:\/\/([^/?#\\]+)\/?$/i.exec(input)?.[1];
  if (url.pathname !== "/" || authority === undefined) {
    throw new Error(
      `${name} must be an origin without a path, query or fragment`,
    );
  }
  // The URL parser drops empty user information, embedded ASCII tabs and line
  // breaks, and leading or trailing C0 control characters. Reject all C0
  // control characters and DEL in the written authority, so that a control
  // character after a colon cannot hide an empty port from the check below.
  if (/[@\u0000-\u001f\u007f]/.test(authority)) {
    throw new Error(
      `${name} must use an authority without @ or control characters`,
    );
  }
  // The URL parser also drops a colon with no port.
  if (authority.endsWith(":")) {
    throw new Error(`${name} must specify a port after the colon`);
  }
  return url.origin;
}

/**
 * Returns the normalized origin of a value written as an HTTPS origin or a
 * loopback HTTP origin, without surrounding whitespace or user information.
 */
export function secureOrigin(value: string): string {
  const url = new URL(value);
  if (
    !/^https?:\/\/[^@/?#\\\s]+\/?$/i.test(value) ||
    (url.protocol !== "https:" &&
      !["127.0.0.1", "localhost", "[::1]"].includes(url.hostname))
  ) {
    throw new Error("Configure an HTTPS origin or a loopback address");
  }
  return url.origin;
}
