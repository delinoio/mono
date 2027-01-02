// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationSchema,
  OrganizationService,
  Product,
  ProductRole,
} from "@delino/accounts-protos/v1/organization_pb";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  QueryClient,
  QueryClientProvider,
  onlineManager,
} from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { lazy, Suspense, type ComponentProps } from "react";
import de from "../i18n/messages/de.json";
import messages from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import GatewayCloud from "../products/gateway-cloud/src/embed.tsx";
import { App } from "./App.tsx";
import {
  callbackTarget,
  organizationPath,
  productTarget,
  sameOrganizationId,
} from "./catalog.ts";
import { Directory } from "./Directory.tsx";
import { I18nProvider } from "./i18n.ts";
import { CreateOrganizationDialog } from "./Shell.tsx";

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
const invitationId = "018f0c1a-2b3c-7d4e-8f90-123456789abc";
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
});
const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

function forcedColorsDeclarations(selector: string): string {
  const marker = "@media (forced-colors: active)";
  expect(css).toContain(marker);
  let declarations = "";
  for (
    let start = css.indexOf(marker);
    start !== -1;
    start = css.indexOf(marker, start + marker.length)
  ) {
    const open = css.indexOf("{", start);
    if (open === -1) break;
    let depth = 0;
    let end = css.length;
    for (let index = open; index < css.length; index += 1) {
      if (css[index] === "{") depth += 1;
      else if (css[index] === "}") {
        depth -= 1;
        if (depth === 0) {
          end = index;
          break;
        }
      }
    }
    const block = css.slice(open + 1, end);
    for (const match of block.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const selectors = match[1]!.split(",").map((value) => value.trim());
      if (selectors.includes(selector)) declarations += match[2]!;
    }
  }
  return declarations;
}

afterEach(() => {
  onlineManager.setOnline(true);
  cleanup();
  client.clear();
});

function mount(
  path: string,
  methods: Partial<ServiceImpl<typeof OrganizationService>> = {},
  modules?: ComponentProps<typeof Directory>["modules"],
  language: { lang: string; messages: typeof messages } = {
    lang: "en",
    messages,
  },
) {
  window.history.replaceState(null, "", path);
  const transport = createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizations: ({ pageToken }) =>
        pageToken
          ? { organizations: [team] }
          : { organizations: [personal], nextPageToken: "next" },
      listOrganizationInvitations: () => ({}),
      ...methods,
    }),
  );
  render(
    <I18nProvider initial={language}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>
          <Directory modules={modules} />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
}

function mountGateway(path: string) {
  mount(
    path,
    {},
    {
      gateway: (organization) => (
        <GatewayCloud
          organizationId={organization.organizationId}
          organizationName={organization.name}
          organizationPath={organizationPath(organization.slug)}
          origin="https://gateway.api.delino.io"
          token={async () => "fixture"}
          lang="en"
          onSignOut={() => {}}
          onReset={() => {}}
        />
      ),
    },
  );
}

function mockGatewayReads() {
  return rs.spyOn(globalThis, "fetch").mockImplementation(async (_, init) => {
    const { action } = JSON.parse(String(init?.body ?? "{}"));
    return Response.json({
      resultJson: JSON.stringify(
        action === "identity.list"
          ? {
              Actor: "viewer",
              Users: [{ ID: "viewer" }],
              Workspaces: [{ ID: "workspace", Name: "Default" }],
              Permissions: {
                workspace: ["view", "use", "manage", "manage_keys"],
              },
            }
          : [],
      ),
    });
  });
}

async function chooseGatewayCloudWithEnter() {
  fireEvent.click(
    screen.getByRole("button", { name: "Switch product: Gateway Cloud" }),
  );
  const item = await screen.findByRole("menuitem", { name: "Gateway Cloud" });
  item.focus();
  fireEvent.keyDown(item, { key: "Enter" });
}

test("an enrollment link survives login and lists only OwnSand administrators", async () => {
  const path = "/ownsand/enroll/ABCDEFGHIJKLMNOPQRSTUVWXYZ";
  sessionStorage.setItem("console.return", path);
  expect(callbackTarget()).toBe(path);
  mount(path, {
    listOrganizations: () => ({
      organizations: [
        personal,
        team,
        {
          ...team,
          organizationId: "other",
          name: "Member only",
          slug: "other",
          membership: {
            ...owner,
            role: OrganizationRole.MEMBER,
            grants: [{ product: Product.OWNSAND, role: ProductRole.MEMBER }],
          },
        },
      ],
    }),
  });
  const choice = await screen.findByRole("link", { name: /Studio/ });
  expect(choice.getAttribute("href")).toBe("/orgs/studio" + path);
  expect(screen.getByRole("link", { name: /Personal/ })).toBeTruthy();
  expect(screen.queryByText(/Member only/)).toBeNull();
});

test("a session link resolves the selected team and its current user", async () => {
  mount(
    "/orgs/studio/sandcrew/sessions/chat",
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
  "/orgs/studio/sandrun/profiles",
  "/orgs/studio/ownsand/devices/abc",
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
    await screen.findByText(path.split("/")[3] + ":shared");
  });
}

test.each([
  "/studio/",
  "/personal-me/",
  "/studio/settings/members",
  "/studio/sandrun/profiles",
])(
  "rejects the old top-level slug route %s without redirecting",
  async (path) => {
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    mount(path, {}, { sandrun: () => <p>Team profiles</p> });
    await screen.findByText(messages.missing);
    expect(replace).not.toHaveBeenCalled();
    expect(screen.queryByText("Team profiles")).toBeNull();
  },
);

test("an empty organization path cannot select a team named undefined", async () => {
  mount("/orgs/", {
    listOrganizations: () => ({
      organizations: [personal, { ...team, slug: "undefined" }],
    }),
  });
  await screen.findByText(messages.missing);
});

test.each([
  "/orgs/studio/settings/other",
  "/orgs/studio/settings",
  "/orgs/studio/settings/members/extra",
  "/orgs/studio/unknown",
])("marks no sidebar destination current on invalid route %s", async (path) => {
  mount(path);
  await screen.findByText(messages.missing);
  expect(document.querySelectorAll('a[aria-current="page"]')).toHaveLength(0);
});

test("explains an access change on the catalog when SandCrew returns to it", async () => {
  mount("/orgs/studio/?left=1");
  await screen.findByRole("heading", { name: team.name });
  expect(screen.getByText(messages.organizationAccessChanged)).toBeTruthy();
  expect(window.location.search).toBe("");
});

test("explains an access change when the organization is no longer accessible", async () => {
  mount("/orgs/missing/?left=1");
  await screen.findByText(messages.missing);
  expect(screen.getByText(messages.organizationAccessChanged)).toBeTruthy();
  expect(window.location.search).toBe("");
});

test("the home logo returns from an unknown organization without reloading", async () => {
  mount("/orgs/unknown/sandrun");
  await screen.findByText(messages.missing);
  fireEvent.click(screen.getByRole("link", { name: "Delino Console" }));
  expect(window.location.pathname).toBe("/");
  expect(screen.getByRole("heading", { name: "Personal" })).toBeTruthy();
});

test("leaving a rejected GitHub setup discards the handoff document", async () => {
  using assign = rs
    .spyOn(window.location, "assign")
    .mockImplementation(() => {});
  mount("/github/setup");
  fireEvent.click(
    await screen.findByRole("link", { name: messages.backToOrganizations }),
  );
  expect(assign).toHaveBeenCalledWith("/");
});

test("a notification cannot fall back to another organization", async () => {
  mount("/orgs/unknown/sessions/01");
  await screen.findByText(messages.missing);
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
  sessionStorage.setItem("console.return", "/orgs/studio/settings/members");
  expect(callbackTarget()).toBe("/orgs/studio/settings/members");
  expect(callbackTarget()).toBe("/");
});

test("discards a directory response for a different identity", async () => {
  mount("/orgs/studio/", {
    listOrganizations: () => ({
      organizations: [
        { ...team, membership: { ...owner, userId: "new-user" } },
      ],
    }),
  });
  await screen.findByText(messages.failed);
  expect(screen.queryByText("Studio")).toBeNull();
});

test("selects the personal organization without recording activation", async () => {
  mount("/");
  await screen.findByRole("heading", { name: "Personal", level: 1 });
  expect(screen.queryByText(messages.active)).toBeNull();
  expect(screen.queryByText("Console")).toBeNull();
  expect(
    screen
      .getAllByRole("link", { name: "Gateway Cloud" })[0]
      .getAttribute("href"),
  ).toBe("/orgs/personal-me/gateway");
});

test.each([
  [
    "every product",
    owner,
    ["OwnSand", "SandRun", "SandCrew", "SandFlow", "Gateway Cloud"],
  ],
  [
    "a restricted product list",
    {
      ...owner,
      role: OrganizationRole.MEMBER,
      grants: [
        { product: Product.SANDRUN, role: ProductRole.MEMBER },
        { product: Product.SANDFLOW, role: ProductRole.ADMIN },
      ],
    },
    ["SandRun", "SandFlow"],
  ],
])(
  "names each catalog shortcut for its product with %s",
  async (_case, membership, names) => {
    mount("/orgs/studio/", {
      listOrganizations: () => ({
        organizations: [{ ...team, membership }],
      }),
    });
    await screen.findByRole("heading", { name: "Studio", level: 1 });

    const shortcuts = screen.getAllByRole("link", { name: /^Open / });
    expect(
      shortcuts.map((link) => link.getAttribute("aria-label")),
    ).toStrictEqual(names.map((name) => `Open ${name}`));
    for (const link of shortcuts)
      expect(link.textContent).toBe(`${messages.open}→`);
  },
);

test("shows one access status on each unavailable product card", async () => {
  mount("/orgs/studio/", {
    listOrganizations: () => ({
      organizations: [
        {
          ...team,
          membership: {
            ...owner,
            role: OrganizationRole.MEMBER,
            grants: [{ product: Product.OWNSAND, role: ProductRole.MEMBER }],
          },
        },
      ],
    }),
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  const cards = screen.getAllByRole("article");
  expect(cards).toHaveLength(5);
  for (const card of cards) {
    const statuses = within(card).queryAllByText(messages.noAccess);
    if (within(card).queryByRole("link", { name: /^Open / })) {
      expect(statuses).toEqual([]);
      expect(within(card).getByText(messages.member)).toBeTruthy();
    } else {
      expect(statuses).toHaveLength(1);
    }
  }
  expect(screen.getAllByText(messages.noAccess)).toHaveLength(4);
});

// Speech input matches what the user sees, so each translated shortcut name
// must contain the translated visible text.
test.each([de, messages, es, fr, ja, ko, ptBR, zhHans])(
  "keeps the visible shortcut text in the accessible name: $openProduct",
  (catalog) => {
    expect(catalog.openProduct).toContain("{name}");
    expect(catalog.openProduct.toLowerCase()).toContain(
      catalog.open.toLowerCase(),
    );
  },
);

test("stops at a repeated organization page token and offers a retry", async () => {
  const reads: string[] = [];
  mount("/orgs/studio/", {
    listOrganizations: ({ pageToken }) => {
      reads.push(pageToken);
      if (reads.length > 7) throw new Error("Too many directory reads");
      return { nextPageToken: pageToken === "A" ? "B" : "A" };
    },
  });

  await screen.findByText(messages.failed);
  expect(reads).toEqual(["", "A", "B"]);
  using reload = rs
    .spyOn(window.location, "reload")
    .mockImplementation(() => {});
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  expect(reload).toHaveBeenCalledTimes(1);
});

test("loads the team catalog after empty organization pages with fresh tokens", async () => {
  const reads: string[] = [];
  mount("/orgs/studio/", {
    listOrganizations: ({ pageToken }) => {
      reads.push(pageToken);
      if (!pageToken) return { nextPageToken: "A" };
      if (pageToken === "A") return { nextPageToken: "B" };
      return { organizations: [personal, team] };
    },
  });

  await screen.findByRole("heading", { name: "Studio", level: 1 });
  expect(reads).toEqual(["", "A", "B"]);
  expect(
    screen.getByRole("button", { name: "Organization: Studio" }),
  ).toBeTruthy();
});

test("resolves a later page and preserves the team on switches", async () => {
  mount("/orgs/studio/ownsand");
  await screen.findByRole("heading", { name: "OwnSand", level: 1 });
  expect(
    screen.getByRole("link", { name: "SandCrew" }).getAttribute("href"),
  ).toBe("/orgs/studio/sandcrew");
});

test.each([
  ["1280px", false],
  ["390px", true],
] as const)(
  "distinguishes product activation from selection in the sidebar and product menu at %s",
  async (_width, compact) => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        matches:
          compact &&
          (query === "(max-width: 900px)" || query === "(max-width: 760px)"),
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));

    const activationCases: {
      activations: { product: Product }[];
      ownSandActive: boolean;
      sandRunActive: boolean;
      ownSand: string;
      sandRun: string;
    }[] = [
      {
        activations: [],
        ownSandActive: false,
        sandRunActive: false,
        ownSand: messages.notActivated,
        sandRun: messages.notActivated,
      },
      {
        activations: [{ product: Product.OWNSAND }],
        ownSandActive: true,
        sandRunActive: false,
        ownSand: messages.active,
        sandRun: messages.notActivated,
      },
      {
        activations: [
          { product: Product.OWNSAND },
          { product: Product.SANDRUN },
        ],
        ownSandActive: true,
        sandRunActive: true,
        ownSand: messages.active,
        sandRun: messages.active,
      },
    ];

    for (const fixture of activationCases) {
      const org = { ...team, activations: fixture.activations };
      const listOrganizations = () => ({
        organizations: [personal, org],
      });

      mount("/orgs/studio/", { listOrganizations });
      await screen.findByRole("heading", { name: "Studio", level: 1 });
      if (compact) {
        fireEvent.click(
          screen.getByRole("button", { name: messages.openMenu }),
        );
      }
      const sidebar = await screen.findByRole("navigation", {
        name: messages.consoleNavigation,
      });
      for (const [name, description, active] of [
        ["OwnSand", fixture.ownSand, fixture.ownSandActive],
        ["SandRun", fixture.sandRun, fixture.sandRunActive],
      ] as const) {
        const link = within(sidebar).getByRole("link", {
          name,
          description,
        });
        expect(link.querySelectorAll(".console-active-dot")).toHaveLength(
          active ? 1 : 0,
        );
      }
      cleanup();
      client.clear();

      mount(
        "/orgs/studio/sandrun",
        { listOrganizations },
        { sandrun: () => <p>Empty SandRun workspace</p> },
      );
      await screen.findByText("Empty SandRun workspace");
      fireEvent.click(
        screen.getByRole("button", { name: "Switch product: SandRun" }),
      );
      const ownSandItem = await screen.findByRole("menuitem", {
        name: "OwnSand",
        description: fixture.ownSand,
      });
      const sandRunItem = screen.getByRole("menuitem", {
        name: "SandRun",
        description: fixture.sandRun,
      });
      expect(ownSandItem.getAttribute("aria-current")).toBeNull();
      expect(sandRunItem.getAttribute("aria-current")).toBe("true");
      expect(
        ownSandItem.querySelectorAll(".console-menu-current-dot"),
      ).toHaveLength(0);
      expect(
        sandRunItem.querySelectorAll(".console-menu-current-dot"),
      ).toHaveLength(1);
      expect(ownSandItem.querySelectorAll(".console-active-dot")).toHaveLength(
        fixture.ownSandActive ? 1 : 0,
      );
      expect(sandRunItem.querySelectorAll(".console-active-dot")).toHaveLength(
        fixture.sandRunActive ? 1 : 0,
      );
      cleanup();
      client.clear();
    }
  },
);

test("mounts only the selected product with a single-row breadcrumb product switcher", async () => {
  using assign = rs
    .spyOn(window.location, "assign")
    .mockImplementation(() => {});
  mount(
    "/orgs/studio/gateway",
    {},
    {
      gateway: (organization) => <p>Gateway: {organization.organizationId}</p>,
      sandflow: () => <p>Workflow library</p>,
    },
  );
  await screen.findByText("Gateway: shared");
  expect(screen.queryByText("Workflow library")).toBeNull();
  expect(screen.queryByText("Console")).toBeNull();

  // Single-row breadcrumb header includes both Organization and Product switchers.
  expect(
    screen.getByRole("button", { name: "Organization: Studio" }),
  ).toBeTruthy();
  const productSwitcher = screen.getByRole("button", {
    name: "Switch product: Gateway Cloud",
  });
  fireEvent.click(productSwitcher);

  const sandflowItem = await screen.findByRole("menuitem", {
    name: "SandFlow",
  });
  fireEvent.click(sandflowItem);
  expect(window.location.pathname).toBe("/orgs/studio/sandflow");
  expect(assign).not.toHaveBeenCalled();
  expect(screen.getByText("Workflow library")).toBeTruthy();
  expect(screen.queryByText("Gateway: shared")).toBeNull();
});

test("keeps the current organization marker when keyboard focus moves to another row", async () => {
  expect(forcedColorsDeclarations(".console-menu-current-dot")).toMatch(
    /background:\s*Highlight\s*;/,
  );

  const secondTeam = {
    ...team,
    organizationId: "workshop",
    name: "Workshop",
    slug: "workshop",
  };
  mount("/orgs/studio/", {
    listOrganizations: () => ({
      organizations: [personal, team, secondTeam],
    }),
  });

  const trigger = await screen.findByRole("button", {
    name: "Organization: Studio",
  });
  await act(async () => {
    fireEvent.click(trigger);
  });

  const menu = await screen.findByRole("menu");
  const currentItem = screen.getByRole("menuitem", { name: /Studio/ });
  const otherItem = screen.getByRole("menuitem", { name: /Personal/ });

  const expectCurrentMarker = () => {
    expect(currentItem.getAttribute("aria-current")).toBe("true");
    expect(
      currentItem.querySelectorAll(".console-menu-current-dot"),
    ).toHaveLength(1);
    expect(otherItem.getAttribute("aria-current")).toBeNull();
    expect(
      otherItem.querySelectorAll(".console-menu-current-dot"),
    ).toHaveLength(0);
  };
  expectCurrentMarker();

  await act(async () => {
    fireEvent.keyDown(menu, { key: "Home" });
  });
  expect(otherItem.hasAttribute("data-highlighted")).toBe(true);
  expect(currentItem.hasAttribute("data-highlighted")).toBe(false);
  expectCurrentMarker();
});

