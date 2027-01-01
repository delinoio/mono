// SPDX-License-Identifier: Apache-2.0
export const SNAPSHOT_EXPORT_REFRESH_FIXTURE =
  "ownsand-e2e-snapshot-export-refresh";
export const SNAPSHOT_DELETE_STATES_FIXTURE =
  "ownsand-e2e-snapshot-delete-states";
export const SNAPSHOT_EXPORTING_ID = "0193a000-0000-7000-8000-0000000000d2";
export const SNAPSHOT_EXPORTED_ID = "0193a000-0000-7000-8000-0000000000d3";
export const SNAPSHOT_COLLISION_FIXTURE = "ownsand-e2e-snapshot-id-collision";
export const FIRST_COLLIDING_SNAPSHOT_ID =
  "0193a001-0000-7000-8000-000000001234";
export const SECOND_COLLIDING_SNAPSHOT_ID =
  "0193a001-0000-7000-8000-000000011234";
export const TEMPLATE_COLLISION_FIXTURE = "ownsand-e2e-template-id-collision";
export const FIRST_COLLIDING_TEMPLATE_ID =
  "01999aaa-bbbb-7ccc-8ddd-000000210000";
export const SECOND_COLLIDING_TEMPLATE_ID =
  "01999aaa-bbbb-7ccc-8ddd-000000220000";
export const COLLIDING_TEMPLATE_NAMES = [
  "Example Name",
  "Example  Name",
] as const;
export const TEMPLATE_ROW_LAYOUT_FIXTURE = "ownsand-e2e-template-row-layout";
export const TEMPLATE_ROW_LAYOUT_NAMES = ["Base", "W".repeat(100)] as const;
export const TEMPLATE_ROW_LAYOUT_IDS = [
  "01999aaa-bbbb-7ccc-8ddd-000000230000",
  "01999aaa-bbbb-7ccc-8ddd-000000240000",
] as const;
