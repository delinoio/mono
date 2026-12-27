// SPDX-License-Identifier: Apache-2.0

/**
 * Session storage key that keeps the mock query client's cached reads fresh for
 * the GitHub unlink case. The case warms the Requests and Runners caches before
 * it unlinks the installation, so only the unlink's own cache reset may refresh
 * them, never cache age on a slow run.
 */
export const GITHUB_UNLINK_FRESHNESS_FIXTURE =
  "sandrun-e2e-github-unlink-freshness";