test("organization switcher switches organizations and opens the create dialog", async () => {
  using assign = rs
    .spyOn(window.location, "assign")
    .mockImplementation(() => {});
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  const created: unknown[] = [];
  mount("/orgs/studio/", {
    createOrganization: (request) => {
      created.push(request);
      return {
        organization: {
          ...team,
          organizationId: "new-org",
          name: request.name,
          slug: request.slug,
        },
      };
    },
  });

  const orgSwitcher = await screen.findByRole("button", {
    name: "Organization: Studio",
  });
  fireEvent.click(orgSwitcher);

  const personalItem = await screen.findByRole("menuitem", {
    name: /Personal/,
  });
  fireEvent.click(personalItem);
  expect(assign).toHaveBeenCalledWith("/orgs/personal-me/");

  // Reopen switcher and open the Create organization dialog.
  fireEvent.click(orgSwitcher);
  fireEvent.click(
    await screen.findByRole("menuitem", { name: messages.create }),
  );

  const dialog = await screen.findByRole("dialog");
  const nameInput = within(dialog).getByLabelText(messages.name);
  fireEvent.change(nameInput, { target: { value: "Acme Labs" } });
  expect(
    (within(dialog).getByLabelText(messages.slug) as HTMLInputElement).value,
  ).toBe("acme-labs");
  expect(
    within(dialog).getByText(/console\.delino\.io\/orgs\/acme-labs/),
  ).toBeTruthy();

  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.create }),
  );
  await waitFor(() => expect(created).toHaveLength(1));
  expect(created[0]).toMatchObject({ name: "Acme Labs", slug: "acme-labs" });
  expect(replace).toHaveBeenCalledWith("/orgs/acme-labs/");
});

test("organization switcher exposes full slugs for similar long team names", async () => {
  const prefix = "northwind-" + "a".repeat(52);
  const first = `${prefix}x`;
  const second = `${prefix}y`;
  mount("/orgs/studio/", {
    listOrganizations: () => ({
      organizations: [
        personal,
        team,
        {
          ...team,
          organizationId: "first",
          name: "Northwind Team",
          slug: first,
        },
        {
          ...team,
          organizationId: "second",
          name: "Northwind Team",
          slug: second,
        },
      ],
    }),
  });

  fireEvent.click(
    await screen.findByRole("button", { name: "Organization: Studio" }),
  );

  expect(
    (await screen.findByText(`/orgs/${first}`)).getAttribute("title"),
  ).toBe(`/orgs/${first}`);
  expect(screen.getByText(`/orgs/${second}`).getAttribute("title")).toBe(
    `/orgs/${second}`,
  );
});

async function submitCreateOrganization(name: string) {
  fireEvent.click(screen.getAllByRole("button", { name: messages.create })[0]);
  const dialog = await screen.findByRole("dialog");
  fireEvent.change(within(dialog).getByLabelText(messages.name), {
    target: { value: name },
  });
  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.create }),
  );
  return dialog;
}

test("creates an organization from Members and opens its Members page", async () => {
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    createOrganization: (request) => ({
      organization: {
        ...team,
        organizationId: "new-org",
        name: request.name,
        slug: request.slug,
      },
    }),
  });

  await screen.findByRole("heading", { name: messages.members, level: 1 });
  fireEvent.click(screen.getByRole("button", { name: "Organization: Studio" }));
  fireEvent.click(
    await screen.findByRole("menuitem", { name: messages.create }),
  );
  const dialog = await screen.findByRole("dialog");
  fireEvent.change(within(dialog).getByLabelText(messages.name), {
    target: { value: "Brand New" },
  });
  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.create }),
  );

  await waitFor(() =>
    expect(replace).toHaveBeenCalledWith("/orgs/brand-new/settings/members"),
  );
});

const dismissals: [string, (dialog: HTMLElement) => void][] = [
  [
    "history navigation",
    () => {
      window.history.pushState(null, "", "/orgs/studio/settings/billing");
      fireEvent(window, new PopStateEvent("popstate"));
    },
  ],
  ["Escape", (dialog) => fireEvent.keyDown(dialog, { key: "Escape" })],
  [
    "an outside press",
    () => {
      fireEvent.pointerDown(document.body);
      fireEvent.pointerUp(document.body);
      // The dialog swallows the click that ends the press.
      fireEvent.click(document.body);
    },
  ],
];

test.each(dismissals)(
  "a creation that finishes after %s keeps the current page",
  async (_, dismiss) => {
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    let release = () => {};
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const organizations = [personal, team];
    let requested = false;
    mount("/orgs/studio/", {
      listOrganizations: () => ({ organizations: [...organizations] }),
      createOrganization: async (request) => {
        requested = true;
        await gate;
        const organization = {
          ...team,
          organizationId: "new-org",
          name: request.name,
          slug: request.slug,
        };
        organizations.push(organization);
        return { organization };
      },
    });
    await screen.findByRole("heading", { name: "Studio", level: 1 });

    const dialog = await submitCreateOrganization("Acme Labs");
    await waitFor(() => expect(requested).toBe(true));
    dismiss(dialog);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    release();

    // The switcher lists the new team once the directory is read again.
    await waitFor(() => expect(client.isMutating()).toBe(0));
    fireEvent.click(
      screen.getByRole("button", { name: "Organization: Studio" }),
    );
    await screen.findByRole("menuitem", { name: /Acme Labs/ });
    expect(replace).not.toHaveBeenCalled();
  },
);

test.each(dismissals)(
  "reopening after %s discards the earlier creation error",
  async (_, dismiss) => {
    let requests = 0;
    mount("/orgs/studio/", {
      createOrganization: () => {
        requests += 1;
        throw new ConnectError("Slug is taken", Code.AlreadyExists);
      },
    });
    await screen.findByRole("heading", { name: "Studio", level: 1 });

    const failed = await submitCreateOrganization("Acme");
    await within(failed).findByRole("alert");
    dismiss(failed);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    fireEvent.click(
      screen.getAllByRole("button", { name: messages.create })[0],
    );
    const reopened = await screen.findByRole("dialog");
    expect(within(reopened).queryByRole("alert")).toBeNull();
    for (const label of [messages.name, messages.slug])
      expect(
        (within(reopened).getByLabelText(label) as HTMLInputElement).value,
      ).toBe("");

    fireEvent.change(within(reopened).getByLabelText(messages.name), {
      target: { value: "Acme" },
    });
    fireEvent.click(
      within(reopened).getByRole("button", { name: messages.create }),
    );
    await within(reopened).findByRole("alert");
    expect(requests).toBe(2);
  },
);

test("a dismissed pending creation leaves no state in the next dialog", async () => {
  let fail = () => {};
  const gate = new Promise<never>((_, reject) => {
    fail = () => reject(new ConnectError("Slug is taken", Code.AlreadyExists));
  });
  let requested = false;
  mount("/orgs/studio/", {
    createOrganization: () => {
      requested = true;
      return gate;
    },
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  const pending = await submitCreateOrganization("Acme");
  await waitFor(() => expect(requested).toBe(true));
  fireEvent.keyDown(pending, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  fireEvent.click(screen.getAllByRole("button", { name: messages.create })[0]);
  const reopened = await screen.findByRole("dialog");
  const name = within(reopened).getByLabelText(
    messages.name,
  ) as HTMLInputElement;
  expect(name.disabled).toBe(false);
  fireEvent.change(name, { target: { value: "Next Team" } });
  fail();
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(within(reopened).queryByRole("alert")).toBeNull();
  expect(name.value).toBe("Next Team");
});

test("names a taken organization URL at its field until the URL changes", async () => {
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  mount("/orgs/studio/", {
    createOrganization: (request) => {
      if (request.slug === "acme")
        throw new ConnectError(
          "organization slug is not available",
          Code.AlreadyExists,
        );
      return { organization: { ...team, slug: request.slug } };
    },
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  const dialog = await submitCreateOrganization("Acme");
  const taken = messages.slugTaken.replace("{slug}", "acme");
  expect((await within(dialog).findByRole("alert")).textContent).toBe(taken);
  expect(document.activeElement).toBe(
    within(dialog).getByLabelText(messages.slug),
  );
  expect(within(dialog).queryByText(messages.failed)).toBeNull();
  const slug = within(dialog).getByLabelText(messages.slug);
  expect(slug.getAttribute("aria-invalid")).toBe("true");

  fireEvent.change(slug, { target: { value: "acme-labs" } });
  expect(within(dialog).queryByText(taken)).toBeNull();
  expect(within(dialog).queryByRole("alert")).toBeNull();
  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.create }),
  );
  await waitFor(() => expect(replace).toHaveBeenCalledWith("/orgs/acme-labs/"));
});

test("keeps a taken organization URL warning across a failed retry", async () => {
  let attempts = 0;
  mount("/orgs/studio/", {
    createOrganization: () => {
      attempts += 1;
      if (attempts === 1)
        throw new ConnectError(
          "organization slug is not available",
          Code.AlreadyExists,
        );
      throw new ConnectError("database is down", Code.Unavailable);
    },
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  const dialog = await submitCreateOrganization("Acme");
  const taken = messages.slugTaken.replace("{slug}", "acme");
  expect((await within(dialog).findByRole("alert")).textContent).toBe(taken);
  const slug = within(dialog).getByLabelText(messages.slug) as HTMLInputElement;

  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.create }),
  );
  const failed = await within(dialog).findByText(messages.failed);
  expect(attempts).toBe(2);
  expect(document.activeElement).toBe(failed.closest("[role=alert]"));
  expect(within(dialog).getByText(taken)).toBeTruthy();
  expect(slug.getAttribute("aria-invalid")).toBe("true");
  expect(slug.value).toBe("acme");

  fireEvent.change(slug, { target: { value: "acme-labs" } });
  expect(within(dialog).queryByText(taken)).toBeNull();
  expect(slug.getAttribute("aria-invalid")).not.toBe("true");
  expect(within(dialog).getByText(messages.failed)).toBeTruthy();
});

test("keeps the general message for another creation failure", async () => {
  mount("/orgs/studio/", {
    createOrganization: () => {
      throw new ConnectError("database is down", Code.Unavailable);
    },
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  const dialog = await submitCreateOrganization("Acme");
  expect((await within(dialog).findByRole("alert")).textContent).toBe(
    messages.failed,
  );
  expect(document.activeElement).toBe(
    within(dialog).getByText(messages.failed).closest("[role=alert]"),
  );
  expect(
    within(dialog).getByLabelText(messages.slug).getAttribute("aria-invalid"),
  ).not.toBe("true");
});

test.each([
  ["filled from the name", "name", "Personal Team"],
  ["typed by hand", "slug", "personal-team"],
] as const)(
  "explains a reserved personal- URL %s without sending it",
  (_case, field, value) => {
    const onSubmit = rs.fn();
    render(
      <I18nProvider initial={{ lang: "en", messages }}>
        <CreateOrganizationDialog
          open
          onOpenChange={() => {}}
          pending={false}
          error={null}
          onSubmit={onSubmit}
        />
      </I18nProvider>,
    );
    const dialog = screen.getByRole("dialog");
    const name = within(dialog).getByLabelText(messages.name);
    const slug = within(dialog).getByLabelText(
      messages.slug,
    ) as HTMLInputElement;
    const create = within(dialog).getByRole("button", {
      name: messages.create,
    });
    if (field === "slug")
      fireEvent.change(name, { target: { value: "Operations" } });

    fireEvent.change(field === "name" ? name : slug, { target: { value } });
    expect(slug.value).toBe("personal-team");
    expect(within(dialog).getByText(messages.slugReserved)).toBeTruthy();
    expect(slug.getAttribute("aria-invalid")).toBe("true");
    fireEvent.click(create);
    expect(onSubmit).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(slug);

    fireEvent.change(slug, { target: { value: "personal" } });
    expect(within(dialog).queryByText(messages.slugReserved)).toBeNull();
    fireEvent.click(create);
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({ slug: "personal" }),
    );
  },
);

test.each([
  ["Personal Team", "personal-team"],
  ["Settings", "settings"],
  ["Products", "products"],
  ["New", "new"],
  ["Callback", "callback"],
  ["Invite", "invite"],
  ["API", "api"],
  ["Assets", "assets"],
] as const)(
  "explains the reserved URL from %s without sending it",
  async (name, reservedSlug) => {
    let requests = 0;
    mount("/orgs/studio/", {
      createOrganization: () => {
        requests += 1;
        throw new ConnectError(
          "invalid or reserved organization slug",
          Code.InvalidArgument,
        );
      },
    });
    await screen.findByRole("heading", { name: "Studio", level: 1 });

    const dialog = await submitCreateOrganization(name);
    const slug = within(dialog).getByLabelText(
      messages.slug,
    ) as HTMLInputElement;
    expect(slug.value).toBe(reservedSlug);
    expect(within(dialog).getByText(messages.slugReserved)).toBeTruthy();
    expect(slug.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(slug);
    expect(requests).toBe(0);
  },
);

test("does not fall back to a personal product on an inaccessible route", async () => {
  mount("/orgs/studio/ownsand", {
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
  await screen.findByText(messages.missing);
  expect(screen.queryByText("OwnSand")).toBeNull();
  expect(
    screen.getByRole("link", { name: "SandRun" }).getAttribute("href"),
  ).toBe("/orgs/studio/sandrun");
});

test("targets the member and product independently of organization role", async () => {
  const grants: unknown[] = [];
  mount("/orgs/studio/settings/permissions", {
    listOrganizationMembers: () => ({
      members: [
        owner,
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
  const sandflowTrigger = await screen.findByRole("combobox", {
    name: "user, SandFlow",
  });
  fireEvent.click(sandflowTrigger);
  const listbox = await screen.findByRole("listbox", {
    name: "user, SandFlow",
  });
  fireEvent.click(
    within(listbox).getByRole("option", { name: messages.admin }),
  );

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
    "/orgs/studio/ownsand/settings",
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
  ["/products/sandflow", "/orgs/personal-me/sandflow"],
  ["/orgs/shared/ownsand/settings", "/orgs/studio/ownsand/settings"],
  [
    "/orgs/shared/ownsand/settings?tab=billing",
    "/orgs/studio/ownsand/settings?tab=billing",
  ],
  [
    "/orgs/shared/ownsand/snapshots?tab=templates",
    "/orgs/studio/ownsand/snapshots?tab=templates",
  ],
  [
    "/products/ownsand/snapshots?tab=templates#list",
    "/orgs/personal-me/ownsand/snapshots?tab=templates#list",
  ],
  ["/orgs/shared/sessions/abc", "/orgs/studio/sandcrew/sessions/abc"],
  ["/orgs/shared/sandcrew/sessions/abc", "/orgs/studio/sandcrew/sessions/abc"],
]) {
  test("resolves " + incoming + " after loading the directory", async () => {
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    const list = rs.fn(() => ({ organizations: [personal, team] }));
    const showProduct = () => <p>Resolved product</p>;
    using push = rs.spyOn(window.history, "pushState");
    mount(
      incoming,
      { listOrganizations: list },
      {
        sandcrew: showProduct,
        sandflow: showProduct,
        ownsand: showProduct,
      },
    );
    await screen.findByText("Resolved product");
    expect(window.location.href).toBe(window.location.origin + canonical);
    expect(replace).not.toHaveBeenCalled();
    expect(push).not.toHaveBeenCalled();
    expect(list).toHaveBeenCalledTimes(1);
  });
}

test.each([
  "018f0000-0000-7000-8000-00000000abcd",
  "018F0000-0000-7000-8000-00000000ABCD",
])(
  "opens an organization deep link written as %s in either letter case",
  async (id) => {
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    mount(`/orgs/${id}/sandrun/profiles`, {
      listOrganizations: () => ({
        organizations: [
          personal,
          { ...team, organizationId: "018f0000-0000-7000-8000-00000000abcd" },
        ],
      }),
    });
    await waitFor(() =>
      expect(window.location.pathname).toBe("/orgs/studio/sandrun/profiles"),
    );
    expect(replace).not.toHaveBeenCalled();
  },
);

test("keeps UUID-shaped slugs separate from organization ID links", async () => {
  const id = "018f0000-0000-7000-8000-00000000abcd";
  const other = { ...team, slug: id };
  expect(productTarget(create(OrganizationSchema, other), ["sandrun"])).toBe(
    `/orgs/~${id}/sandrun`,
  );
  mount(
    `/orgs/~${id}/sandrun`,
    {
      listOrganizations: () => ({ organizations: [personal, other] }),
    },
    { sandrun: (org) => <p>Runner profiles for {org.organizationId}</p> },
  );
  await screen.findByText("Runner profiles for shared");
});

test("does not open a slug matching an inaccessible organization ID", async () => {
  const id = "018f0000-0000-7000-8000-00000000abcd";
  mount(
    `/orgs/${id}/sandrun`,
    {
      listOrganizations: () => ({
        organizations: [personal, { ...team, slug: id }],
      }),
    },
    { sandrun: () => <p>Team profiles</p> },
  );
  await screen.findByText(messages.missing);
  expect(screen.queryByText("Team profiles")).toBeNull();
});

test("does not match organization IDs that are not UUIDs without regard to case", () => {
  expect(sameOrganizationId("Shared", "shared")).toBe(false);
  expect(
    sameOrganizationId(
      "018F0000-0000-7000-8000-00000000ABCD",
      "018f0000-0000-7000-8000-00000000abcd",
    ),
  ).toBe(true);
});

test("asks to confirm member and organization changes in accessible AlertDialogs", async () => {
  const transfers: unknown[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({
      members: [
        owner,
        {
          userId: "user",
          membershipId: "new-member",
          role: OrganizationRole.MEMBER,
        },
      ],
    }),
    transferOrganizationOwnership: (request) => {
      transfers.push(request);
      return {};
    },
  });
  await screen.findByRole("button", { name: messages.inviteMember });

  // Transfer ownership confirmation dialog
  fireEvent.click(
    screen.getByRole("button", { name: "Transfer ownership to user" }),
  );
  let alertDialog = await screen.findByRole("alertdialog");
  expect(
    within(alertDialog).getByRole("heading", {
      name: "Transfer ownership to user?",
    }),
  ).toBeTruthy();
  // The server clears the product grants of both members, and only an Owner
  // has implicit product access, so the former Owner keeps none.
  expect(
    within(alertDialog).getByText(/will have no product access until/),
  ).toBeTruthy();
  fireEvent.click(
    within(alertDialog).getByRole("button", { name: messages.cancel }),
  );
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(transfers).toHaveLength(0);

  // Remove member confirmation dialog
  fireEvent.click(screen.getByRole("button", { name: "Remove user" }));
  alertDialog = await screen.findByRole("alertdialog");
  expect(
    within(alertDialog).getByRole("heading", { name: "Remove user?" }),
  ).toBeTruthy();
  fireEvent.click(
    within(alertDialog).getByRole("button", { name: messages.cancel }),
  );
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

  // Delete organization confirmation dialog
  fireEvent.click(
    screen.getByRole("button", { name: messages.deleteOrganization }),
  );
  alertDialog = await screen.findByRole("alertdialog");
  expect(
    within(alertDialog).getByRole("heading", {
      name: "Delete Studio (studio)?",
    }),
  ).toBeTruthy();
  fireEvent.click(
    within(alertDialog).getByRole("button", { name: messages.cancel }),
  );
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
});

test("names member role and action controls with their target member", async () => {
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({
      members: [
        owner,
        {
          userId: "first-user",
          membershipId: "first-member",
          role: OrganizationRole.MEMBER,
        },
        {
          userId: "second-user",
          membershipId: "second-member",
          role: OrganizationRole.ADMIN,
        },
      ],
    }),
  });

  await screen.findByRole("button", { name: messages.inviteMember });
  for (const user of ["first-user", "second-user"]) {
    expect(
      screen.getByRole("combobox", { name: `Role for ${user}` }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: `Transfer ownership to ${user}` }),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: `Remove ${user}` })).toBeTruthy();
  }
});

for (const action of [
  {
    name: "delete organization",
    button: "deleteOrganization",
    method: "deleteOrganization",
  },
  {
    name: "transfer ownership",
    button: "transfer",
    method: "transferOrganizationOwnership",
  },
  {
    name: "remove member",
    button: "remove",
    method: "removeOrganizationMember",
  },
] as const) {
  test(
    "explains a failed " +
      action.name +
      " inside the open confirmation and allows a retry",
    async () => {
      const attempts: unknown[] = [];
      mount("/orgs/studio/settings/members", {
        listOrganizationMembers: () => ({
          members: [
            owner,
            {
              userId: "user",
              membershipId: "new-member",
              role: OrganizationRole.MEMBER,
            },
          ],
        }),
        [action.method]: (request: unknown) => {
          attempts.push(request);
          if (attempts.length === 1) {
            throw new ConnectError("unavailable", Code.Unavailable);
          }
          return {};
        },
      });
      await screen.findByRole("button", { name: messages.inviteMember });

      const triggerName =
        action.button === "transfer"
          ? "Transfer ownership to user"
          : action.button === "remove"
            ? "Remove user"
            : messages.deleteOrganization;
      fireEvent.click(screen.getByRole("button", { name: triggerName }));
      const alertDialog = within(await screen.findByRole("alertdialog"));
      expect(alertDialog.queryByText(messages.failed)).toBeNull();
      const confirm = alertDialog.getAllByRole("button").at(-1)!;
      fireEvent.click(confirm);

      // The explanation is part of the dialog, not only of the page behind it.
      await waitFor(() =>
        expect(alertDialog.getByRole("alert").textContent).toBe(
          messages.failed,
        ),
      );
      expect(attempts).toHaveLength(1);
      expect(screen.getByRole("alertdialog")).toBeTruthy();

      // Retrying clears the error and, once it succeeds, closes the dialog.
      fireEvent.click(alertDialog.getAllByRole("button").at(-1)!);
      await waitFor(() => expect(attempts).toHaveLength(2));
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    },
  );
}

test("renders standalone invitation acceptance without leaking organization names", async () => {
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  const accepted: unknown[] = [];
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: (request) => {
      accepted.push(request);
      return { organization: team };
    },
  });

  await screen.findByRole("heading", { name: messages.inviteTitle, level: 1 });
  expect(screen.queryByText("Studio")).toBeNull();
  expect(screen.getByText("viewer")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: messages.accept }));
  await waitFor(() => expect(accepted).toHaveLength(1));
  expect(accepted[0]).toMatchObject({ invitationId });
  expect(replace).toHaveBeenCalledWith("/orgs/studio/");
});

