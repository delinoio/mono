// SPDX-License-Identifier: Apache-2.0
import { Select, SelectOption } from "delino-ui/select";
import type { ServicePages } from "../queries.ts";
import { useI18n } from "../i18n.ts";

/** Loads the next page of the entries. No service entry has this ID. */
const MORE = "\u0000more";

/** Selects the organization, project or zone. One entry needs no choice. */
export function Picker<T>({
  label,
  view,
  selected,
  idOf,
  nameOf,
  onSelect,
}: {
  label: string;
  view: Pick<ServicePages<T>, "data" | "loadMore">;
  selected: T | undefined;
  idOf: (entry: T) => string;
  nameOf: (entry: T) => string;
  onSelect: (id: string) => void;
}) {
  const { t } = useI18n();
  const { data = [], loadMore } = view;
  // Without a selection, the user can still select another entry.
  if (data.length === 0) return null;
  if (selected !== undefined && data.length < 2 && !loadMore) return null;
  return (
    <Select
      label={label}
      placeholder={label}
      value={selected === undefined ? null : idOf(selected)}
      onValueChange={(value) => {
        if (value === MORE) loadMore?.();
        else if (value !== null) onSelect(value);
      }}
    >
      {data.map((entry) => (
        <SelectOption
          key={idOf(entry)}
          value={idOf(entry)}
          label={nameOf(entry)}
        >
          {nameOf(entry)}
        </SelectOption>
      ))}
      {loadMore ? (
        <SelectOption value={MORE} label={t("common.showMore")}>
          {t("common.showMore")}
        </SelectOption>
      ) : null}
    </Select>
  );
}
