// SPDX-License-Identifier: Apache-2.0

/**
 * Test time limit of the tests that run a production build of the site.
 *
 * The default limit of 120 seconds is too short for them. The first build of a
 * checkout has no Rspack persistent cache (`node_modules/.cache/rspack`), and
 * it takes about two to three times the CPU time of a later build. In the
 * nightly workflow this first build shares the 4-CPU runner with the other
 * browser suites. The `closest-file-404` test then reached the default limit
 * while it still made progress: it had loaded 10 of its 12 pages. The other
 * tests that build took up to 110 seconds there with a warm cache. The limit is
 * longer than the 240-second limit of the build process, so a stuck build fails
 * with its own error. Return to the default when a build with an empty cache
 * and the checks after it take less than one minute in the nightly workflow.
 */
export const PRODUCTION_BUILD_TEST_TIMEOUT = 300_000;