test("wraps the full signed-in account identifier on an invitation", async () => {
  const userId = "id".padEnd(48, "x");
  const longPersonal = { ...personal, membership: { ...owner, userId } };
  mount(`/invite/${invitationId}`, {
    ensurePersonalOrganization: () => ({ organization: longPersonal }),
    listOrganizations: () => ({ organizations: [longPersonal] }),
  });

  await screen.findByRole("heading", { name: messages.inviteTitle, level: 1 });
  expect(screen.getByText(messages.signedInAs)).toBeTruthy();
  expect(
    document.querySelector(".console-invite-account-value")?.textContent,
  ).toBe(userId);
  expect(css).toMatch(/\.console-invite-account\s*\{[^}]*flex-wrap:\s*wrap;/);
  expect(css).toMatch(
    /\.console-invite-account-value\s*\{[^}]*overflow-wrap:\s*anywhere;/,
  );
  expect(css).not.toMatch(
    /\.console-invite-account-value\s*\{[^}]*text-overflow:\s*ellipsis;/,
  );
});

test("rejects a malformed invitation ID before showing acceptance", async () => {
  const accepted: unknown[] = [];
  mount("/invite/not-a-real-invitation", {
    acceptOrganizationInvitation: (request) => {
      accepted.push(request);
      return { organization: team };
    },
  });

  await screen.findByText(messages.missing);
  expect(screen.queryByRole("button", { name: messages.accept })).toBeNull();
  expect(accepted).toHaveLength(0);
});

test("explains the required email verification and lets the user retry the invitation", async () => {
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  const acceptInvitation = rs
    .fn()
    .mockRejectedValueOnce(
      new ConnectError(
        "verify your email before joining",
        Code.FailedPrecondition,
      ),
    )
    .mockResolvedValueOnce({ organization: team });
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: acceptInvitation,
  });

  const accept = await screen.findByRole("button", { name: messages.accept });
  const guidance =
    "Verify your primary email address, then try accepting the invitation again.";
  fireEvent.click(accept);
  await waitFor(() =>
    expect(
      screen.getAllByRole("alert").map((alert) => alert.textContent),
    ).toContain(guidance),
  );
  expect(replace).not.toHaveBeenCalled();

  fireEvent.click(accept);
  await waitFor(() => expect(replace).toHaveBeenCalledWith("/orgs/studio/"));
  expect(acceptInvitation).toHaveBeenCalledTimes(2);
  expect(screen.queryByText(guidance)).toBeNull();
});

test("explains an unavailable invitation and stops offering acceptance", async () => {
  const acceptInvitation = rs
    .fn()
    .mockRejectedValue(new ConnectError("invitation not found", Code.NotFound));
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: acceptInvitation,
  });

  const accept = await screen.findByRole("button", { name: messages.accept });
  expect(acceptInvitation).not.toHaveBeenCalled();

  const guidance =
    "This invitation is unavailable. It may have expired or already been used. Return to your organizations or ask for a new invitation.";
  fireEvent.click(accept);
  await waitFor(() =>
    expect(
      screen.getAllByRole("alert").map((alert) => alert.textContent),
    ).toContain(guidance),
  );
  expect(acceptInvitation).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("button", { name: messages.accept })).toBeNull();
  expect(
    screen
      .getByRole("link", { name: messages.backToOrganizations })
      .getAttribute("href"),
  ).toBe("/");
});

test.each([
  ["internal failure", Code.Internal],
  ["unavailable service", Code.Unavailable],
])("keeps a %s invitation retryable", async (message, code) => {
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  const acceptInvitation = rs
    .fn()
    .mockRejectedValueOnce(new ConnectError(message, code))
    .mockResolvedValueOnce({ organization: team });
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: acceptInvitation,
  });

  fireEvent.click(await screen.findByRole("button", { name: messages.accept }));
  expect(
    (await screen.findByText(messages.failed)).closest('[role="alert"]'),
  ).toBeTruthy();
  const retry = screen.getByRole("button", { name: messages.accept });
  expect((retry as HTMLButtonElement).disabled).toBe(false);
  fireEvent.click(retry);
  await waitFor(() => expect(replace).toHaveBeenCalledWith("/orgs/studio/"));
  expect(acceptInvitation).toHaveBeenCalledTimes(2);
});

test("announces an offline queued acceptance through reconnect", async () => {
  const accepted: unknown[] = [];
  let rejectAcceptance!: (error: Error) => void;
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: (request) => {
      accepted.push(request);
      return new Promise((_resolve, reject) => {
        rejectAcceptance = reject;
      });
    },
  });

  const accept = await screen.findByRole<HTMLButtonElement>("button", {
    name: messages.accept,
  });
  await act(async () => onlineManager.setOnline(false));
  await act(async () => {
    accept.focus();
    expect(document.activeElement).toBe(accept);
    // A click event is what Enter produces on a native button.
    fireEvent.keyDown(accept, { key: "Enter" });
    fireEvent.click(accept);
  });

  const queued = await screen.findByRole<HTMLButtonElement>("button", {
    name: messages.accept,
  });
  expect(queued.getAttribute("aria-busy")).toBe("true");
  expect(queued.getAttribute("aria-disabled")).toBe("true");
  expect(queued.hasAttribute("disabled")).toBe(false);
  expect(document.activeElement).toBe(queued);
  expect(accepted).toStrictEqual([]);
  expect(
    screen.getByText(messages.changeQueuedOffline).closest('[role="status"]'),
  ).toBeTruthy();

  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(accepted).toHaveLength(1));
  const sending = await screen.findByRole<HTMLButtonElement>("button", {
    name: messages.accept,
  });
  expect(sending.getAttribute("aria-busy")).toBe("true");
  expect(sending.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(sending);
  expect(screen.queryByText(messages.changeQueuedOffline)).toBeNull();
  expect(
    screen.getByText(messages.inviteAccepting).closest('[role="status"]'),
  ).toBeTruthy();

  await act(async () =>
    rejectAcceptance(new ConnectError("internal failure", Code.Internal)),
  );
  expect(
    (await screen.findByText(messages.failed)).closest('[role="alert"]'),
  ).toBeTruthy();
  const restored = screen.getByRole<HTMLButtonElement>("button", {
    name: messages.accept,
  });
  expect(restored.getAttribute("aria-busy")).toBeNull();
  expect(restored.getAttribute("aria-disabled")).toBeNull();
  expect(restored.disabled).toBe(false);
  expect(document.activeElement).toBe(restored);
  expect(screen.queryByText(messages.inviteAccepting)).toBeNull();
});

test("discards a queued offline invitation acceptance when cancelled", async () => {
  const accepted: unknown[] = [];
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: (request) => {
      accepted.push(request);
      return { organization: team };
    },
  });

  const accept = await screen.findByRole("button", { name: messages.accept });
  await act(async () => onlineManager.setOnline(false));
  await act(async () => {
    fireEvent.click(accept);
  });
  expect(await screen.findByText(messages.changeQueuedOffline)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: messages.cancel }));

  await waitFor(() =>
    expect(screen.queryByText(messages.changeQueuedOffline)).toBeNull(),
  );
  const restored = screen.getByRole<HTMLButtonElement>("button", {
    name: messages.accept,
  });
  expect(restored.getAttribute("aria-busy")).toBeNull();
  expect(restored.getAttribute("aria-disabled")).toBeNull();
  expect(screen.queryByText(messages.failed)).toBeNull();

  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(accepted).toStrictEqual([]);
});

test("shows a general invitation error while account deletion is in progress", async () => {
  mount(`/invite/${invitationId}`, {
    acceptOrganizationInvitation: () => {
      throw new ConnectError(
        "account deletion is in progress",
        Code.FailedPrecondition,
      );
    },
  });

  fireEvent.click(await screen.findByRole("button", { name: messages.accept }));
  expect(
    (await screen.findByText(messages.failed)).closest('[role="alert"]'),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: messages.accept })).toBeTruthy();
});

test("renders billing settings handoff linking to Delino Accounts", async () => {
  mount("/orgs/studio/settings/billing");
  await screen.findByRole("heading", { name: messages.billing, level: 1 });
  const link = screen.getByRole("link", { name: messages.openAccountsBilling });
  expect(link.getAttribute("href")).toBe("https://accounts.delino.io/billing");
});

test("shows the Console logo in the home link and sign-in configuration notice", () => {
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <App
        config={{
          apiOrigin: "https://accounts.api.delino.io",
          logto: undefined,
        }}
      />
    </I18nProvider>,
  );
  expect(screen.getByText(messages.config)).toBeTruthy();
  const home = screen.getByRole("link", { name: "Delino Console" });
  expect(home.querySelector('svg[data-product="console"]')).toBeTruthy();
  expect(
    screen.getByRole("main").querySelector('svg[data-product="console"]'),
  ).toBeTruthy();
  expect(screen.queryByText("Console")).toBeNull();
});

test("uses compact single-row top bar, navigation drawer, and account drawer at <= 900px", async () => {
  let compact = true;
  const mediaQueryListeners = new Set<EventListener>();
  using _matchMedia = rs
    .spyOn(window, "matchMedia")
    .mockImplementation((query: string) => ({
      get matches() {
        return query === "(max-width: 900px)"
          ? compact
          : query === "(max-width: 760px)";
      },
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        mediaQueryListeners.add(listener as EventListener);
      },
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));

  function resizeToCompact(next: boolean) {
    compact = next;
    for (const listener of mediaQueryListeners) {
      listener(new Event("change"));
    }
  }

  const signedOut: number[] = [];
  window.history.replaceState(null, "", "/orgs/studio/");
  const transport = createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizations: ({ pageToken }) =>
        pageToken
          ? { organizations: [team] }
          : { organizations: [personal], nextPageToken: "next" },
    }),
  );
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>
          <Directory
            onSignOut={() => {
              signedOut.push(1);
            }}
          />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );

  await screen.findByRole("heading", { name: "Studio", level: 1 });

  // Account controls collapse into the compact overflow drawer on mobile.
  expect(screen.queryByRole("button", { name: messages.signOut })).toBeNull();
  const accountButton = screen.getByRole("button", {
    name: messages.accountMenu,
  });
  fireEvent.click(accountButton);

  await screen.findByRole("button", {
    name: messages.signOut,
  });
  expect(
    screen.getByRole("combobox", { name: messages.language }),
  ).toBeTruthy();
  expect(
    screen.getByRole("link", { name: /Delino Accounts/ }).getAttribute("href"),
  ).toBe("https://accounts.delino.io");

  // Leaving compact layout dismisses an open drawer. Returning must not reopen it.
  resizeToCompact(false);
  await screen.findByRole("button", { name: messages.signOut });
  resizeToCompact(true);
  expect(
    (
      await screen.findByRole("button", { name: messages.accountMenu })
    ).getAttribute("aria-expanded"),
  ).toBe("false");
  expect(screen.queryByRole("button", { name: messages.cancel })).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: messages.accountMenu }));
  fireEvent.click(
    await screen.findByRole("button", { name: messages.signOut }),
  );
  expect(signedOut).toHaveLength(1);

  // Navigation menu button opens the grouped Console sidebar drawer.
  const navButton = screen.getByRole("button", { name: messages.openMenu });
  fireEvent.click(navButton);
  expect(
    await screen.findByRole("link", { name: messages.permissions }),
  ).toBeTruthy();
});

test("keeps the language menu in the invitation top bar at <= 900px", async () => {
  using _matchMedia = rs
    .spyOn(window, "matchMedia")
    .mockImplementation((query: string) => ({
      matches: query === "(max-width: 900px)" || query === "(max-width: 760px)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));

  window.history.replaceState(null, "", `/invite/${invitationId}`);
  const transport = createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizations: () => ({ organizations: [personal] }),
    }),
  );
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={client}>
          <Directory onSignOut={() => {}} />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );

  await screen.findByRole("heading", { name: messages.inviteTitle, level: 1 });
  // The language menu is in the top bar before any drawer opens.
  expect(
    screen.getByRole("combobox", { name: messages.language }),
  ).toBeTruthy();

  // The account drawer keeps the account actions without a second language menu.
  fireEvent.click(screen.getByRole("button", { name: messages.accountMenu }));
  await screen.findByRole("button", { name: messages.signOut });
  expect(
    screen.getAllByRole("combobox", { name: messages.language }),
  ).toHaveLength(1);
});

