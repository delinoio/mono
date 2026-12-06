// SPDX-License-Identifier: Apache-2.0
import { createToggleGroupController } from "@ui-sdk/react/toggle";
import { Toggle, ToggleGroup, type ToggleGroupProps } from "./toggle.tsx";

enum Choice {
  Left = "left",
  Center = "center",
}

export function InferredValue() {
  return (
    <ToggleGroup
      value={[Choice.Left]}
      defaultValue={[Choice.Center]}
      onValueChange={(value) => {
        const selected: Choice[] = value;
        void selected;
        // @ts-expect-error The callback value is an array of the union.
        value.toUpperCase();
      }}
    >
      <Toggle value={Choice.Left}>Left</Toggle>
    </ToggleGroup>
  );
}

export function ExplicitValue() {
  return (
    <ToggleGroup<Choice>
      value={[Choice.Center]}
      onValueChange={(value) => {
        const selected: Choice[] = value;
        void selected;
      }}
    />
  );
}

export function UnrelatedValue() {
  // @ts-expect-error The value is not part of the explicit union.
  void (<ToggleGroup<Choice> value={["underline"]} />);
  // @ts-expect-error The default value is not part of the explicit union.
  void (<ToggleGroup<Choice> defaultValue={["underline"]} />);
  void (
    <ToggleGroup<Choice>
      // @ts-expect-error The callback receives the explicit union, not numbers.
      onValueChange={(value: number[]) => void value}
    />
  );
}

export function ControllerValue() {
  const controller = createToggleGroupController<Choice>();
  const props: ToggleGroupProps<Choice> = { controller };
  void controller.toggle(Choice.Left);
  // @ts-expect-error The controller only accepts the explicit union.
  void controller.toggle("underline");
  return <ToggleGroup<Choice> {...props} controller={controller} />;
}

export function UnrelatedController() {
  const controller = createToggleGroupController<"underline">();
  // @ts-expect-error The controller type must match the explicit union.
  void (<ToggleGroup<Choice> controller={controller} />);
}

export function UntypedValue() {
  const props: ToggleGroupProps = { value: ["anything"] };
  return (
    <ToggleGroup
      {...props}
      onValueChange={(value) => {
        const selected: string[] = value;
        void selected;
      }}
    />
  );
}
