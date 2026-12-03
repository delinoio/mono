// SPDX-License-Identifier: Apache-2.0
import { Tabs, TabsPanel, TabsTab } from "./tabs.tsx";

enum Section {
  First = "first",
  Second = "second",
}

export function InferredValue() {
  return (
    <Tabs
      value={Section.First}
      defaultValue={Section.Second}
      onValueChange={(value) => {
        const selected: Section | null = value;
        // @ts-expect-error The callback value can be null.
        value.toUpperCase();
        selected?.toUpperCase();
      }}
    >
      <TabsTab value={Section.First}>First</TabsTab>
      <TabsPanel value={Section.First}>First</TabsPanel>
    </Tabs>
  );
}

export function ExplicitValue() {
  return (
    <Tabs<Section>
      value={Section.Second}
      onValueChange={(value) => {
        const selected: Section | null = value;
        void selected;
      }}
    />
  );
}

export function UnrelatedValue() {
  // @ts-expect-error The value is not part of the explicit union.
  void (<Tabs<Section> value="third" />);
  // @ts-expect-error The default value is not part of the explicit union.
  void (<Tabs<Section> defaultValue="third" />);
  void (
    <Tabs<Section>
      // @ts-expect-error The callback receives the explicit union, not a number.
      onValueChange={(value: number | null) => void value}
    />
  );
}

export function UntypedValue() {
  return (
    <Tabs
      value="anything"
      onValueChange={(value) => {
        const selected: string | null = value;
        void selected;
      }}
    />
  );
}