test("renders stacked member permission cards instead of a matrix table at <= 760px", async () => {
  using _matchMedia = rs
    .spyOn(window, "matchMedia")
    .mockImplementation((query: string) => ({
      matches: query === "(max-width: 760px)" || query === "(max-width: 900px)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));

  const grants: unknown[] = [];
  mount("/orgs/studio/settings/permissions", {
    listOrganizationMembers: () => ({
      members: [
        owner,
        {
          userId: "bob",
          membershipId: "member-bob",
          role: OrganizationRole.MEMBER,
        },
      ],
    }),
    setProductAccess: (request) => {
      grants.push(request);
      return {};
    },
  });

  const ownSandSelect = await screen.findByRole("combobox", {
    name: "bob, OwnSand",
  });
  expect(screen.queryByRole("table")).toBeNull();
  expect(screen.getByText(messages.roleOwnerDetail)).toBeTruthy();

  fireEvent.click(ownSandSelect);
  const listbox = await screen.findByRole("listbox", {
    name: "bob, OwnSand",
  });
  fireEvent.click(
    within(listbox).getByRole("option", { name: messages.admin }),
  );
  await waitFor(() => expect(grants).toHaveLength(1));
  expect(grants[0]).toMatchObject({
    organizationId: "shared",
    membershipId: "member-bob",
    grant: { product: Product.OWNSAND, role: ProductRole.ADMIN },
  });
});

test("keeps permission focus on the same member and product across the card breakpoint", async () => {
  let compact = false;
  const listeners = new Set<EventListener>();
  using _matchMedia = rs
    .spyOn(window, "matchMedia")
    .mockImplementation((query: string) => ({
      get matches() {
        return query === "(max-width: 760px)" ? compact : false;
      },
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        listeners.add(listener as EventListener);
      },
      removeEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        listeners.delete(listener as EventListener);
      },
      dispatchEvent: () => false,
    }));

  const members = [
    owner,
    ...Array.from({ length: 14 }, (_, index) => ({
      userId: `member-${index + 1}`,
      membershipId: `member-${index + 1}`,
      role: OrganizationRole.MEMBER,
    })),
  ];
  mount("/orgs/studio/settings/permissions", {
    listOrganizationMembers: () => ({ members }),
  });

  const matrixControl = await screen.findByRole("combobox", {
    name: "member-14, SandRun",
  });
  matrixControl.focus();
  expect(document.activeElement).toBe(matrixControl);

  function resizeToCompact(next: boolean) {
    compact = next;
    act(() => {
      for (const listener of listeners) listener(new Event("change"));
    });
  }

  resizeToCompact(true);
  expect(screen.queryByRole("table")).toBeNull();
  const cardControl = screen.getByRole("combobox", {
    name: "member-14, SandRun",
  });
  expect(cardControl).not.toBe(matrixControl);
  expect(document.activeElement).toBe(cardControl);

  resizeToCompact(false);
  const matrixAgain = screen.getByRole("combobox", {
    name: "member-14, SandRun",
  });
  expect(matrixAgain).not.toBe(cardControl);
  expect(document.activeElement).toBe(matrixAgain);
});

test.each([
  ["Acme Labs", "acme-labs"],
  ["  --Acme Labs--  ", "acme-labs"],
  // The separator sits at the 63rd character, so truncation must not keep it.
  ["a".repeat(62) + " b", "a".repeat(62)],
  ["a".repeat(61) + " bc", "a".repeat(61) + "-b"],
])("fills a submittable team slug from the name %j", (name, expected) => {
  const onSubmit = rs.fn();
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <CreateOrganizationDialog
        open
        onOpenChange={() => {}}
        pending={false}
        error={null}
        onSubmit={onSubmit}
      />
    </I18nProvider>,
  );
  const dialog = screen.getByRole("dialog");
  fireEvent.change(within(dialog).getByLabelText(messages.name), {
    target: { value: name },
  });
  const slug = within(dialog).getByLabelText(messages.slug) as HTMLInputElement;
  expect(slug.value).toBe(expected);
  expect(slug.value).toMatch(/^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/);
  expect(slug.form?.checkValidity()).toBe(true);
  fireEvent.click(
    within(dialog).getByRole("button", { name: messages.create }),
  );
  expect(onSubmit).toHaveBeenCalledWith({ name: name.trim(), slug: expected });
});

test.each([
  ["spaces", "   "],
  ["NEXT LINE", "\u0085"],
  ["mixed Unicode whitespace", " \t\u0085 "],
])(
  "explains a whitespace-only organization name (%s) and does not submit it",
  (_, blank) => {
    const onSubmit = rs.fn();
    render(
      <I18nProvider initial={{ lang: "en", messages }}>
        <CreateOrganizationDialog
          open
          onOpenChange={() => {}}
          pending={false}
          error={null}
          onSubmit={onSubmit}
        />
      </I18nProvider>,
    );
    const dialog = screen.getByRole("dialog");
    const name = within(dialog).getByLabelText(
      messages.name,
    ) as HTMLInputElement;
    const slug = within(dialog).getByLabelText(messages.slug);
    fireEvent.change(name, { target: { value: blank } });
    fireEvent.change(slug, { target: { value: "local-scope" } });
    fireEvent.click(
      within(dialog).getByRole("button", { name: messages.create }),
    );

    expect(screen.getByText(messages.nameBlank)).toBeTruthy();
    expect(name.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(name);
    expect(onSubmit).not.toHaveBeenCalled();

    fireEvent.change(name, { target: { value: "Acme Labs" } });
    expect(screen.queryByText(messages.nameBlank)).toBeNull();
    fireEvent.click(
      within(dialog).getByRole("button", { name: messages.create }),
    );
    expect(onSubmit).toHaveBeenCalledWith({
      name: "Acme Labs",
      slug: "local-scope",
    });
  },
);

test("explains an overlong organization name and does not submit it", () => {
  const onSubmit = rs.fn();
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <CreateOrganizationDialog
        open
        onOpenChange={() => {}}
        pending={false}
        error={null}
        onSubmit={onSubmit}
      />
    </I18nProvider>,
  );
  const dialog = screen.getByRole("dialog");
  const name = within(dialog).getByLabelText(messages.name) as HTMLInputElement;
  const slug = within(dialog).getByLabelText(messages.slug);
  const create = within(dialog).getByRole("button", {
    name: messages.create,
  });
  const tooLong = messages.nameTooLong.replace("{max}", "100");

  fireEvent.change(name, { target: { value: "😀".repeat(101) } });
  fireEvent.change(slug, { target: { value: "local-scope" } });
  fireEvent.click(create);

  expect(screen.getByText(tooLong)).toBeTruthy();
  expect(name.getAttribute("aria-invalid")).toBe("true");
  expect(document.activeElement).toBe(name);
  expect(onSubmit).not.toHaveBeenCalled();

  const longest = "😀".repeat(100);
  fireEvent.change(name, { target: { value: ` ${longest} ` } });
  expect(screen.queryByText(tooLong)).toBeNull();
  fireEvent.click(create);
  expect(onSubmit).toHaveBeenCalledWith({
    name: longest,
    slug: "local-scope",
  });
});

test("keeps blank and overlong organization names unsent to Accounts", async () => {
  let requests = 0;
  mount("/orgs/studio/", {
    createOrganization: () => {
      requests += 1;
      throw new ConnectError("invalid_argument", Code.InvalidArgument);
    },
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  fireEvent.click(screen.getAllByRole("button", { name: messages.create })[0]);
  const dialog = await screen.findByRole("dialog");
  const name = within(dialog).getByLabelText(messages.name) as HTMLInputElement;
  const slug = within(dialog).getByLabelText(messages.slug);
  const create = within(dialog).getByRole("button", {
    name: messages.create,
  });
  fireEvent.change(slug, { target: { value: "valid-team" } });

  for (const blank of ["   ", "\u0085"]) {
    fireEvent.change(name, { target: { value: blank } });
    fireEvent.click(create);
    expect(within(dialog).getByText(messages.nameBlank)).toBeTruthy();
    expect(name.getAttribute("aria-invalid")).toBe("true");
  }

  const tooLong = messages.nameTooLong.replace("{max}", "100");
  fireEvent.change(name, { target: { value: "😀".repeat(101) } });
  fireEvent.click(create);
  expect(within(dialog).getByText(tooLong)).toBeTruthy();
  expect(name.getAttribute("aria-invalid")).toBe("true");
  expect(requests).toBe(0);

  fireEvent.change(name, { target: { value: ` ${"😀".repeat(100)} ` } });
  expect(within(dialog).queryByText(tooLong)).toBeNull();
  fireEvent.click(create);
  await waitFor(() => expect(requests).toBe(1));
});

test("keeps a manually edited team slug and rejects a trailing hyphen", () => {
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <CreateOrganizationDialog
        open
        onOpenChange={() => {}}
        pending={false}
        error={null}
        onSubmit={() => {}}
      />
    </I18nProvider>,
  );
  const dialog = screen.getByRole("dialog");
  const name = within(dialog).getByLabelText(messages.name);
  const slug = within(dialog).getByLabelText(messages.slug) as HTMLInputElement;
  fireEvent.change(name, { target: { value: "Acme Labs" } });
  fireEvent.change(slug, { target: { value: "my-team" } });
  fireEvent.change(name, { target: { value: "Other Team" } });
  expect(slug.value).toBe("my-team");
  fireEvent.change(slug, { target: { value: "aaa-" } });
  expect(slug.form?.checkValidity()).toBe(false);
});

test("explains the organization URL syntax in the selected Console language", async () => {
  using replace = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});
  const requests: { name: string; slug: string }[] = [];
  mount("/orgs/studio/", {
    createOrganization: (request) => {
      requests.push({ name: request.name, slug: request.slug });
      return {
        organization: {
          ...team,
          organizationId: "new-org",
          name: request.name,
          slug: request.slug,
        },
      };
    },
  });
  await screen.findByRole("heading", { name: "Studio", level: 1 });

  fireEvent.click(screen.getByRole("combobox", { name: messages.language }));
  fireEvent.click(await screen.findByRole("option", { name: "Français" }));
  fireEvent.click(
    (await screen.findAllByRole("button", { name: fr.create }))[0],
  );
  const dialog = await screen.findByRole("dialog");
  const name = within(dialog).getByLabelText(fr.name) as HTMLInputElement;
  const slug = within(dialog).getByLabelText(fr.slug) as HTMLInputElement;
  const submit = within(dialog).getByRole("button", { name: fr.create });
  fireEvent.change(name, { target: { value: "Acme Labs" } });

  for (const invalid of ["café", "ab-", "-ab"]) {
    fireEvent.change(slug, { target: { value: invalid } });
    expect(
      within(dialog).getByText(
        fr.slugDescription.replace("{path}", organizationPath(invalid)),
      ).textContent,
    ).toContain("ASCII");
    fireEvent.click(submit);
    expect(within(dialog).getByText(fr.slugInvalid)).toBeTruthy();
    expect(slug.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(slug);
    expect(requests).toHaveLength(0);
  }

  fireEvent.change(slug, { target: { value: "personal-studio" } });
  expect(within(dialog).getByText(fr.slugReserved)).toBeTruthy();
  expect(within(dialog).queryByText(fr.slugInvalid)).toBeNull();
  fireEvent.click(submit);
  expect(document.activeElement).toBe(slug);
  expect(requests).toHaveLength(0);

  fireEvent.change(slug, { target: { value: "a-b" } });
  expect(within(dialog).queryByText(fr.slugReserved)).toBeNull();
  expect(within(dialog).queryByText(fr.slugInvalid)).toBeNull();
  fireEvent.click(submit);
  await waitFor(() => expect(replace).toHaveBeenCalledWith("/orgs/a-b/"));
  expect(requests).toStrictEqual([{ name: "Acme Labs", slug: "a-b" }]);
});

test.each([
  // The name fills the URL by script, which `minlength` does not check.
  ["filled from the name", "name", "AI", "Ops"],
  ["typed by hand", "slug", "ai", "ops"],
] as const)(
  "requires three characters in a team slug %s",
  (_case, field, short, long) => {
    const onSubmit = rs.fn();
    render(
      <I18nProvider initial={{ lang: "en", messages }}>
        <CreateOrganizationDialog
          open
          onOpenChange={() => {}}
          pending={false}
          error={null}
          onSubmit={onSubmit}
        />
      </I18nProvider>,
    );
    const dialog = screen.getByRole("dialog");
    const name = within(dialog).getByLabelText(messages.name);
    const slug = within(dialog).getByLabelText(
      messages.slug,
    ) as HTMLInputElement;
    const create = within(dialog).getByRole("button", {
      name: messages.create,
    });
    const input = field === "name" ? name : slug;
    if (field === "slug")
      fireEvent.change(name, { target: { value: "Operations" } });

    fireEvent.change(input, { target: { value: short } });
    expect(slug.value).toBe("ai");
    // happy-dom also applies `minlength` to scripted values, unlike browsers,
    // so check the constraint that browsers enforce for both.
    expect(slug.validity.patternMismatch).toBe(true);
    fireEvent.click(create);
    expect(onSubmit).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: long } });
    expect(slug.value).toBe("ops");
    fireEvent.click(create);
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({ slug: "ops" }),
    );
  },
);

test.each([
  ["sandcrew", "SandCrew"],
  ["sandrun", "SandRun"],
  ["ownsand", "OwnSand"],
] as const)(
  "reselecting %s returns to its root from a missing page only",
  async (path, label) => {
    using assign = rs
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    mount(
      `/orgs/studio/${path}/invalid`,
      {},
      { [path]: () => <p>Missing page</p> },
    );
    await screen.findByText("Missing page");
    const reselect = async () => {
      fireEvent.click(
        screen.getByRole("button", { name: `Switch product: ${label}` }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: label }));
    };

    await reselect();
    expect(window.location.pathname).toBe(`/orgs/studio/${path}`);
    expect(assign).not.toHaveBeenCalled();

    using push = rs.spyOn(window.history, "pushState");
    for (const root of [`/orgs/studio/${path}`, `/orgs/studio/${path}/`]) {
      window.history.replaceState(null, "", root);
      await reselect();
    }
    expect(push).not.toHaveBeenCalled();
    expect(assign).not.toHaveBeenCalled();
  },
);

test.each([
  ["sandflow", "SandFlow"],
  ["gateway", "Gateway Cloud"],
] as const)(
  "keeps the product switcher on a missing %s page and reselects its root",
  async (path, label) => {
    using assign = rs
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    mount(
      `/orgs/studio/${path}/unknown`,
      {},
      { [path]: () => <p>{label} root</p> },
    );
    await screen.findByText(messages.missing);
    expect(screen.queryByText(`${label} root`)).toBeNull();
    expect(
      screen.getAllByRole("button", { name: `Switch product: ${label}` }),
    ).toHaveLength(1);
    const reselect = async () => {
      fireEvent.click(
        screen.getByRole("button", { name: `Switch product: ${label}` }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: label }));
    };

    await reselect();
    expect(window.location.pathname).toBe(`/orgs/studio/${path}`);
    expect(assign).not.toHaveBeenCalled();
    await screen.findByText(`${label} root`);

    using push = rs.spyOn(window.history, "pushState");
    await reselect();
    expect(push).not.toHaveBeenCalled();
    expect(assign).not.toHaveBeenCalled();
  },
);

test.each([
  ["#!/requests", "Requests"],
  ["#!/provider-keys", "Provider keys"],
] as const)(
  "reselecting Gateway Cloud from %s returns to its overview",
  async (hash, heading) => {
    using fetchMock = mockGatewayReads();
    using assign = rs
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    mountGateway(`/orgs/studio/gateway${hash}`);
    await screen.findByRole("heading", { name: heading, level: 1 });
    expect(window.location.hash).toBe(hash);

    await chooseGatewayCloudWithEnter();
    await screen.findByRole("heading", { name: "Overview", level: 1 });
    expect(
      window.location.pathname + window.location.search + window.location.hash,
    ).toBe("/orgs/studio/gateway");
    expect(assign).not.toHaveBeenCalled();
    expect(fetchMock).toHaveBeenCalled();
  },
);

test("reselecting Gateway Cloud on its overview is a no-op", async () => {
  using fetchMock = mockGatewayReads();
  using assign = rs
    .spyOn(window.location, "assign")
    .mockImplementation(() => {});
  mountGateway("/orgs/studio/gateway");
  await screen.findByRole("heading", { name: "Overview", level: 1 });

  using push = rs.spyOn(window.history, "pushState");
  await chooseGatewayCloudWithEnter();
  await waitFor(() =>
    expect(
      screen.queryByRole("menuitem", { name: "Gateway Cloud" }),
    ).toBeNull(),
  );
  for (const root of ["/orgs/studio/gateway", "/orgs/studio/gateway/"]) {
    window.history.replaceState(null, "", root);
    await chooseGatewayCloudWithEnter();
    await waitFor(() =>
      expect(
        screen.queryByRole("menuitem", { name: "Gateway Cloud" }),
      ).toBeNull(),
    );
  }
  expect(push).not.toHaveBeenCalled();
  expect(assign).not.toHaveBeenCalled();
  expect(fetchMock).toHaveBeenCalled();
});

test.each([390, 1280])(
  "keeps keyboard focus in the product switcher while Gateway Cloud loads at %spx",
  async (width) => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query) => ({
        matches:
          width <= 900 &&
          (query === "(max-width: 900px)" || query === "(max-width: 760px)"),
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));
    using fetchMock = mockGatewayReads();
    let releaseModule!: () => void;
    const moduleReady = new Promise<void>((resolve) => {
      releaseModule = resolve;
    });
    const Gateway = lazy(async () => {
      await moduleReady;
      return { default: GatewayCloud };
    });
    mount(
      "/orgs/studio/gateway#!/requests",
      {},
      {
        gateway: (organization) => (
          <Suspense fallback={<p>Loading Gateway Cloud</p>}>
            <Gateway
              organizationId={organization.organizationId}
              organizationName={organization.name}
              organizationPath={organizationPath(organization.slug)}
              origin="https://gateway.api.delino.io"
              token={async () => "fixture"}
              lang="en"
              onSignOut={() => {}}
              onReset={() => {}}
            />
          </Suspense>
        ),
      },
    );
    await screen.findByText("Loading Gateway Cloud");

    const trigger = screen.getByRole<HTMLButtonElement>("button", {
      name: "Switch product: Gateway Cloud",
    });
    trigger.focus();
    fireEvent.keyDown(trigger, { key: "Enter" });
    fireEvent.click(trigger);
    const menu = await screen.findByRole("menu");
    fireEvent.keyDown(menu, { key: "End" });
    const settings = await screen.findByRole("menuitem", {
      name: "Organization settings",
    });
    await waitFor(() => expect(document.activeElement).toBe(settings));

    await act(async () => {
      releaseModule();
      await moduleReady;
    });
    await screen.findByRole("tab", { name: "Request log", selected: true });
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(screen.getByRole("menu")).toBeTruthy();
    expect(document.activeElement).toBe(settings);

    fireEvent.keyDown(menu, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(document.activeElement).toBe(trigger);
  },
);

