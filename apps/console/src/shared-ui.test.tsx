// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationSchema,
} from "@delino/accounts-protos/v1/organization_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import {
  Detail as OwnSandDetail,
  Empty as OwnSandEmpty,
  ShortId as OwnSandShortId,
  TableRegion as OwnSandTableRegion,
} from "../products/ownsand/src/components/ui.tsx";
import { More as SandFlowMore } from "../products/sandflow/src/ui.tsx";
import { I18nProvider as SandFlowI18nProvider } from "../products/sandflow/src/i18n.ts";
import { ShortId as SandRunShortId } from "../products/sandrun/src/components/ui.tsx";
import { ConsoleSidebar } from "./Shell.tsx";

afterEach(cleanup);

describe("Shared delino-ui adoption in Console", () => {
  test("ConsoleSidebar uses AppSidebarContextHeader and shared icons", async () => {
    const initial = await loadInitialLanguage();
    const org = create(OrganizationSchema, {
      organizationId: "0195f8b0-4c9d-7e2f-8a11-3c4d5e6f7a8b",
      name: "Acme",
      slug: "acme",
      kind: OrganizationKind.TEAM,
      membership: {
        role: OrganizationRole.OWNER,
      },
    });

    const { container } = render(
      <I18nProvider initial={initial}>
        <ConsoleSidebar
          org={org}
          activeSection="overview"
          onCreateOrganization={() => {}}
        />
      </I18nProvider>,
    );

    expect(container.querySelector(".dui-sidebar-context-header")).toBeTruthy();
    expect(container.querySelector("svg.dui-icon")).toBeTruthy();
  });

  test("Product UI wrappers delegate to shared delino-ui primitives", () => {
    const longId = "0195f8b0-4c9d-7e2f-8a11-3c4d5e6f7a8b";
    const { container } = render(
      <>
        <OwnSandEmpty title="No sandboxes">Create one.</OwnSandEmpty>
        <OwnSandTableRegion label="Devices">
          <table>
            <tbody>
              <tr>
                <td>Node 1</td>
              </tr>
            </tbody>
          </table>
        </OwnSandTableRegion>
        <dl className="details">
          <OwnSandDetail term="ID">
            <OwnSandShortId id={longId} />
          </OwnSandDetail>
        </dl>
        <SandRunShortId id={longId} />
        <SandFlowI18nProvider
          initial={{ lang: "en", messages: { more: "Load more" } }}
        >
          <SandFlowMore
            list={{
              hasNextPage: true,
              isFetching: false,
              fetchNextPage: async () => {},
            }}
          />
        </SandFlowI18nProvider>
      </>,
    );

    expect(container.querySelector(".dui-empty-state")).toBeTruthy();
    expect(
      container.querySelector(".dui-table-region.table-wrap"),
    ).toBeTruthy();
    expect(container.querySelector(".dui-detail-item")).toBeTruthy();
    expect(container.querySelector(".dui-short-id-code")).toBeTruthy();
    expect(
      container.querySelector("details.dui-short-id.short-id > summary"),
    ).toBeTruthy();
    expect(
      screen
        .getByRole("button", { name: "Load more" })
        .classList.contains("dui-button"),
    ).toBe(true);
  });
});
