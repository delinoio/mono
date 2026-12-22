// SPDX-License-Identifier: Apache-2.0
import type { BaseImage } from "@delino/ownsand-protos/v1/common_pb";

/**
 * Exactly one defined sandbox source.
 *
 * Each inactive selector is `?: undefined`, not `?: never`: with
 * `exactOptionalPropertyTypes`, `never` rejects an explicit `undefined`,
 * although `createSandbox` treats an explicitly `undefined` selector as absent.
 * With the `undefined` form, a source that defines two selectors still fails
 * to compile, because each union member only allows its own selector to be
 * defined.
 *
 * This type lives in its own module so that the `exactOptionalPropertyTypes`
 * type check of `tsconfig.exact-optional.json` compiles only this module.
 */
export type SandboxSourceInput =
  | { baseImage: BaseImage; snapshotId?: undefined; templateId?: undefined }
  | { baseImage?: undefined; snapshotId: string; templateId?: undefined }
  | { baseImage?: undefined; snapshotId?: undefined; templateId: string };