test("hides the product switcher on a missing page of an inaccessible product", async () => {
  mount("/orgs/studio/sandflow/unknown", {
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
  await screen.findByText(messages.missing);
  expect(screen.queryByRole("button", { name: /^Switch product:/ })).toBeNull();
});

test("keeps a rename made elsewhere until the owner edits the name", async () => {
  let name = team.name;
  const renames: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => ({ members: [owner] }),
    renameOrganization: (request) => {
      renames.push(request.name);
      name = request.name;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(field.value).toBe("Studio");
  expect(save.disabled).toBe(true);

  // Another tab renames the team, then this page reads the directory again.
  name = "Studio Rebranded";
  await client.invalidateQueries({ queryKey: ["directory"] });
  await waitFor(() => expect(field.value).toBe("Studio Rebranded"));
  expect(save.disabled).toBe(true);
  fireEvent.submit(field.form as HTMLFormElement);
  expect(client.isMutating()).toBe(0);
  expect(renames).toStrictEqual([]);

  fireEvent.change(field, { target: { value: " Studio Labs " } });
  expect(save.disabled).toBe(false);
  fireEvent.click(save);
  await waitFor(() => expect(renames).toStrictEqual(["Studio Labs"]));
  await waitFor(() => expect(field.value).toBe("Studio Labs"));

  // The saved field follows later renames again.
  name = "Studio Guild";
  await client.invalidateQueries({ queryKey: ["directory"] });
  await waitFor(() => expect(field.value).toBe("Studio Guild"));
});

test("follows a later rename after the owner restores the current name", async () => {
  let name = team.name;
  const renames: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => ({ members: [owner] }),
    renameOrganization: (request) => {
      renames.push(request.name);
      name = request.name;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  const save = screen.getByRole("button", {
    name: messages.save,
  }) as HTMLButtonElement;
  expect(field.value).toBe("Studio");

  // Another tab renames the team, then this page reads the directory again.
  name = "Renamed";
  await act(async () => onlineManager.setOnline(false));
  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(field.value).toBe("Renamed"));
  expect(save.disabled).toBe(true);

  fireEvent.change(field, { target: { value: "Test" } });
  expect(save.disabled).toBe(false);
  fireEvent.change(field, { target: { value: "Renamed" } });
  expect(save.disabled).toBe(true);
  expect(field.value).toBe("Renamed");

  // A second rename elsewhere reaches the untouched field and Save cannot
  // send the restored name back.
  name = "Latest";
  await act(async () => onlineManager.setOnline(false));
  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(field.value).toBe("Latest"));
  expect(save.disabled).toBe(true);
  fireEvent.submit(field.form as HTMLFormElement);
  expect(client.isMutating()).toBe(0);
  expect(renames).toStrictEqual([]);
});

test("shows the rename success toast in the language active when it completes", async () => {
  let completeRename!: () => void;
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    renameOrganization: () =>
      new Promise((resolve) => {
        completeRename = () => resolve({});
      }),
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  fireEvent.click(screen.getByRole("button", { name: messages.save }));
  await waitFor(() => expect(completeRename).toBeTypeOf("function"));

  fireEvent.click(screen.getByRole("combobox", { name: messages.language }));
  fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
  await screen.findByRole("heading", { name: ko.organizationProfile });

  await act(async () => completeRename());
  expect(await screen.findByText(ko.organizationRenamed)).toBeTruthy();
});

test("shows a failed rename at the organization profile form and allows a retry", async () => {
  let name = team.name;
  const attempts: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => ({ members: [owner] }),
    renameOrganization: ({ name: nextName }) => {
      attempts.push(nextName);
      if (attempts.length === 1) {
        throw new ConnectError("invalid_argument", Code.InvalidArgument);
      }
      name = nextName;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: messages.save,
  });
  fireEvent.click(save);

  const profile = screen.getByRole("region", {
    name: messages.organizationProfile,
  });
  await waitFor(() =>
    expect(within(profile).getByRole("alert").textContent).toBe(
      messages.failed,
    ),
  );
  expect(attempts).toStrictEqual(["Studio Labs"]);
  expect(screen.getAllByText(messages.failed)).toHaveLength(1);
  expect(save.disabled).toBe(false);

  fireEvent.click(save);
  await waitFor(() =>
    expect(attempts).toStrictEqual(["Studio Labs", "Studio Labs"]),
  );
  await waitFor(() =>
    expect(within(profile).queryByText(messages.failed)).toBeNull(),
  );
  expect(await screen.findByText(messages.organizationRenamed)).toBeTruthy();
  await waitFor(() => expect(field.value).toBe("Studio Labs"));
});

test("marks only Save pending during a team rename", async () => {
  let failRename!: (error: Error) => void;
  const renames: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    renameOrganization: ({ name }) => {
      renames.push(name);
      return new Promise((_resolve, reject) => {
        failRename = reject;
      });
    },
  });

  const invite = await screen.findByRole<HTMLButtonElement>("button", {
    name: messages.inviteMember,
  });
  const field = screen.getByLabelText<HTMLInputElement>(messages.name);
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: messages.save,
  });
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  fireEvent.click(save);
  await waitFor(() => expect(renames).toStrictEqual(["Studio Labs"]));

  expect(save.hasAttribute("data-pending")).toBe(true);
  expect(invite.hasAttribute("data-pending")).toBe(false);
  expect(save.disabled).toBe(true);
  expect(invite.disabled).toBe(true);

  await act(async () =>
    failRename(new ConnectError("offline", Code.Unavailable)),
  );
  await waitFor(() => expect(save.hasAttribute("data-pending")).toBe(false));
  expect(invite.hasAttribute("data-pending")).toBe(false);
});

test("marks only Invite member pending during an invitation", async () => {
  let finishInvite!: () => void;
  const invites: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    inviteOrganizationMember: ({ email }) => {
      invites.push(email);
      return new Promise((resolve) => {
        finishInvite = () => resolve({ invitationId: "new-invitation" });
      });
    },
  });

  const invite = await screen.findByRole<HTMLButtonElement>("button", {
    name: messages.inviteMember,
  });
  const field = screen.getByLabelText<HTMLInputElement>(messages.name);
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  fireEvent.change(screen.getByLabelText(messages.email), {
    target: { value: "bob@example.test" },
  });
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: messages.save,
  });
  expect(save.disabled).toBe(false);
  fireEvent.click(invite);
  await waitFor(() => expect(invites).toStrictEqual(["bob@example.test"]));

  expect(invite.hasAttribute("data-pending")).toBe(true);
  expect(save.hasAttribute("data-pending")).toBe(false);
  expect(invite.disabled).toBe(true);
  expect(save.disabled).toBe(true);

  await act(async () => finishInvite());
  await waitFor(() => expect(invite.hasAttribute("data-pending")).toBe(false));
  expect(save.hasAttribute("data-pending")).toBe(false);
});

test("keeps a successful rename visible when the roster refresh fails", async () => {
  let name = team.name;
  let memberReads = 0;
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => {
      memberReads += 1;
      if (memberReads > 1) throw new ConnectError("offline", Code.Unavailable);
      return { members: [owner] };
    },
    renameOrganization: ({ name: nextName }) => {
      name = nextName;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  fireEvent.click(screen.getByRole("button", { name: messages.save }));

  expect(await screen.findByText(messages.organizationRenamed)).toBeTruthy();
  await waitFor(() => expect(memberReads).toBe(2));
  expect(screen.getByLabelText(messages.name)).toHaveProperty(
    "value",
    "Studio Labs",
  );
  expect(screen.getByText(messages.failed)).toBeTruthy();
  expect(screen.getByRole("button", { name: messages.retry })).toBeTruthy();
});

test("hides cached members and settings controls when roster access is lost", async () => {
  let name = team.name;
  let memberReads = 0;
  const peer = {
    membershipId: "peer",
    userId: "peer-user",
    role: OrganizationRole.MEMBER,
  };
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => {
      memberReads += 1;
      if (memberReads > 1)
        throw new ConnectError("access revoked", Code.PermissionDenied);
      return { members: [owner, peer] };
    },
    renameOrganization: ({ name: nextName }) => {
      name = nextName;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  fireEvent.click(screen.getByRole("button", { name: messages.save }));

  expect(
    (await screen.findAllByText(messages.organizationRenamed)).length,
  ).toBeGreaterThan(0);
  await waitFor(() => expect(memberReads).toBe(2));
  expect((await screen.findAllByText(messages.failed)).length).toBeGreaterThan(
    0,
  );
  expect(screen.queryByText("peer-user")).toBeNull();
  expect(screen.queryByLabelText(messages.name)).toBeNull();
  expect(screen.queryByRole("button", { name: messages.retry })).toBeNull();
});

test("keeps roster and settings hidden after access loss until a fresh roster succeeds", async () => {
  let name = team.name;
  let memberReads = 0;
  const peer = {
    membershipId: "peer",
    userId: "peer-user",
    role: OrganizationRole.MEMBER,
  };
  const memberKey = [
    "directory",
    owner.userId,
    team.organizationId,
    "members",
    owner.membershipId,
  ];
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => {
      memberReads += 1;
      if (memberReads === 2)
        throw new ConnectError("membership missing", Code.NotFound);
      if (memberReads === 3)
        throw new ConnectError("directory unavailable", Code.Unavailable);
      return { members: [owner, peer] };
    },
    renameOrganization: ({ name: nextName }) => {
      name = nextName;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  fireEvent.change(field, { target: { value: "Studio Labs" } });
  fireEvent.click(screen.getByRole("button", { name: messages.save }));

  expect(
    (await screen.findAllByText(messages.organizationRenamed)).length,
  ).toBeGreaterThan(0);
  await waitFor(() => expect(memberReads).toBe(2));
  expect(screen.queryByText("peer-user")).toBeNull();
  expect(screen.queryByLabelText(messages.name)).toBeNull();
  expect(screen.queryByRole("button", { name: messages.retry })).toBeNull();

  await act(async () => {
    await client.invalidateQueries({ queryKey: memberKey });
  });
  await waitFor(() => expect(memberReads).toBe(3));
  expect(screen.queryByText("peer-user")).toBeNull();
  expect(screen.queryByLabelText(messages.name)).toBeNull();
  expect(screen.queryByRole("button", { name: messages.retry })).toBeNull();

  await act(async () => {
    await client.invalidateQueries({ queryKey: memberKey });
  });
  await waitFor(() => expect(memberReads).toBe(4));
  expect(await screen.findByText("peer-user")).toBeTruthy();
  expect(screen.getByLabelText(messages.name)).toHaveProperty(
    "value",
    "Studio Labs",
  );
});

test.each(["demotion", "missing viewer", "changed membership ID"])(
  "keeps settings hidden after a successful %s roster mismatch and a transient error",
  async (mismatch) => {
    let memberReads = 0;
    const peer = {
      membershipId: "peer",
      userId: "peer-user",
      role: OrganizationRole.MEMBER,
    };
    const memberKey = [
      "directory",
      owner.userId,
      team.organizationId,
      "members",
      owner.membershipId,
    ];
    mount("/orgs/studio/settings/members", {
      listOrganizationMembers: () => {
        memberReads += 1;
        if (memberReads === 1) return { members: [owner, peer] };
        if (memberReads === 2) {
          const currentViewer =
            mismatch === "demotion"
              ? { ...owner, role: OrganizationRole.MEMBER }
              : mismatch === "changed membership ID"
                ? { ...owner, membershipId: "rejoined-owner" }
                : undefined;
          return {
            members: currentViewer ? [currentViewer, peer] : [peer],
          };
        }
        if (memberReads === 3)
          throw new ConnectError("directory unavailable", Code.Unavailable);
        return { members: [owner, peer] };
      },
    });

    await screen.findByLabelText(messages.name);
    await act(async () => {
      await client.invalidateQueries({ queryKey: memberKey });
    });
    await waitFor(() => expect(memberReads).toBe(2));
    expect(screen.queryByText("peer-user")).toBeNull();
    expect(screen.queryByLabelText(messages.name)).toBeNull();
    expect(screen.queryByRole("button", { name: messages.retry })).toBeNull();

    await act(async () => {
      await client.invalidateQueries({ queryKey: memberKey });
    });
    await waitFor(() => expect(memberReads).toBe(3));
    expect(screen.queryByText("peer-user")).toBeNull();
    expect(screen.queryByLabelText(messages.name)).toBeNull();
    expect(screen.queryByRole("button", { name: messages.retry })).toBeNull();

    await act(async () => {
      await client.invalidateQueries({ queryKey: memberKey });
    });
    await waitFor(() => expect(memberReads).toBe(4));
    expect(await screen.findByText("peer-user")).toBeTruthy();
    expect(screen.getByLabelText(messages.name)).toBeTruthy();
  },
);

test("keeps access loss after the Members page is unmounted for five minutes", async () => {
  rs.useFakeTimers({
    toFake: ["setTimeout", "clearTimeout"],
    shouldAdvanceTime: true,
  });
  try {
    let memberReads = 0;
    const peer = {
      membershipId: "peer",
      userId: "peer-user",
      role: OrganizationRole.MEMBER,
    };
    const memberKey = [
      "directory",
      owner.userId,
      team.organizationId,
      "members",
      owner.membershipId,
    ];
    mount("/orgs/studio/settings/members", {
      listOrganizationMembers: () => {
        memberReads += 1;
        if (memberReads === 2)
          throw new ConnectError("membership missing", Code.NotFound);
        if (memberReads === 3)
          throw new ConnectError("directory unavailable", Code.Unavailable);
        return { members: [owner, peer] };
      },
    });

    await screen.findByLabelText(messages.name);
    await act(async () => {
      await client.invalidateQueries({ queryKey: memberKey });
    });
    await waitFor(() => expect(memberReads).toBe(2));
    expect(screen.queryByText("peer-user")).toBeNull();

    fireEvent.click(screen.getByRole("link", { name: messages.overview }));
    await waitFor(() => expect(window.location.pathname).toBe("/orgs/studio/"));
    expect(screen.queryByLabelText(messages.name)).toBeNull();
    await act(async () => {
      await rs.advanceTimersByTimeAsync(5 * 60 * 1000);
    });

    window.history.pushState(null, "", "/orgs/studio/settings/members");
    window.dispatchEvent(new PopStateEvent("popstate"));
    await waitFor(() => expect(memberReads).toBe(3));
    expect(screen.queryByText("peer-user")).toBeNull();
    expect(screen.queryByLabelText(messages.name)).toBeNull();
    expect(screen.queryByRole("button", { name: messages.retry })).toBeNull();
  } finally {
    rs.useRealTimers();
  }
});

test("keeps rejoined member controls hidden until the directory membership matches the roster", async () => {
  let memberReads = 0;
  const rejoined = {
    membershipId: "rejoined-membership",
    userId: owner.userId,
    role: OrganizationRole.MEMBER,
    grants: [],
  };
  const rejoinedTeam = { ...team, membership: rejoined, activations: [] };
  const peer = {
    membershipId: "peer",
    userId: "peer-user",
    role: OrganizationRole.MEMBER,
    grants: [],
  };
  const memberKey = [
    "directory",
    owner.userId,
    team.organizationId,
    "members",
    owner.membershipId,
  ];
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [personal, team] }),
    listOrganizationMembers: () => {
      memberReads += 1;
      if (memberReads === 1) return { members: [owner, peer] };
      if (memberReads === 2)
        throw new ConnectError("membership missing", Code.NotFound);
      return { members: [rejoined, peer] };
    },
  });

  await screen.findByLabelText(messages.name);
  await act(async () => {
    await client.invalidateQueries({ queryKey: memberKey });
  });
  await waitFor(() => expect(memberReads).toBe(2));
  expect(screen.queryByLabelText(messages.name)).toBeNull();
  expect(
    screen.queryByRole("button", { name: messages.deleteOrganization }),
  ).toBeNull();

  await act(async () => {
    await client.invalidateQueries({ queryKey: memberKey });
  });
  await waitFor(() => expect(memberReads).toBe(3));
  expect(screen.queryByText("peer-user")).toBeNull();
  expect(screen.queryByLabelText(messages.name)).toBeNull();
  expect(
    screen.queryByRole("button", { name: messages.deleteOrganization }),
  ).toBeNull();

  await act(async () => {
    client.setQueryData(["directory", owner.userId], [personal, rejoinedTeam]);
  });
  await waitFor(() => expect(memberReads).toBe(4));
  expect(await screen.findByText("peer-user")).toBeTruthy();
  expect(screen.queryByLabelText(messages.name)).toBeNull();
  expect(
    screen.queryByRole("button", { name: messages.deleteOrganization }),
  ).toBeNull();
});

test.each(["   ", "", "\u0085", " \u0085 "])(
  "explains the blank organization name %j without sending it",
  async (blank) => {
    let name = team.name;
    const renames: string[] = [];
    mount("/orgs/studio/settings/members", {
      listOrganizations: () => ({ organizations: [{ ...team, name }] }),
      listOrganizationMembers: () => ({ members: [owner] }),
      renameOrganization: (request) => {
        renames.push(request.name);
        name = request.name;
        return {};
      },
    });

    const field = (await screen.findByLabelText(
      messages.name,
    )) as HTMLInputElement;
    const save = screen.getByRole("button", { name: messages.save });
    expect(screen.queryByText(messages.nameBlank)).toBeNull();

    fireEvent.change(field, { target: { value: blank } });
    expect(screen.getByText(messages.nameBlank)).toBeTruthy();
    expect(field.getAttribute("aria-invalid")).toBe("true");
    fireEvent.click(save);
    expect(document.activeElement).toBe(field);
    expect(client.isMutating()).toBe(0);
    expect(renames).toStrictEqual([]);

    fireEvent.change(field, { target: { value: "Studio Labs" } });
    expect(screen.queryByText(messages.nameBlank)).toBeNull();
    expect(field.getAttribute("aria-invalid")).not.toBe("true");
    fireEvent.click(save);
    await waitFor(() => expect(renames).toStrictEqual(["Studio Labs"]));
  },
);

test("explains an overlong organization name without sending the rename", async () => {
  let name = team.name;
  const renames: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({ organizations: [{ ...team, name }] }),
    listOrganizationMembers: () => ({ members: [owner] }),
    renameOrganization: (request) => {
      renames.push(request.name);
      name = request.name;
      return {};
    },
  });

  const field = (await screen.findByLabelText(
    messages.name,
  )) as HTMLInputElement;
  const save = screen.getByRole("button", { name: messages.save });
  const tooLong = messages.nameTooLong.replace("{max}", "100");

  fireEvent.change(field, { target: { value: "😀".repeat(101) } });
  expect(screen.getByText(tooLong)).toBeTruthy();
  expect(field.getAttribute("aria-invalid")).toBe("true");
  fireEvent.click(save);
  expect(document.activeElement).toBe(field);
  expect(client.isMutating()).toBe(0);
  expect(renames).toStrictEqual([]);

  const longest = "😀".repeat(100);
  fireEvent.change(field, { target: { value: ` ${longest} ` } });
  expect(screen.queryByText(tooLong)).toBeNull();
  fireEvent.click(save);
  await waitFor(() => expect(renames).toStrictEqual([longest]));
});

