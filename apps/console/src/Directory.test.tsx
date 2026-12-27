// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  OrganizationSchema,
  OrganizationKind,
  OrganizationRole,
  OrganizationService,
  Product,
  ProductRole,
} from "@delino/accounts-protos/v1/organization_pb";
import { afterEach, expect, rs, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ComponentProps } from "react";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import messages from "../i18n/messages/en.json";
import { callbackTarget, productTarget } from "./catalog.ts";
import { Directory } from "./Directory.tsx";
import { I18nProvider } from "./i18n.ts";

const owner = {
  membershipId: "owner",
  userId: "viewer",
  role: OrganizationRole.OWNER,
};
const personal = {
  organizationId: "me",
  name: "Personal",
  slug: "personal-me",
  membership: owner,
  kind: OrganizationKind.PERSONAL,
};
const team = {
  organizationId: "shared",
  name: "Studio",
  slug: "studio",
  membership: owner,
  kind: OrganizationKind.TEAM,
};
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
});

afterEach(() => {
  cleanup();
  client.clear();
});

function mount(
  path: string,
  methods: Partial<ServiceImpl<typeof OrganizationService>> = {},
  modules?: ComponentProps<typeof Directory>["modules"],
) {
  window.history.replaceState(null, "", path);
  const transport = createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizations: ({ pageToken }) =>
        pageToken
          ? { organizations: [team] }
          : { organizations: [personal], nextPageToken: "next" },
      ...methods,
    }),
  );
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>
          <Directory modules={modules} />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
}

test("a session link resolves the selected team and its current user", async () => {
  mount(
    "/studio/sandcrew/sessions/chat",
    {},
    {
      sandcrew: (org) => (
        <p>
          {org.organizationId}:{org.membership?.userId}
        </p>
      ),
    },
  );
  await screen.findByText("shared:viewer");
});

for (const path of [
  "/studio/sandrun/profiles",
  "/studio/ownsand/devices/abc",
]) {
  test("opens the resolved product at " + path, async () => {
    mount(
      path,
      {},
      {
        ownsand: (org) => <p>ownsand:{org.organizationId}</p>,
        sandrun: (org) => <p>sandrun:{org.organizationId}</p>,
      },
    );
    await screen.findByText(path.split("/")[2] + ":shared");
  });
}

test("a notification cannot fall back to another organization", async () => {
  mount("/orgs/unknown/sessions/01");
  await screen.findByRole("alert");
  expect(screen.queryByText("Personal")).toBeNull();
});

test("restores a local path once, never a different origin or callback", () => {
  for (const value of [
    "//example.com",
    "/\\example.com",
    "/a/..//example.com",
    "/callback",
    "/\t/example.com",
    "https://example.com",
  ]) {
    sessionStorage.setItem("console.return", value);
    expect(callbackTarget()).toBe("/");
  }
  sessionStorage.setItem("console.return", "/studio/settings/members");
  expect(callbackTarget()).toBe("/studio/settings/members");
  expect(callbackTarget()).toBe("/");
});

test("discards a directory response for a different identity", async () => {
  mount("/studio/", {
    listOrganizations: () => ({
      organizations: [
        { ...team, membership: { ...owner, userId: "new-user" } },
      ],
    }),
  });
  await screen.findByRole("alert");
  expect(screen.queryByText("Studio")).toBeNull();
});

test("selects the personal organization without recording activation", async () => {
  mount("/");
  await screen.findByRole("heading", { name: "Personal" });
  expect(screen.queryByText(messages.active)).toBeNull();
  expect(
    screen
      .getAllByRole("link", { name: "Gateway Cloud" })[0]
      .getAttribute("href"),
  ).toBe("/personal-me/gateway");
});

test("resolves a later page and preserves the team on switches", async () => {
  mount("/studio/ownsand");
  await screen.findByRole("heading", { name: "OwnSand", level: 1 });
  expect(
    screen.getByRole("link", { name: "SandCrew" }).getAttribute("href"),
  ).toBe("/studio/sandcrew");
});

