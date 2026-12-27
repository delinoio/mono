// SPDX-License-Identifier: Apache-2.0
import { ListNoun, MorePagesNotice, QueryBoundary } from "./ui.tsx";
import { useDevices } from "../devices.ts";
import { useI18n } from "../i18n.ts";

export function DeviceListNotice({
  list,
}: {
  list: ReturnType<typeof useDevices>;
}) {
  const { t } = useI18n();
  return (
    <QueryBoundary query={list.boundary} loading={t("devices.loading")}>
      {() => <MorePagesNotice noun={ListNoun.Devices} pages={list.pages} />}
    </QueryBoundary>
  );
}
