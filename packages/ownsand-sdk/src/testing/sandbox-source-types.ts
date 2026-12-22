// SPDX-License-Identifier: Apache-2.0
// Compile-time checks of `SandboxSourceInput`. `pnpm typecheck` compiles this
// file with `exactOptionalPropertyTypes` (tsconfig.exact-optional.json); the
// SDK's own sources do not compile under that flag, so the checks cannot live
// in `client.test.ts`. The file has no runtime behavior.
import { BaseImage } from "@delino/ownsand-protos/v1/common_pb";
import type { SandboxSourceInput } from "../sandbox-source.ts";

const snapshotId = "0192f4b6-7c3a-7def-8abc-0123456789ac";
const templateId = "0192f4b6-7c3a-7def-8abc-0123456789ad";
const baseImage = BaseImage.LINUX;

// Each active selector compiles with the others omitted.
export const omitted: SandboxSourceInput[] = [
  { baseImage },
  { snapshotId },
  { templateId },
];

// Each active selector compiles with the others explicitly `undefined`.
export const explicitUndefined: SandboxSourceInput[] = [
  { baseImage, snapshotId: undefined, templateId: undefined },
  { baseImage: undefined, snapshotId, templateId: undefined },
  { baseImage: undefined, snapshotId: undefined, templateId },
  { baseImage, snapshotId: undefined },
  { baseImage: undefined, snapshotId },
  { snapshotId, templateId: undefined },
  { baseImage: undefined, templateId },
];

// Two or three defined selectors do not compile.
export const conflicts: SandboxSourceInput[] = [
  // @ts-expect-error A source cannot define both a base image and a snapshot.
  { baseImage, snapshotId },
  // @ts-expect-error A source cannot define both a base image and a template.
  { baseImage, templateId },
  // @ts-expect-error A source cannot define both a snapshot and a template.
  { snapshotId, templateId },
  // @ts-expect-error A source cannot define all three selectors.
  { baseImage, snapshotId, templateId },
];

// A source that defines no selector does not compile.
// @ts-expect-error A source must define one selector.
export const empty: SandboxSourceInput = {};
// @ts-expect-error An undefined selector alone does not define a source.
export const onlyUndefined: SandboxSourceInput = { baseImage: undefined };