test("mounts only the selected product with the resolved team ID", async () => {
  mount(
    "/studio/gateway",
    {},
    {
      gateway: (organization) => <p>Gateway: {organization.organizationId}</p>,
      sandflow: () => <p>Wrong module</p>,
    },
  );
  await screen.findByText("Gateway: shared");
  expect(screen.queryByText("Wrong module")).toBeNull();
  expect(
    screen.getByRole("link", { name: "SandFlow" }).getAttribute("href"),
  ).toBe("/studio/sandflow");
});

test("ignores a selection outside the signed-in directory", async () => {
  mount("/studio/");
  const selector = await screen.findByRole("combobox", {
    name: messages.organization,
  });
  const option = document.createElement("option");
  option.value = "unknown";
  selector.appendChild(option);
  fireEvent.change(selector, { target: { value: option.value } });
  expect(window.location.pathname).toBe("/studio/");
});

test("does not fall back to a personal product on an inaccessible route", async () => {
  mount("/studio/ownsand", {
    listOrganizations: () => ({
      organizations: [
        personal,
        {
          ...team,
          membership: {
            ...owner,
            role: OrganizationRole.ADMIN,
            grants: [{ product: Product.SANDRUN, role: ProductRole.MEMBER }],
          },
        },
      ],
    }),
  });
  await screen.findByRole("alert");
  expect(screen.queryByText("OwnSand")).toBeNull();
  expect(
    screen.getByRole("link", { name: "SandRun" }).getAttribute("href"),
  ).toBe("/studio/sandrun");
});

test("targets the member and product independently of organization role", async () => {
  const grants: unknown[] = [];
  mount("/studio/settings/permissions", {
    listOrganizationMembers: () => ({
      members: [
        {
          userId: "user",
          membershipId: "new-member",
          role: OrganizationRole.MEMBER,
        },
      ],
    }),
    setProductAccess: (request) => {
      grants.push(request);
      return {};
    },
  });
  fireEvent.change(await screen.findByLabelText("SandFlow"), {
    target: { value: String(ProductRole.ADMIN) },
  });
  await waitFor(() => expect(grants).toHaveLength(1));
  expect(grants[0]).toMatchObject({
    organizationId: "shared",
    membershipId: "new-member",
    grant: { product: Product.SANDFLOW, role: ProductRole.ADMIN },
  });
});

test("resolves only a granted product under the current slug", () => {
  const org = create(OrganizationSchema, team);
  expect(productTarget(org, ["ownsand", "settings"])).toBe(
    "/studio/ownsand/settings",
  );
  expect(productTarget(org, ["sandrun", "..", "settings"])).toBeUndefined();
  expect(productTarget(org, ["settings"])).toBeUndefined();
  expect(productTarget(undefined, ["sandcrew"])).toBeUndefined();
  expect(
    productTarget(
      create(OrganizationSchema, {
        ...team,
        membership: { ...owner, role: OrganizationRole.MEMBER },
      }),
      ["sandrun", "profiles"],
    ),
  ).toBeUndefined();
});

for (const [incoming, canonical] of [
  ["/products/sandflow", "/personal-me/sandflow"],
  ["/orgs/shared/ownsand/settings", "/studio/ownsand/settings"],
  ["/orgs/shared/sessions/abc", "/studio/sandcrew/sessions/abc"],
  ["/orgs/shared/sandcrew/sessions/abc", "/studio/sandcrew/sessions/abc"],
]) {
  test("resolves " + incoming + " after loading the directory", async () => {
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    mount(incoming);
    await waitFor(() => expect(replace).toHaveBeenCalledWith(canonical));
  });
}

test("asks to confirm member changes in full sentences", async () => {
  const prompts: string[] = [];
  const confirm = window.confirm;
  window.confirm = (message) => {
    prompts.push(String(message));
    return false;
  };
  try {
    mount("/studio/settings/members", {
      listOrganizationMembers: () => ({
        members: [
          {
            userId: "user",
            membershipId: "new-member",
            role: OrganizationRole.MEMBER,
          },
        ],
      }),
    });
    await screen.findByRole("button", { name: "Invite" });
    fireEvent.click(
      await screen.findByRole("button", { name: "Transfer ownership" }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect(prompts).toEqual([
      "Transfer ownership to user?",
      "Remove user?",
      "Delete Studio (studio)?",
    ]);
  } finally {
    window.confirm = confirm;
  }
});