test("restores pending invitations after a failed directory refresh and retry", async () => {
  const path = "/orgs/studio/settings/members";
  const bobEmail = "bob@example.test";
  const earlier = {
    invitationId: "earlier-invitation",
    email: "bobby@example.test",
  };
  let pending = [earlier];
  let failRefresh = false;
  const revoked: string[] = [];
  const methods: Partial<ServiceImpl<typeof OrganizationService>> = {
    listOrganizations: () => {
      if (failRefresh) throw new ConnectError("offline", Code.Unavailable);
      return { organizations: [personal, team] };
    },
    listOrganizationMembers: () => ({ members: [owner] }),
    listOrganizationInvitations: ({ organizationId, pageToken }) => {
      expect(organizationId).toBe(team.organizationId);
      return pageToken
        ? { invitations: pending.slice(1) }
        : {
            invitations: pending.slice(0, 1),
            nextPageToken: pending.length > 1 ? "next" : "",
          };
    },
    inviteOrganizationMember: ({ email }) => {
      const invitationId = "new-invitation";
      pending = [{ invitationId, email }, ...pending];
      failRefresh = true;
      return { invitationId };
    },
    revokeOrganizationInvitation: ({ invitationId }) => {
      revoked.push(invitationId);
      pending = pending.filter(
        (invitation) => invitation.invitationId !== invitationId,
      );
      return {};
    },
  };
  mount(path, methods);
  fireEvent.change(await screen.findByLabelText(messages.email), {
    target: { value: bobEmail },
  });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  const retry = await screen.findByRole("button", { name: messages.retry });
  using reload = rs
    .spyOn(window.location, "reload")
    .mockImplementation(() => {});
  fireEvent.click(retry);
  expect(reload).toHaveBeenCalledTimes(1);

  cleanup();
  client.clear();
  failRefresh = false;
  mount(path, methods);
  const restored = await screen.findByRole("region", {
    name: bobEmail,
  });
  expect(
    await screen.findByRole("region", { name: earlier.email }),
  ).toBeTruthy();
  expect(
    screen.getAllByRole("textbox", { name: messages.inviteLink }),
  ).toHaveLength(2);
  expect(
    screen
      .getAllByRole("listitem")
      .some((row) => within(row).queryByText("bob", { exact: true })),
  ).toBe(false);
  expect(
    within(restored).getByRole<HTMLInputElement>("textbox", {
      name: messages.inviteLink,
    }).value,
  ).toBe(`${window.location.origin}/invite/new-invitation`);
  fireEvent.click(
    within(restored).getByRole("button", { name: messages.revoke }),
  );
  await waitFor(() => expect(revoked).toStrictEqual(["new-invitation"]));
  await waitFor(() =>
    expect(screen.queryByRole("region", { name: bobEmail })).toBeNull(),
  );
  expect(screen.getByRole("region", { name: earlier.email })).toBeTruthy();
});

test("queues an offline invitation and discards it when cancelled before reconnect", async () => {
  const invited: string[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    listOrganizationInvitations: () => ({ invitations: [] }),
    inviteOrganizationMember: ({ email }) => {
      invited.push(email);
      return { invitationId: "offline-invitation" };
    },
  });
  const email = (await screen.findByLabelText(
    messages.email,
  )) as HTMLInputElement;
  await act(async () => onlineManager.setOnline(false));
  fireEvent.change(email, { target: { value: "offline@example.test" } });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));

  expect(await screen.findByText(messages.changeQueuedOffline)).toBeTruthy();
  expect(invited).toStrictEqual([]);
  expect(email.disabled).toBe(true);

  fireEvent.click(screen.getByRole("button", { name: messages.cancel }));
  await waitFor(() =>
    expect(screen.queryByText(messages.changeQueuedOffline)).toBeNull(),
  );
  await waitFor(() => expect(email.disabled).toBe(false));

  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(invited).toStrictEqual([]);

  fireEvent.change(email, { target: { value: "online@example.test" } });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  await waitFor(() => expect(invited).toStrictEqual(["online@example.test"]));
});

test("announces and focuses a new invitation link after an offline invitation succeeds", async () => {
  let finishInvite!: () => void;
  const invited: string[] = [];
  let invitations: { email: string; invitationId: string }[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    listOrganizationInvitations: () => ({ invitations }),
    inviteOrganizationMember: ({ email }) => {
      invited.push(email);
      return new Promise((resolve) => {
        finishInvite = () => {
          invitations = [
            { email, invitationId: "reconnected-invitation" },
            ...invitations,
          ];
          resolve({ invitationId: "reconnected-invitation" });
        };
      });
    },
  });

  const email = (await screen.findByLabelText(
    messages.email,
  )) as HTMLInputElement;
  await act(async () => onlineManager.setOnline(false));
  email.focus();
  fireEvent.change(email, { target: { value: "offline@example.test" } });
  fireEvent.submit(email.form as HTMLFormElement);
  expect(await screen.findByText(messages.changeQueuedOffline)).toBeTruthy();
  expect(invited).toStrictEqual([]);
  expect(email.disabled).toBe(true);

  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(invited).toStrictEqual(["offline@example.test"]));
  expect(finishInvite).toBeTypeOf("function");

  await act(async () => finishInvite());
  const region = await screen.findByRole("region", {
    name: "offline@example.test",
  });
  const link = within(region).getByRole<HTMLInputElement>("textbox", {
    name: messages.inviteLink,
  });
  expect(link.value).toBe(
    `${window.location.origin}/invite/reconnected-invitation`,
  );
  await waitFor(() => expect(document.activeElement).toBe(link));
  expect(
    screen
      .getAllByRole("status")
      .some((element) => element.textContent?.includes("offline@example.test")),
  ).toBe(true);
  expect(
    within(region).getByRole("button", { name: messages.copyLink }).tabIndex,
  ).toBeGreaterThanOrEqual(0);
});

test("cancels a queued member removal from its confirmation dialog", async () => {
  const removed: unknown[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({
      members: [
        owner,
        {
          userId: "user",
          membershipId: "new-member",
          role: OrganizationRole.MEMBER,
        },
      ],
    }),
    removeOrganizationMember: (request) => {
      removed.push(request);
      return {};
    },
  });
  await screen.findByRole("button", { name: "Remove user" });
  await act(async () => onlineManager.setOnline(false));
  fireEvent.click(screen.getByRole("button", { name: "Remove user" }));
  const dialog = within(await screen.findByRole("alertdialog"));
  fireEvent.click(dialog.getAllByRole("button").at(-1)!);

  expect(await dialog.findByText(messages.changeQueuedOffline)).toBeTruthy();
  expect(removed).toStrictEqual([]);
  fireEvent.click(dialog.getAllByRole("button", { name: messages.cancel })[0]!);
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

  await act(async () => onlineManager.setOnline(true));
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(removed).toStrictEqual([]);
});

test("focuses the Members heading after retrying a failed roster refresh", async () => {
  let failRefresh = true;
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => {
      if (failRefresh) throw new ConnectError("offline", Code.Unavailable);
      return { members: [owner] };
    },
  });

  const retry = await screen.findByRole("button", { name: messages.retry });
  failRefresh = false;
  fireEvent.click(retry);

  const heading = await screen.findByRole("heading", {
    name: messages.members,
  });
  await waitFor(() => expect(document.activeElement).toBe(heading));
});

test("moves keyboard focus to the next member control after a confirmed removal removes its trigger", async () => {
  let roster = [
    owner,
    ...Array.from({ length: 20 }, (_, index) => ({
      userId: `member-${index + 1}`,
      membershipId: `member-${index + 1}`,
      role: OrganizationRole.MEMBER,
    })),
  ];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: roster }),
    removeOrganizationMember: (request) => {
      roster = roster.filter(
        (member) => member.membershipId !== request.membershipId,
      );
      return {};
    },
  });
  const remove = await screen.findByRole("button", {
    name: "Remove member-15",
  });

  // Escape closes the confirmation and returns focus to the surviving trigger.
  remove.focus();
  fireEvent.keyDown(remove, { key: "Enter" });
  fireEvent.click(remove);
  const firstDialog = await screen.findByRole("alertdialog");
  fireEvent.keyDown(firstDialog, { key: "Escape" });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(document.activeElement).toBe(remove);

  // Confirming by keyboard removes the trigger with its row.
  remove.focus();
  fireEvent.keyDown(remove, { key: "Enter" });
  fireEvent.click(remove);
  const dialog = within(await screen.findByRole("alertdialog"));
  const confirm = dialog.getByRole("button", { name: messages.remove });
  confirm.focus();
  fireEvent.keyDown(confirm, { key: "Enter" });
  fireEvent.click(confirm);

  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await waitFor(() =>
    expect(
      screen.queryByRole("combobox", { name: "Role for member-15" }),
    ).toBeNull(),
  );
  expect(roster).toHaveLength(20);
  const next = screen.getByRole("combobox", { name: "Role for member-16" });
  await waitFor(() => expect(document.activeElement).toBe(next));
});

test("moves keyboard focus to the next member control after a confirmed transfer removes the transfer controls", async () => {
  let roster = [
    owner,
    ...Array.from({ length: 20 }, (_, index) => ({
      userId: `member-${index + 1}`,
      membershipId: `member-${index + 1}`,
      role: OrganizationRole.MEMBER,
    })),
  ];
  let transferredTo: string | undefined;
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({
      organizations: [
        personal,
        transferredTo
          ? {
              ...team,
              membership: { ...owner, role: OrganizationRole.ADMIN },
            }
          : team,
      ],
    }),
    listOrganizationMembers: () => ({ members: roster }),
    transferOrganizationOwnership: (request) => {
      transferredTo = request.membershipId;
      roster = roster.map((member) =>
        member.membershipId === request.membershipId
          ? { ...member, role: OrganizationRole.OWNER }
          : member.membershipId === owner.membershipId
            ? { ...member, role: OrganizationRole.ADMIN }
            : member,
      );
      return {};
    },
  });
  const transfer = await screen.findByRole("button", {
    name: "Transfer ownership to member-15",
  });

  transfer.focus();
  fireEvent.keyDown(transfer, { key: "Enter" });
  fireEvent.click(transfer);
  const dialog = within(await screen.findByRole("alertdialog"));
  const confirm = dialog.getByRole("button", { name: messages.transfer });
  confirm.focus();
  fireEvent.keyDown(confirm, { key: "Enter" });
  fireEvent.click(confirm);

  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await waitFor(() =>
    expect(
      screen.queryByRole("button", {
        name: "Transfer ownership to member-15",
      }),
    ).toBeNull(),
  );
  expect(roster).toHaveLength(21);
  expect(
    screen.queryByRole("heading", { name: messages.organizationProfile }),
  ).toBeNull();
  const next = screen.getByRole("button", { name: "Remove member-16" });
  await waitFor(() => expect(document.activeElement).toBe(next));
});

test("moves keyboard focus to the roster heading when no later member control remains", async () => {
  let roster = [
    owner,
    ...Array.from({ length: 20 }, (_, index) => ({
      userId: `member-${index + 1}`,
      membershipId: `member-${index + 1}`,
      role: OrganizationRole.MEMBER,
    })),
  ];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: roster }),
    removeOrganizationMember: (request) => {
      roster = roster.filter(
        (member) => member.membershipId !== request.membershipId,
      );
      return {};
    },
  });
  const remove = await screen.findByRole("button", {
    name: "Remove member-20",
  });
  remove.focus();
  fireEvent.keyDown(remove, { key: "Enter" });
  fireEvent.click(remove);
  const dialog = within(await screen.findByRole("alertdialog"));
  const confirm = dialog.getByRole("button", { name: messages.remove });
  confirm.focus();
  fireEvent.keyDown(confirm, { key: "Enter" });
  fireEvent.click(confirm);

  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await waitFor(() =>
    expect(
      screen.queryByRole("button", { name: "Remove member-20" }),
    ).toBeNull(),
  );
  const heading = screen.getByRole("heading", {
    name: "Organization members (20)",
  });
  await waitFor(() => expect(document.activeElement).toBe(heading));
});

test.each([
  ["/orgs/studio/settings/members", "members"],
  ["/orgs/studio/settings/permissions", "permissions"],
] as const)(
  "keeps a roster refresh retry pending until the read settles on %s",
  async (path, page) => {
    let reads = 0;
    let phase: "ok" | "fail" | "hold" = "ok";
    const held: (() => void)[] = [];
    mount(path, {
      listOrganizationMembers: async () => {
        reads += 1;
        if (phase === "fail") {
          throw new ConnectError("offline", Code.Unavailable);
        }
        if (phase === "hold") {
          // Workaround: the console tsconfig lib lacks Promise.withResolvers.
          // Remove this wrapper when the lib target includes ES2024.
          await new Promise<void>((resolve) => {
            held.push(resolve);
          });
        }
        return { members: [owner] };
      },
    });
    await screen.findByRole("heading", {
      name: messages[page],
      level: 1,
    });
    expect(reads).toBe(1);

    phase = "fail";
    await act(async () => onlineManager.setOnline(false));
    await act(async () => onlineManager.setOnline(true));
    const retry = await screen.findByRole("button", { name: messages.retry });
    expect(reads).toBe(2);

    phase = "hold";
    retry.focus();
    // A click event is what Enter produces on a native button.
    fireEvent.keyDown(retry, { key: "Enter" });
    fireEvent.click(retry);
    await waitFor(() => expect(reads).toBe(3));
    const pending = screen.getByRole("button", { name: messages.retry });
    expect(pending.getAttribute("aria-busy")).toBe("true");
    expect(pending.getAttribute("aria-disabled")).toBe("true");
    expect(pending.hasAttribute("data-pending")).toBe(true);

    fireEvent.keyDown(pending, { key: "Enter" });
    fireEvent.click(pending);
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(reads).toBe(3);
    expect(held).toHaveLength(1);

    await act(async () => {
      for (const release of held) release();
    });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: messages.retry })).toBeNull(),
    );
    expect(screen.queryByText(messages.failed)).toBeNull();
    await screen.findByRole("heading", {
      name: messages[page],
      level: 1,
    });
    expect(reads).toBe(3);
  },
);

test("shows the expiry date and time of a new invitation", async () => {
  const expiresAt = new Date("2027-01-03T14:30:00Z");
  const email = "invited@example.test";
  const expireTime = timestampFromDate(expiresAt);
  let invitations: {
    email: string;
    invitationId: string;
    expireTime: typeof expireTime;
  }[] = [];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
    listOrganizationInvitations: () => ({ invitations }),
    inviteOrganizationMember: () => {
      const invitation = {
        invitationId: "expiring-invitation",
        email,
        expireTime,
      };
      invitations = [invitation, ...invitations];
      return { invitationId: invitation.invitationId, expireTime };
    },
  });
  fireEvent.change(await screen.findByLabelText(messages.email), {
    target: { value: email },
  });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  const region = await screen.findByRole("region", { name: email });
  const expected = new Intl.DateTimeFormat("en", {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(expiresAt);
  expect(region.textContent).toContain(
    messages.inviteLinkExpires.replace("{date}", expected),
  );
});

