// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { agentChoiceLabels, agentOptionLabel } from "./agent-choice-labels.ts";

describe("agentChoiceLabels", () => {
  test("keeps unique names unchanged", () => {
    const labels = agentChoiceLabels([
      { id: "fast", name: "Fast", description: "Faster replies" },
      { id: "deep", name: "Deep", description: "Deeper analysis" },
    ]);
    expect([...labels]).toEqual([
      ["fast", "Fast"],
      ["deep", "Deep"],
    ]);
  });

  test("adds the description to choices with the same name", () => {
    const labels = agentChoiceLabels([
      {
        id: "model-a",
        name: "Opus",
        description: "Balanced speed",
      },
      {
        id: "model-b",
        name: "Opus",
        description: "Maximum reasoning",
      },
    ]);
    expect([...labels]).toEqual([
      ["model-a", "Opus (Balanced speed)"],
      ["model-b", "Opus (Maximum reasoning)"],
    ]);
  });

  test("adds the ID when the descriptions do not separate the choices", () => {
    const labels = agentChoiceLabels([
      { id: "model-a", name: "Opus", description: "Same description" },
      { id: "model-b", name: "Opus", description: "Same description" },
      { id: "model-c", name: "Sonnet", description: "" },
    ]);
    expect([...labels]).toEqual([
      ["model-a", "Opus (Same description) (model-a)"],
      ["model-b", "Opus (Same description) (model-b)"],
      ["model-c", "Sonnet"],
    ]);
  });

  test("adds the ID when duplicate choices have no description", () => {
    const labels = agentChoiceLabels([
      { id: "model-a", name: "Opus", description: "" },
      { id: "model-b", name: "Opus", description: "  " },
    ]);
    expect([...labels]).toEqual([
      ["model-a", "Opus (model-a)"],
      ["model-b", "Opus (model-b)"],
    ]);
  });

  test("separates names that look the same after whitespace collapses", () => {
    const labels = agentChoiceLabels([
      { id: "model-a", name: "Opus Pro", description: "" },
      { id: "model-b", name: "Opus  Pro", description: "" },
    ]);
    expect(new Set(labels.values()).size).toBe(2);
  });

  test("separates a choice from a reserved label", () => {
    const labels = agentChoiceLabels(
      [
        { id: "mode-a", name: "Agent default", description: "" },
        { id: "mode-b", name: "Plan", description: "" },
      ],
      ["Agent default"],
    );
    expect([...labels]).toEqual([
      ["mode-a", "Agent default (mode-a)"],
      ["mode-b", "Plan"],
    ]);
  });

  test("uses the ID for an empty name", () => {
    const labels = agentChoiceLabels([
      { id: "model-a", name: "", description: "First" },
    ]);
    expect([...labels]).toEqual([["model-a", "model-a"]]);
  });
});

describe("agentOptionLabel", () => {
  test("keeps a non-blank name", () => {
    expect(
      agentOptionLabel({
        id: "main",
        name: "Main model",
        description: "Main",
      }),
    ).toBe("Main model");
  });

  test("uses the description when the name is blank", () => {
    expect(
      agentOptionLabel({ id: "main", name: "  ", description: "Main model" }),
    ).toBe("Main model");
  });

  test("uses the ID when the name and description are blank", () => {
    expect(agentOptionLabel({ id: "main", name: "", description: "  " })).toBe(
      "main",
    );
  });
});
