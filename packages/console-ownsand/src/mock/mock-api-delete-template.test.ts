// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;
const unknownTemplateId = "0193a000-0000-7000-8000-0000000000ff";

function snapshots(userId?: string) {
  return createClient(
    SnapshotService,
    createMockTransport(userId ? { userId } : {}),
  );
}

async function templateIds(client: ReturnType<typeof snapshots>) {
  const { templates } = await client.listTemplates({ organizationId });
  return templates.map((template) => template.templateId);
}

describe("mock DeleteTemplate template_id validation", () => {
  test.each([
    ["an empty", ""],
    ["a non-UUID", "not-a-uuid"],
    ["a UUID v4", "3b241101-e2bb-4255-8caf-4136c566a962"],
    ["a padded", ` ${MOCK_IDS.template}`],
  ])("rejects %s ID and keeps the seeded templates", async (_name, id) => {
    const client = snapshots();
    const before = await templateIds(client);
    expect(before).toContain(MOCK_IDS.template);

    await expect(
      client.deleteTemplate({ organizationId, templateId: id }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: expect.stringContaining("template_id"),
    });
    expect(await templateIds(client)).toEqual(before);
  });

  test("returns not found for a valid unknown UUID v7 in either hex case", async () => {
    const client = snapshots();
    const before = await templateIds(client);

    for (const templateId of [
      unknownTemplateId,
      unknownTemplateId.toUpperCase(),
    ]) {
      await expect(
        client.deleteTemplate({ organizationId, templateId }),
      ).rejects.toMatchObject({ code: Code.NotFound });
    }
    expect(await templateIds(client)).toEqual(before);
  });

  test.each([
    ["lower", MOCK_IDS.template],
    ["upper", MOCK_IDS.template.toUpperCase()],
  ])("deletes the existing template by its %s case ID", async (_name, id) => {
    const client = snapshots();
    await client.deleteTemplate({ organizationId, templateId: id });
    expect(await templateIds(client)).not.toContain(MOCK_IDS.template);
  });

  test("checks membership before the template ID", async () => {
    const client = snapshots("user-outside-acme");
    await expect(
      client.deleteTemplate({ organizationId, templateId: "" }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "organization not found",
    });
  });
});