test("reports an invitation that expires while Members is open", async () => {
  rs.useFakeTimers({
    toFake: ["Date", "setTimeout", "clearTimeout"],
    shouldAdvanceTime: true,
  });
  try {
    const expiresAt = new Date(2027, 0, 3, 14, 30);
    rs.setSystemTime(expiresAt.getTime() - 7 * 24 * 60 * 60 * 1000);
    const email = "expiring@example.test";
    const invitationId = "expiring-invitation";
    let invitations = [
      {
        email,
        invitationId,
        expireTime: timestampFromDate(expiresAt),
      },
    ];
    const revoked: string[] = [];
    using write = rs
      .spyOn(navigator.clipboard, "writeText")
      .mockResolvedValue();
    mount("/orgs/studio/settings/members", {
      listOrganizationMembers: () => ({ members: [owner] }),
      listOrganizationInvitations: () => ({ invitations }),
      revokeOrganizationInvitation: ({ invitationId: id }) => {
        revoked.push(id);
        invitations = invitations.filter((item) => item.invitationId !== id);
        return {};
      },
    });

    const region = await screen.findByRole("region", { name: email });
    const expected = new Intl.DateTimeFormat("en", {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(expiresAt);
    expect(region.textContent).toContain(
      messages.inviteLinkExpires.replace("{date}", expected),
    );
    const row = within(region);
    const link = row.getByRole<HTMLInputElement>("textbox", {
      name: messages.inviteLink,
    });
    expect(link.value).toBe(`${window.location.origin}/invite/${invitationId}`);
    fireEvent.click(row.getByRole("button", { name: messages.copyLink }));
    await waitFor(() => expect(write).toHaveBeenCalledTimes(1));

    await act(async () => {
      await rs.advanceTimersByTimeAsync(
        7 * 24 * 60 * 60 * 1000 + 60 * 60 * 1000,
      );
    });

    expect(region.textContent).toContain(
      messages.inviteLinkExpired.replace("{date}", expected),
    );
    expect(region.textContent).not.toContain(
      messages.inviteLinkExpires.replace("{date}", expected),
    );
    expect(
      row.queryByRole("textbox", { name: messages.inviteLink }),
    ).toBeNull();
    expect(row.queryByRole("button", { name: messages.copyLink })).toBeNull();
    expect(row.queryByRole("button", { name: messages.copied })).toBeNull();
    expect(write).toHaveBeenCalledTimes(1);
    const revoke = row.getByRole<HTMLButtonElement>("button", {
      name: messages.revoke,
    });
    expect(revoke.disabled).toBe(false);
    fireEvent.click(revoke);
    await waitFor(() => expect(revoked).toStrictEqual([invitationId]));
  } finally {
    rs.useRealTimers();
  }
});

function invitationFixture(
  issue: (email: string) => string = () => "first-invitation",
  revoked: string[] = [],
): Partial<ServiceImpl<typeof OrganizationService>> {
  let invitations: { email: string; invitationId: string }[] = [];
  return {
    listOrganizationMembers: () => ({ members: [owner] }),
    listOrganizationInvitations: () => ({ invitations }),
    inviteOrganizationMember: ({ email }) => {
      const invitationId = issue(email);
      const emailKey = email.toLowerCase();
      invitations = [
        { email: emailKey, invitationId },
        ...invitations.filter((item) => item.email !== emailKey),
      ];
      return { invitationId };
    },
    revokeOrganizationInvitation: ({ invitationId }) => {
      revoked.push(invitationId);
      invitations = invitations.filter(
        (item) => item.invitationId !== invitationId,
      );
      return {};
    },
  };
}

test("keeps the previous invitation when the next invitation fails", async () => {
  const revoked: string[] = [];
  mount(
    "/orgs/studio/settings/members",
    invitationFixture((email) => {
      if (email !== "first@example.test")
        throw new ConnectError("invalid email", Code.InvalidArgument);
      return "first-invitation";
    }, revoked),
  );

  await screen.findByLabelText(messages.email);
  const invite = async (address: string) => {
    fireEvent.change(screen.getByLabelText(messages.email), {
      target: { value: address },
    });
    fireEvent.click(
      screen.getByRole("button", { name: messages.inviteMember }),
    );
    await waitFor(() => expect(client.isMutating()).toBe(0));
  };
  const link = () =>
    screen.getByRole("textbox", {
      name: messages.inviteLink,
    }) as HTMLInputElement;

  await invite("first@example.test");
  const url = `${window.location.origin}/invite/first-invitation`;
  await waitFor(() => expect(link().value).toBe(url));

  await invite("second@example.test");
  await screen.findByText(messages.failed);
  expect(link().value).toBe(url);

  fireEvent.click(screen.getByRole("button", { name: messages.revoke }));
  await waitFor(() => expect(revoked).toStrictEqual(["first-invitation"]));
  await waitFor(() =>
    expect(
      screen.queryByRole("textbox", { name: messages.inviteLink }),
    ).toBeNull(),
  );
});

test("shows no stale email error after a successful invitation", async () => {
  mount("/orgs/studio/settings/members", invitationFixture());
  const email = () => screen.getByLabelText(messages.email) as HTMLInputElement;
  const send = () =>
    fireEvent.click(
      screen.getByRole("button", { name: messages.inviteMember }),
    );
  await screen.findByLabelText(messages.email);

  send();
  await waitFor(() =>
    expect(email().getAttribute("aria-invalid")).toBe("true"),
  );

  fireEvent.change(email(), { target: { value: "qa@example.test" } });
  send();
  await screen.findByRole("textbox", { name: messages.inviteLink });
  await waitFor(() => expect(email().disabled).toBe(false));
  // Chromium reads the emptied required field again by itself. happy-dom does
  // not, so this event asks the field to do it.
  await act(async () => {
    fireEvent.input(email());
  });
  expect(email().value).toBe("");
  expect(email().getAttribute("aria-invalid")).not.toBe("true");

  // The new field still explains the next rejected submit.
  send();
  await waitFor(() =>
    expect(email().getAttribute("aria-invalid")).toBe("true"),
  );
});

test("says how to copy the invitation link when the clipboard refuses", async () => {
  using write = rs
    .spyOn(navigator.clipboard, "writeText")
    .mockRejectedValueOnce(new DOMException("denied", "NotAllowedError"))
    .mockResolvedValue();
  mount("/orgs/studio/settings/members", invitationFixture());
  fireEvent.change(await screen.findByLabelText(messages.email), {
    target: { value: "qa@example.test" },
  });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  const copy = await screen.findByRole("button", { name: messages.copyLink });

  fireEvent.click(copy);
  expect(await screen.findByText(messages.copyLinkFailed)).toBeTruthy();
  expect(screen.queryByRole("button", { name: messages.copied })).toBeNull();

  fireEvent.click(copy);
  await screen.findByRole("button", { name: messages.copied });
  expect(screen.queryByText(messages.copyLinkFailed)).toBeNull();
  expect(write).toHaveBeenLastCalledWith(
    `${window.location.origin}/invite/first-invitation`,
  );
});

test.each([
  { outcome: "success", errorCode: undefined },
  { outcome: "missing invitation", errorCode: Code.NotFound },
  { outcome: "retryable failure", errorCode: Code.Unavailable },
])(
  "pauses sharing during invitation revocation ($outcome)",
  async ({ errorCode }) => {
    const first = {
      email: "first@example.test",
      invitationId: "first-invitation",
    };
    const second = {
      email: "second@example.test",
      invitationId: "second-invitation",
    };
    let invitations = [first, second];
    let finishRevoke = () => {};
    const pendingRevoke = new Promise<void>((resolve) => {
      finishRevoke = resolve;
    });
    const revokeInvitation = rs.fn(async () => {
      await pendingRevoke;
      if (errorCode !== Code.Unavailable) invitations = [second];
      if (errorCode) throw new ConnectError("revoke failed", errorCode);
      return {};
    });
    using write = rs
      .spyOn(navigator.clipboard, "writeText")
      .mockResolvedValue();
    mount("/orgs/studio/settings/members", {
      listOrganizationMembers: () => ({ members: [owner] }),
      listOrganizationInvitations: () => ({ invitations }),
      revokeOrganizationInvitation: revokeInvitation,
    });

    const region = await screen.findByRole("region", { name: first.email });
    const row = within(region);
    const link = row.getByRole<HTMLInputElement>("textbox", {
      name: messages.inviteLink,
    });
    const copy = row.getByRole<HTMLButtonElement>("button", {
      name: messages.copyLink,
    });
    const revoke = row.getByRole<HTMLButtonElement>("button", {
      name: messages.revoke,
    });
    const otherRow = within(screen.getByRole("region", { name: second.email }));
    const otherCopy = otherRow.getByRole<HTMLButtonElement>("button", {
      name: messages.copyLink,
    });
    const url = `${window.location.origin}/invite/${first.invitationId}`;
    expect(copy.disabled).toBe(false);
    expect(link.value).toBe(url);

    fireEvent.click(revoke);
    fireEvent.click(copy);
    expect(write).not.toHaveBeenCalled();
    expect(fireEvent.copy(link)).toBe(false);
    await waitFor(() => expect(revokeInvitation).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(revoke.disabled).toBe(true));
    expect(copy.disabled).toBe(true);
    expect(link.disabled).toBe(true);
    expect(link.value).toBe("");
    expect(otherCopy.disabled).toBe(false);
    fireEvent.click(copy);
    expect(write).not.toHaveBeenCalled();

    await act(async () => finishRevoke());
    if (errorCode === Code.Unavailable) {
      await waitFor(() => expect(copy.disabled).toBe(false));
      expect(link.disabled).toBe(false);
      expect(link.value).toBe(url);
      fireEvent.click(copy);
      await row.findByRole("button", { name: messages.copied });
      expect(write).toHaveBeenCalledWith(url);
    } else {
      await waitFor(() => expect(region.isConnected).toBe(false));
    }
    expect(otherCopy.disabled).toBe(false);
  },
);

test("keeps sharing paused when Members returns during invitation revocation", async () => {
  const invitation = {
    email: "pending@example.test",
    invitationId: "pending-invitation",
  };
  let failDirectory = false;
  let finishRevoke = () => {};
  const pendingRevoke = new Promise<void>((resolve) => {
    finishRevoke = resolve;
  });
  const revokeInvitation = rs.fn(async () => {
    await pendingRevoke;
    throw new ConnectError("revoke failed", Code.Unavailable);
  });
  using write = rs.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => {
      if (failDirectory) throw new ConnectError("offline", Code.Unavailable);
      return { organizations: [personal, team] };
    },
    listOrganizationMembers: () => ({ members: [owner] }),
    listOrganizationInvitations: () => ({ invitations: [invitation] }),
    revokeOrganizationInvitation: revokeInvitation,
  });

  const original = await screen.findByRole("region", {
    name: invitation.email,
  });
  fireEvent.click(
    within(original).getByRole("button", { name: messages.revoke }),
  );
  await waitFor(() => expect(revokeInvitation).toHaveBeenCalledTimes(1));

  const directory = { queryKey: ["directory", owner.userId], exact: true };
  failDirectory = true;
  await act(async () => client.invalidateQueries(directory));
  await screen.findByRole("button", { name: messages.retry });
  expect(original.isConnected).toBe(false);

  failDirectory = false;
  await act(async () => client.refetchQueries(directory));
  const row = within(
    await screen.findByRole("region", { name: invitation.email }),
  );
  const copy = row.getByRole<HTMLButtonElement>("button", {
    name: messages.copyLink,
  });
  const link = row.getByRole<HTMLInputElement>("textbox", {
    name: messages.inviteLink,
  });
  const revoke = row.getByRole<HTMLButtonElement>("button", {
    name: messages.revoke,
  });
  expect(copy.disabled).toBe(true);
  expect(link.disabled).toBe(true);
  expect(link.value).toBe("");
  expect(revoke.disabled).toBe(true);
  fireEvent.click(copy);
  expect(write).not.toHaveBeenCalled();

  await act(async () => finishRevoke());
  await waitFor(() => expect(copy.disabled).toBe(false));
  expect(link.disabled).toBe(false);
  expect(revoke.disabled).toBe(false);
  const url = `${window.location.origin}/invite/${invitation.invitationId}`;
  expect(link.value).toBe(url);
  fireEvent.click(copy);
  await row.findByRole("button", { name: messages.copied });
  expect(write).toHaveBeenCalledExactlyOnceWith(url);
});

test("confirms a slow copy only for the invitation that was copied", async () => {
  let finishCopy = () => {};
  using write = rs.spyOn(navigator.clipboard, "writeText").mockImplementation(
    () =>
      new Promise<void>((resolve) => {
        finishCopy = resolve;
      }),
  );
  let issued = 0;
  mount(
    "/orgs/studio/settings/members",
    invitationFixture(() =>
      issued++ === 0 ? "first-invitation" : "second-invitation",
    ),
  );
  const invite = async (address: string) => {
    fireEvent.change(await screen.findByLabelText(messages.email), {
      target: { value: address },
    });
    fireEvent.click(
      screen.getByRole("button", { name: messages.inviteMember }),
    );
    await waitFor(() => expect(client.isMutating()).toBe(0));
  };
  const link = () =>
    screen.getByRole("textbox", {
      name: messages.inviteLink,
    }) as HTMLInputElement;

  await invite("first@example.test");
  await waitFor(() => expect(link().value).toContain("first-invitation"));
  fireEvent.click(screen.getByRole("button", { name: messages.copyLink }));
  expect(write).toHaveBeenCalledTimes(1);

  await invite("First@example.test");
  await waitFor(() => expect(link().value).toContain("second-invitation"));

  // The toast store outlives a test, so count the toasts of earlier tests.
  const earlierToasts = screen.queryAllByText(messages.inviteLinkCopied).length;
  await act(async () => {
    finishCopy();
  });
  expect(screen.getByRole("button", { name: messages.copyLink })).toBeTruthy();
  expect(screen.queryByRole("button", { name: messages.copied })).toBeNull();
  expect(screen.queryAllByText(messages.inviteLinkCopied)).toHaveLength(
    earlierToasts,
  );
});

test("explains at the email field that the inviter is already a member", async () => {
  mount(
    "/orgs/studio/settings/members",
    invitationFixture((email) => {
      if (email === "me@example.test")
        throw new ConnectError("already a member", Code.AlreadyExists);
      return "first-invitation";
    }),
  );
  const email = async () =>
    (await screen.findByLabelText(messages.email)) as HTMLInputElement;
  const invite = async (address: string) => {
    fireEvent.change(await email(), { target: { value: address } });
    fireEvent.click(
      screen.getByRole("button", { name: messages.inviteMember }),
    );
  };
  const link = () =>
    screen.queryByRole("textbox", { name: messages.inviteLink });

  await invite("me@example.test");
  expect(await screen.findByText(messages.inviteAlreadyMember)).toBeTruthy();
  await waitFor(() =>
    expect(
      (screen.getByLabelText(messages.email) as HTMLInputElement).disabled,
    ).toBe(false),
  );
  expect((await email()).getAttribute("aria-invalid")).toBe("true");
  expect(screen.queryByText(messages.failed)).toBeNull();
  expect(link()).toBeNull();

  fireEvent.change(await email(), { target: { value: "qa@example.test" } });
  expect(screen.queryByText(messages.inviteAlreadyMember)).toBeNull();
  await invite("qa@example.test");
  await waitFor(() => expect(link()).toBeTruthy());
});

test("lets the inviter correct a self-invitation before directory reads finish", async () => {
  let holdOrganizations = false;
  const heldOrganizations: (() => void)[] = [];
  let memberReads = 0;
  mount("/orgs/studio/settings/members", {
    listOrganizations: async ({ pageToken }) => {
      if (holdOrganizations) {
        // Workaround: the console tsconfig lib lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        await new Promise<void>((resolve) => {
          heldOrganizations.push(resolve);
        });
      }
      return pageToken
        ? { organizations: [team] }
        : { organizations: [personal], nextPageToken: "next" };
    },
    listOrganizationMembers: () => {
      memberReads += 1;
      return { members: [owner] };
    },
    inviteOrganizationMember: () => {
      throw new ConnectError("already a member", Code.AlreadyExists);
    },
  });
  const email = await screen.findByLabelText<HTMLInputElement>(messages.email);
  expect(memberReads).toBe(1);

  holdOrganizations = true;
  fireEvent.change(email, { target: { value: "me@example.test" } });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  expect(await screen.findByText(messages.inviteAlreadyMember)).toBeTruthy();
  // Let a roster refresh complete while the next organization read is held.
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });

  const beforeRelease = screen.getByLabelText<HTMLInputElement>(messages.email);
  expect(beforeRelease.disabled).toBe(false);
  expect(beforeRelease.value).toBe("me@example.test");
  expect(beforeRelease.getAttribute("aria-invalid")).toBe("true");
  expect(
    screen.getByRole<HTMLButtonElement>("button", {
      name: messages.inviteMember,
    }).disabled,
  ).toBe(false);
  expect(
    screen.queryByRole("textbox", { name: messages.inviteLink }),
  ).toBeNull();

  await act(async () => {
    for (const release of heldOrganizations) release();
  });
  await waitFor(() =>
    expect(
      screen.getByLabelText<HTMLInputElement>(messages.email).disabled,
    ).toBe(false),
  );
  const afterRelease = screen.getByLabelText<HTMLInputElement>(messages.email);
  expect(afterRelease.value).toBe("me@example.test");
  expect(afterRelease.getAttribute("aria-invalid")).toBe("true");
  expect(screen.getByText(messages.inviteAlreadyMember)).toBeTruthy();
  expect(
    screen.queryByRole("textbox", { name: messages.inviteLink }),
  ).toBeNull();
});

test("keeps the already-member explanation when an unchanged retry fails", async () => {
  const attempted: string[] = [];
  mount(
    "/orgs/studio/settings/members",
    invitationFixture((email) => {
      attempted.push(email);
      if (attempted.length === 1) {
        throw new ConnectError("already a member", Code.AlreadyExists);
      }
      throw new ConnectError("unavailable", Code.Unavailable);
    }),
  );
  await screen.findByLabelText(messages.email);

  fireEvent.change(screen.getByLabelText(messages.email), {
    target: { value: "me@example.test" },
  });
  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  expect(await screen.findByText(messages.inviteAlreadyMember)).toBeTruthy();
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", {
        name: messages.inviteMember,
      }).disabled,
    ).toBe(false),
  );
  expect(
    screen.getByLabelText(messages.email).getAttribute("aria-invalid"),
  ).toBe("true");

  fireEvent.click(screen.getByRole("button", { name: messages.inviteMember }));
  await waitFor(() => {
    expect(screen.getByText(messages.failed)).toBeTruthy();
    expect(
      screen.getByLabelText<HTMLInputElement>(messages.email).disabled,
    ).toBe(false);
    expect(
      screen.getByLabelText(messages.email).getAttribute("aria-invalid"),
    ).toBe("true");
  });
  expect(screen.getByLabelText<HTMLInputElement>(messages.email).value).toBe(
    "me@example.test",
  );
  expect(screen.getByText(messages.inviteAlreadyMember)).toBeTruthy();
  expect(attempted).toStrictEqual(["me@example.test", "me@example.test"]);

  fireEvent.change(screen.getByLabelText(messages.email), {
    target: { value: "other@example.test" },
  });
  expect(screen.queryByText(messages.inviteAlreadyMember)).toBeNull();
  fireEvent.change(screen.getByLabelText(messages.email), {
    target: { value: "me@example.test" },
  });
  expect(screen.queryByText(messages.inviteAlreadyMember)).toBeNull();
});

test("invites bracketed IP domains and blocks invalid invitation addresses", async () => {
  const attempted: string[] = [];
  mount(
    "/orgs/studio/settings/members",
    invitationFixture((email) => {
      attempted.push(email);
      // Accounts rejects these addresses with invalid_argument.
      if (
        email.startsWith(".") ||
        new TextEncoder().encode(email).length > 254
      ) {
        throw new ConnectError("invalid email", Code.InvalidArgument);
      }
      return `invitation-${attempted.length}`;
    }),
  );
  await screen.findByLabelText(messages.email);
  const email = () => screen.getByLabelText(messages.email) as HTMLInputElement;
  const invite = async (address: string, nativeRejected = false) => {
    fireEvent.change(email(), { target: { value: address } });
    // happy-dom's email check accepts domain literals while a browser's
    // rejects them. Mark the field invalid natively to follow the browser.
    if (nativeRejected) email().setCustomValidity("native email grammar");
    fireEvent.click(
      screen.getByRole("button", { name: messages.inviteMember }),
    );
  };
  const links = () =>
    screen.queryAllByRole("textbox", { name: messages.inviteLink });

  await invite("first.last+tag@example.test");
  await waitFor(() => expect(links()).toHaveLength(1));
  await invite("local@[192.0.2.1]", true);
  await waitFor(() => expect(links()).toHaveLength(2));
  await invite("local@[2001:db8::1]", true);
  await waitFor(() => expect(links()).toHaveLength(3));
  expect(attempted).toStrictEqual([
    "first.last+tag@example.test",
    "local@[192.0.2.1]",
    "local@[2001:db8::1]",
  ]);

  const overlong = `${"a".repeat(251)}@b.co`;
  expect(overlong).toHaveLength(256);
  for (const address of [overlong, ".local@example.test"]) {
    await invite(address);
    expect(await screen.findByText(messages.emailInvalid)).toBeTruthy();
    expect(email().getAttribute("aria-invalid")).toBe("true");
    expect(links()).toHaveLength(3);
  }
  // Neither invalid address reached the API.
  expect(attempted).toStrictEqual([
    "first.last+tag@example.test",
    "local@[192.0.2.1]",
    "local@[2001:db8::1]",
  ]);
  expect(screen.queryByText(messages.failed)).toBeNull();
});

