// SPDX-License-Identifier: Apache-2.0

/**
 * Session storage key that keeps cached reads fresh for the whole page
 * lifetime, so only the invalidation after a runner profile save can refetch
 * the cached Dev Sessions list. The value is only a marker.
 */
export const DEV_SESSION_PROFILE_RENAME_FRESHNESS_FIXTURE =
  "sandrun-e2e-dev-session-profile-rename-freshness";
