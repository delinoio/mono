// SPDX-License-Identifier: Apache-2.0
// Test and test-data paths outside Markdown documents. Shared by the planner
// and the change-coverage check so both agree on the paths that tests own.

const TestPathPattern =
  /(_test\.go|\.test\.[cm]?[jt]sx?|\.spec\.[cm]?[jt]sx?)$|(^|\/)(e2e(-api)?|testdata|__tests__|tests?)\/|(^|\/)tests?\.rs$/;

export function isTestPath(path) {
  return TestPathPattern.test(path);
}