test("closes a transfer confirmation whose target left the roster", async () => {
  const transfers: unknown[] = [];
  let roster = [
    owner,
    {
      userId: "alice",
      membershipId: "alice-member",
      role: OrganizationRole.MEMBER,
    },
    {
      userId: "cai",
      membershipId: "cai-member",
      role: OrganizationRole.MEMBER,
    },
  ];
  mount("/orgs/studio/settings/members", {
    listOrganizationMembers: () => ({ members: roster }),
    transferOrganizationOwnership: (request) => {
      transfers.push(request);
      return {};
    },
  });
  await screen.findByText("cai");

  const transferButtons = screen.getAllByRole("button", {
    name: /^Transfer ownership to /,
  });
  fireEvent.click(transferButtons[1]);
  const alertDialog = await screen.findByRole("alertdialog");
  expect(
    within(alertDialog).getByRole("heading", {
      name: "Transfer ownership to cai?",
    }),
  ).toBeTruthy();

  // Another client removes the target before the viewer confirms.
  roster = [roster[0]!, roster[1]!];
  await act(() => client.invalidateQueries({ queryKey: ["directory"] }));

  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(screen.getByText(messages.confirmationClosed)).toBeTruthy();
  expect(transfers).toHaveLength(0);

  // A new confirmation clears the explanation.
  fireEvent.click(
    screen.getByRole("button", { name: "Transfer ownership to alice" }),
  );
  await screen.findByRole("alertdialog");
  expect(screen.queryByText(messages.confirmationClosed)).toBeNull();
});

test.each(["remove", "transfer"] as const)(
  "retires a %s confirmation when reconnect returns the target with a new membership ID",
  async (kind) => {
    const requests: Array<{
      organizationId?: string;
      membershipId?: string;
    }> = [];
    let roster = [
      owner,
      {
        userId: "alice",
        membershipId: "alice-old",
        role: OrganizationRole.MEMBER,
      },
    ];
    let reads = 0;
    const record = (request: {
      organizationId?: string;
      membershipId?: string;
    }) => {
      requests.push(request);
      return {};
    };
    mount("/orgs/studio/settings/members", {
      listOrganizationMembers: () => {
        reads += 1;
        return { members: roster };
      },
      ...(kind === "remove"
        ? { removeOrganizationMember: record }
        : { transferOrganizationOwnership: record }),
    });
    await screen.findByText("alice");
    expect(reads).toBe(1);

    const action =
      kind === "remove" ? "Remove alice" : "Transfer ownership to alice";
    const title =
      kind === "remove" ? "Remove alice?" : "Transfer ownership to alice?";
    fireEvent.click(screen.getByRole("button", { name: action }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByRole("heading", { name: title })).toBeTruthy();

    // Alice leaves and rejoins under a new membership ID before reconnect.
    roster = [
      owner,
      {
        userId: "alice",
        membershipId: "alice-new",
        role: OrganizationRole.MEMBER,
      },
    ];
    await act(async () => onlineManager.setOnline(false));
    await act(async () => onlineManager.setOnline(true));

    await waitFor(() => expect(reads).toBe(2));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.getByText(messages.confirmationClosed)).toBeTruthy();
    expect(requests).toStrictEqual([]);

    // A fresh decision targets the new membership.
    fireEvent.click(screen.getByRole("button", { name: action }));
    const freshDialog = within(await screen.findByRole("alertdialog"));
    fireEvent.click(
      freshDialog.getByRole("button", {
        name: kind === "remove" ? messages.remove : messages.transfer,
      }),
    );
    await waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]!.organizationId).toBe("shared");
    expect(requests[0]!.membershipId).toBe("alice-new");
  },
);

test("closes a delete confirmation after the viewer stops owning the organization", async () => {
  const deleted: unknown[] = [];
  let viewer: typeof owner = owner;
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({
      organizations: [personal, { ...team, membership: viewer }],
    }),
    listOrganizationMembers: () => ({ members: [viewer] }),
    deleteOrganization: (request) => {
      deleted.push(request);
      return {};
    },
  });
  await screen.findByRole("button", { name: messages.deleteOrganization });

  fireEvent.click(
    screen.getByRole("button", { name: messages.deleteOrganization }),
  );
  await screen.findByRole("alertdialog");

  viewer = { ...owner, role: OrganizationRole.MEMBER };
  await act(() => client.invalidateQueries({ queryKey: ["directory"] }));

  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(
    screen.queryByRole("button", { name: messages.deleteOrganization }),
  ).toBeNull();
  expect(screen.getByText(messages.confirmationClosed)).toBeTruthy();
  expect(deleted).toHaveLength(0);
});

test("does not report a confirmed transfer as a stale confirmation while the directory refreshes", async () => {
  let transferred = false;
  let releaseOrganizations: () => void = () => {};
  const organizationsHeld = new Promise<void>((resolve) => {
    releaseOrganizations = resolve;
  });
  let membersReads = 0;
  mount("/orgs/studio/settings/members", {
    // The organization directory finishes after the roster, so the roster shows
    // the new owner while the confirmed action is still waiting for the refresh.
    listOrganizations: async () => {
      if (transferred) await organizationsHeld;
      return { organizations: [personal, team] };
    },
    listOrganizationMembers: () => {
      if (transferred) membersReads += 1;
      return {
        members: [
          {
            ...owner,
            role: transferred
              ? OrganizationRole.MEMBER
              : OrganizationRole.OWNER,
          },
          {
            userId: "alice",
            membershipId: "alice-member",
            role: transferred
              ? OrganizationRole.OWNER
              : OrganizationRole.MEMBER,
          },
          {
            userId: "cai",
            membershipId: "cai-member",
            role: OrganizationRole.MEMBER,
          },
        ],
      };
    },
    transferOrganizationOwnership: () => {
      transferred = true;
      return {};
    },
  });
  await screen.findByText("cai");

  fireEvent.click(
    screen.getByRole("button", { name: "Transfer ownership to alice" }),
  );
  const alertDialog = await screen.findByRole("alertdialog");
  fireEvent.click(
    within(alertDialog).getByRole("button", {
      name: messages.transfer,
    }),
  );

  await waitFor(() => expect(membersReads).toBeGreaterThan(0));
  // Let the refreshed roster render while the organization refresh is held.
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(screen.queryByText(messages.confirmationClosed)).toBeNull();

  releaseOrganizations();
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(screen.queryByText(messages.confirmationClosed)).toBeNull();
});

test("settings and the catalog share the signed-in directory across visits", async () => {
  const ensure = rs.fn(() => ({ organization: personal }));
  const list = rs.fn(() => ({ organizations: [personal, team] }));
  const roster = rs.fn(() => ({ members: [owner] }));
  mount("/orgs/studio/", {
    ensurePersonalOrganization: ensure,
    listOrganizations: list,
    listOrganizationMembers: roster,
  });
  fireEvent.click(
    await screen.findByRole("link", { name: messages.manageMembers }),
  );
  expect(window.location.pathname).toBe("/orgs/studio/settings/members");
  await screen.findByLabelText(messages.email);
  fireEvent.click(screen.getByRole("link", { name: messages.permissions }));
  expect(
    screen.getByRole("heading", { name: messages.permissions }),
  ).toBeTruthy();
  fireEvent.click(screen.getByRole("link", { name: messages.billing }));
  expect(screen.getByRole("heading", { name: messages.billing })).toBeTruthy();
  fireEvent.click(screen.getByRole("link", { name: "Delino Console" }));
  expect(screen.getByRole("heading", { name: team.name })).toBeTruthy();
  expect(ensure).toHaveBeenCalledTimes(1);
  expect(list).toHaveBeenCalledTimes(1);
  expect(roster).toHaveBeenCalledTimes(1);
});

test("a directory refresh removes access after an in-document product switch", async () => {
  let granted = true;
  mount(
    "/orgs/studio/",
    {
      listOrganizations: () => ({
        organizations: granted ? [personal, team] : [personal],
      }),
    },
    { sandrun: () => <p>Private runs</p> },
  );
  fireEvent.click(await screen.findByRole("link", { name: "Open SandRun" }));
  expect(screen.getByText("Private runs")).toBeTruthy();
  granted = false;
  await act(() => client.invalidateQueries({ queryKey: ["directory"] }));
  await screen.findByText(messages.missing);
  expect(screen.queryByText("Private runs")).toBeNull();
});

test("a modified click keeps the current page and leaves navigation to the browser", async () => {
  mount("/orgs/studio/");
  const link = await screen.findByRole("link", { name: messages.billing });
  using push = rs.spyOn(window.history, "pushState");
  // Stop the simulated browser's default action after React handles the link.
  let intercepted = true;
  document.addEventListener(
    "click",
    (event) => {
      intercepted = event.defaultPrevented;
      event.preventDefault();
    },
    { once: true },
  );
  fireEvent.click(link, { metaKey: true });
  expect(intercepted).toBe(false);
  expect(push).not.toHaveBeenCalled();
  expect(window.location.pathname).toBe("/orgs/studio/");
});

test("uses the singular member label in the team Permissions footer", async () => {
  mount("/orgs/studio/settings/permissions", {
    listOrganizationMembers: () => ({ members: [owner] }),
  });
  await screen.findByText(
    "Member: 1 · Owners manage grants for all non-owner members.",
  );
});

test("uses the singular member label in the compact Permissions footer", async () => {
  using _matchMedia = rs
    .spyOn(window, "matchMedia")
    .mockImplementation((query: string) => ({
      matches: query === "(max-width: 760px)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));
  mount("/orgs/studio/settings/permissions", {
    listOrganizationMembers: () => ({ members: [owner] }),
  });
  expect(
    await screen.findByText(
      "Member: 1 · Owners manage grants for all non-owner members.",
    ),
  ).toBeTruthy();
  expect(
    document.querySelector(".console-permission-cards-footer"),
  ).toBeTruthy();
});

test("explains fixed membership and owner access on the personal Permissions page", async () => {
  mount("/orgs/personal-me/settings/permissions", {
    listOrganizationMembers: () => ({ members: [owner] }),
  });
  await screen.findByText(messages.permissionsPersonalNotice);
  expect(screen.getByText("Member: 1")).toBeTruthy();
  expect(screen.getAllByText(messages.admin).length).toBeGreaterThan(0);
  expect(screen.queryByText(messages.permissionsDescription)).toBeNull();
  expect(screen.queryByText(messages.permissionsOwnerNotice)).toBeNull();
  expect(
    screen.queryByText(
      "Member: 1 · Owners manage grants for all non-owner members.",
    ),
  ).toBeNull();
});

test("explains the personal organization Members page once", async () => {
  mount("/orgs/personal-me/settings/members", {
    listOrganizationMembers: () => ({ members: [owner] }),
  });
  await screen.findByRole("heading", { name: messages.members, level: 1 });
  expect(screen.getAllByText(messages.personalMembersDescription)).toHaveLength(
    1,
  );
});

test.each([
  [
    "owner",
    OrganizationRole.OWNER,
    messages.membersDescription.replace("{name}", team.name),
  ],
  ["administrator", OrganizationRole.ADMIN, messages.membersAdminDescription],
  [
    "ordinary member",
    OrganizationRole.MEMBER,
    messages.membersMemberDescription,
  ],
])(
  "describes the Members page actions available to the %s",
  async (_label, role, description) => {
    const viewer = { ...owner, role };
    const peer = {
      membershipId: "peer-member",
      userId: "peer-user",
      role: OrganizationRole.MEMBER,
    };
    mount("/orgs/studio/settings/members", {
      listOrganizations: () => ({
        organizations: [personal, { ...team, membership: viewer }],
      }),
      listOrganizationMembers: () => ({ members: [viewer, peer] }),
    });
    await screen.findByText(description);
    if (role !== OrganizationRole.OWNER) {
      expect(
        screen.queryByText(
          messages.membersDescription.replace("{name}", team.name),
        ),
      ).toBeNull();
    }
  },
);

test("shows an ordinary member the roster and Leave without management controls", async () => {
  const viewer = {
    membershipId: "viewer-member",
    userId: owner.userId,
    role: OrganizationRole.MEMBER,
  };
  const peer = {
    membershipId: "peer-member",
    userId: "peer-user",
    role: OrganizationRole.MEMBER,
  };
  mount("/orgs/studio/settings/members", {
    listOrganizations: () => ({
      organizations: [personal, { ...team, membership: viewer }],
    }),
    listOrganizationMembers: () => ({ members: [viewer, peer] }),
  });
  expect(
    await screen.findByText(messages.membersMemberDescription),
  ).toBeTruthy();
  expect(screen.getByText("peer-user")).toBeTruthy();
  expect(
    screen.getByRole("button", {
      name: messages.leaveForMember.replace("{user}", viewer.userId),
    }),
  ).toBeTruthy();
  expect(
    screen.queryByText(
      messages.membersDescription.replace("{name}", team.name),
    ),
  ).toBeNull();
  expect(screen.queryByLabelText(messages.email)).toBeNull();
  expect(
    screen.queryByRole("combobox", {
      name: messages.roleForMember.replace("{user}", peer.userId),
    }),
  ).toBeNull();
  expect(
    screen.queryByRole("button", { name: messages.deleteOrganization }),
  ).toBeNull();
});

test.each([
  ["/orgs/studio/settings/members", "Members", "Members · Delino Console"],
  [
    "/orgs/studio/settings/permissions",
    "Permissions",
    "Permissions · Delino Console",
  ],
  ["/orgs/studio/settings/billing", "Billing", "Billing · Delino Console"],
  ["/orgs/studio/", "Studio", "Products · Delino Console"],
] as const)("sets the document title for %s", async (path, heading, title) => {
  document.title = "Delino Console";
  mount(path, {
    listOrganizationMembers: () => ({ members: [owner] }),
  });
  await screen.findByRole("heading", { level: 1, name: heading });
  expect(document.title).toBe(title);
});

test("localizes the document title for the active section", async () => {
  document.title = "Delino Console";
  mount(
    "/orgs/studio/settings/members",
    { listOrganizationMembers: () => ({ members: [owner] }) },
    undefined,
    { lang: "ko", messages: ko },
  );
  await screen.findByRole("heading", { level: 1, name: ko.members });
  expect(document.title).toBe(`${ko.members} · Delino Console`);
});

test("formats the member count for the selected language", async () => {
  const viewer = {
    membershipId: "member-0",
    userId: owner.userId,
    role: OrganizationRole.MEMBER,
  };
  const roster = Array.from({ length: 1_001 }, (_, index) =>
    index === 0
      ? viewer
      : {
          membershipId: `member-${index}`,
          userId: `user-${index}`,
          role: OrganizationRole.MEMBER,
        },
  );
  const memberTeam = { ...team, membership: viewer };
  const reads: string[] = [];
  mount(
    "/orgs/studio/settings/members",
    {
      listOrganizations: () => ({
        organizations: [personal, memberTeam],
      }),
      listOrganizationMembers: ({ pageToken }) => {
        reads.push(pageToken);
        const start = Number(pageToken || 0);
        const end = start + 200;
        return {
          members: roster.slice(start, end),
          nextPageToken: end < roster.length ? String(end) : "",
        };
      },
    },
    undefined,
    { lang: "de", messages: de },
  );
  const expectHeading = (expected: string) =>
    waitFor(() =>
      expect(document.getElementById("members-list-heading")?.textContent).toBe(
        expected,
      ),
    );
  await expectHeading("Organisationsmitglieder (1.001)");
  expect(reads).toHaveLength(6);
  expect(document.querySelectorAll(".console-member-row")).toHaveLength(1_001);

  fireEvent.click(screen.getByRole("combobox", { name: de.language }));
  fireEvent.click(await screen.findByRole("option", { name: "English" }));
  await expectHeading("Organization members (1,001)");

  fireEvent.click(screen.getByRole("combobox", { name: messages.language }));
  fireEvent.click(await screen.findByRole("option", { name: "Deutsch" }));
  await expectHeading("Organisationsmitglieder (1.001)");
});

test("formats the Permissions footer count for the selected language over six pages", async () => {
  const admin = { ...owner, role: OrganizationRole.ADMIN };
  const memberTeam = { ...team, membership: admin };
  const roster = Array.from({ length: 1_001 }, (_, index) =>
    index === 0
      ? admin
      : index === 1
        ? { ...owner, userId: "owner-2", membershipId: "owner-2" }
        : {
            membershipId: `member-${index}`,
            userId: `user-${index}`,
            role: OrganizationRole.MEMBER,
          },
  );
  const reads: string[] = [];
  mount(
    "/orgs/studio/settings/permissions",
    {
      listOrganizations: () => ({
        organizations: [personal, memberTeam],
      }),
      listOrganizationMembers: ({ pageToken }) => {
        reads.push(pageToken);
        const start = Number(pageToken || 0);
        const end = start + 200;
        return {
          members: roster.slice(start, end),
          nextPageToken: end < roster.length ? String(end) : "",
        };
      },
    },
    undefined,
    { lang: "de", messages: de },
  );
  const footer = () =>
    document.querySelector(".console-table-footer")?.textContent;
  await waitFor(() =>
    expect(footer()).toBe(
      de["permissionsFooter.other"].replace(
        "{count}",
        new Intl.NumberFormat("de").format(1_001),
      ),
    ),
  );
  expect(reads).toHaveLength(6);

  fireEvent.click(screen.getByRole("combobox", { name: de.language }));
  fireEvent.click(await screen.findByRole("option", { name: "English" }));
  await waitFor(() =>
    expect(footer()).toBe(
      messages["permissionsFooter.other"].replace(
        "{count}",
        new Intl.NumberFormat("en").format(1_001),
      ),
    ),
  );
});

test("sets the document title on the invitation and access-denied pages", async () => {
  document.title = "Delino Console";
  mount(`/invite/${invitationId}`);
  await screen.findByRole("heading", { name: messages.inviteTitle });
  expect(document.title).toBe(`${messages.inviteTitle} · Delino Console`);
  cleanup();
  client.clear();
  document.title = "Delino Console";
  mount("/orgs/missing/sandrun");
  await screen.findByText(messages.missing);
  expect(document.title).toBe(`${messages.accessDeniedTitle} · Delino Console`);
});
