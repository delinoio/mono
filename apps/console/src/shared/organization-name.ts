// SPDX-License-Identifier: Apache-2.0

// Organization names follow the Accounts API rules
// (servers/accounts-api/internal/api/validate.go, billingAccountName):
// the server removes leading and trailing white space with Go's
// `strings.TrimSpace` (see `trimGoSpace`), then requires 1 to 100 Unicode
// code points.

import { trimGoSpace } from "./go-space.ts";

/** Upper limit of an organization name, in Unicode code points. */
export const MAX_ORGANIZATION_NAME_CODE_POINTS = 100;

/** Why an organization name field is rejected before the request. */
export enum OrganizationNameError {
  Blank = "blank",
  TooLong = "tooLong",
}

/** Trims an organization name like the Accounts API. */
export function trimOrganizationName(input: string): string {
  return trimGoSpace(input);
}

/** Checks an organization name like the Accounts API. */
export function organizationNameError(
  input: string,
): OrganizationNameError | undefined {
  const name = trimOrganizationName(input);
  if (name === "") return OrganizationNameError.Blank;
  if ([...name].length > MAX_ORGANIZATION_NAME_CODE_POINTS) {
    return OrganizationNameError.TooLong;
  }
  return undefined;
}
