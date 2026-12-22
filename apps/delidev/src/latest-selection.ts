// SPDX-License-Identifier: Apache-2.0

/**
 * Orders overlapping selections. Each call supersedes the earlier ones, and
 * only the latest selection reports its failure.
 */
export function createLatestSelection() {
  let latest = 0;
  return (request: Promise<void>, onFailure: (error: unknown) => void) => {
    const selection = ++latest;
    request.catch((error: unknown) => {
      if (selection === latest) onFailure(error);
    });
  };
}
