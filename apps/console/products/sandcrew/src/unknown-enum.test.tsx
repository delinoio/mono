// SPDX-License-Identifier: Apache-2.0
import {
  create,
  fromBinary,
  toBinary,
  type DescMessage,
} from "@bufbuild/protobuf";
import type { MessageShape } from "@bufbuild/protobuf";
import { type Transport } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import {
  AgentActivity,
  InputRejectionReason,
  PermissionOptionKind,
  PermissionOutcome,
  StopReason,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  Role,
} from "@delino/sandcrew-protos/v1/common_pb";
import { VendorCredentialSchema } from "@delino/sandcrew-protos/v1/credential_pb";
import { OrganizationSchema } from "@delino/sandcrew-protos/v1/organization_pb";
import {
  SessionService,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import german from "../i18n/messages/de.json";
import english from "../i18n/messages/en.json";
import spanish from "../i18n/messages/es.json";
import french from "../i18n/messages/fr.json";
import japanese from "../i18n/messages/ja.json";
import korean from "../i18n/messages/ko.json";
import portuguese from "../i18n/messages/pt-BR.json";
import chinese from "../i18n/messages/zh-Hans.json";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { TranscriptView } from "./pages/session-chat.tsx";
import { buildTranscript } from "./transcript.ts";

// A value that no generated enum of this console declares, as a newer server
// sends it. The fixtures decode it from the wire, as the console receives it.
const UNDECLARED = 99;

const ACME = MOCK_IDS.acme;
const NORTHWIND = MOCK_IDS.northwind;

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const KO_TITLE = korean["organizations.title"];

const LANGUAGES = [
  {
    lang: "en",
    title: "Organizations",
    member: "Member",
    unknown: "Unknown",
    ended: "Turn ended",
    messages: english,
  },
  {
    lang: "ko",
    title: KO_TITLE,
    member: "멤버",
    unknown: "알 수 없음",
    ended: "턴 종료",
    messages: korean,
  },
] as const;

const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

/** Encodes a message with an enum value and decodes it, as the wire does. */
function wire<Desc extends DescMessage>(
  schema: Desc,
  init: Record<string, unknown>,
): MessageShape<Desc> {
  return fromBinary(schema, toBinary(schema, create(schema, init as never)));
}

/** A response of one RPC, built like the Connect transport does. */
function response(method: { parent: unknown }, message: unknown) {
  return {
    method,
    header: new Headers(),
    trailer: new Headers(),
    stream: false,
    service: method.parent,
    message,
  } as never;
}

function organization(
  organizationId: string,
  name: string,
  callerRole: number,
) {
  return wire(OrganizationSchema, { organizationId, name, callerRole });
}

/** Replaces the response of one unary RPC and forwards the others. */
function override(
  base: Transport,
  rpc: string,
  message: (method: { parent: unknown }) => unknown,
): Transport {
  return {
    ...base,
    async unary(method, ...rest) {
      if (method.name === rpc) return response(method, message(method));
      return base.unary(method, ...rest);
    },
  };
}

let errors: unknown[][] = [];
let consoleError: typeof console.error;

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  errors = [];
  consoleError = console.error;
  console.error = (...args: unknown[]) => {
    errors.push(args);
  };
});

afterEach(() => {
  console.error = consoleError;
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

function missingTranslations() {
  return errors.filter(([event]) => event === "i18n_missing_key");
}

async function renderConsole(path: string, lang: string, transport: Transport) {
  window.history.replaceState(null, "", path);
  const initial = await loadInitialLanguage([lang]);
  render(
    <I18nProvider initial={initial}>
      <AuthContextProvider value={auth}>
        <Console
          config={config}
          transport={transport}
          queryClient={
            new QueryClient({
              defaultOptions: {
                queries: { retry: false },
                mutations: { retry: false },
              },
            })
          }
        />
      </AuthContextProvider>
    </I18nProvider>,
  );
}

function organizationsTransport() {
  return override(createMockTransport(), "ListOrganizations", () => ({
    $typeName: "delino.sandcrew.v1.ListOrganizationsResponse",
    organizations: [
      organization(ACME, "Acme Robotics", UNDECLARED),
      organization(NORTHWIND, "Northwind Labs", Role.MEMBER),
    ],
    nextPageToken: "",
  }));
}

/** Renders a permission response, optionally after its request. */
async function renderPermission(
  lang: string,
  withRequest: boolean,
  value: Record<string, unknown>,
) {
  const events = [];
  if (withRequest) {
    events.push(
      wire(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "permissionRequest",
          value: {
            permissionRequestId: "perm",
            options: [
              {
                optionId: "allow",
                name: "Allow once",
                kind: PermissionOptionKind.ALLOW_ONCE,
              },
            ],
          },
        },
      }),
    );
  }
  events.push(
    wire(TranscriptEventSchema, {
      sequence: 2n,
      event: {
        case: "permissionResponse",
        value: { permissionRequestId: "perm", ...value },
      },
    }),
  );
  const initial = await loadInitialLanguage([lang]);
  render(
    <I18nProvider initial={initial}>
      <TranscriptView
        transcript={buildTranscript(events)}
        loaded
        loadError={undefined}
        onRetry={() => {}}
        answer={async () => {}}
      />
    </I18nProvider>,
  );
  return screen.getByRole("article");
}

describe.each(LANGUAGES)(
  "unknown enum values in $lang",
  ({ lang, title, member, unknown, ended, messages }) => {
    test("shows an unknown organization role in the organization list", async () => {
      await renderConsole("/", lang, organizationsTransport());
      const list = await screen.findByRole("list", { name: title });
      const acme = within(list).getByText("Acme Robotics").closest("li")!;
      expect(acme.textContent).toContain(unknown);
      // A known role keeps its own label.
      const northwind = within(list).getByText("Northwind Labs").closest("li")!;
      expect(northwind.textContent).toContain(member);
      expect(northwind.textContent).not.toContain(unknown);
      expect(missingTranslations()).toEqual([]);
    });

    test("shows an unknown caller role in the sidenav and blocks the organization settings", async () => {
      await renderConsole(
        `/orgs/${ACME}/settings/organization`,
        lang,
        organizationsTransport(),
      );
      await waitFor(() =>
        expect(document.querySelector(".sidenav-org")).not.toBeNull(),
      );
      const org = document.querySelector(".sidenav-org")!;
      expect(org.textContent).toContain("Acme Robotics");
      expect(org.textContent).toContain(unknown);
      // An unknown caller role is not an owner or an admin.
      expect(
        document.querySelector('a[href$="/settings/organization"]'),
      ).toBeNull();
      expect(document.body.textContent).not.toContain("Acme Robotics Settings");
      expect(missingTranslations()).toEqual([]);
    });

    test("shows an unknown credential kind in the credential summary", async () => {
      const base = createMockTransport();
      const transport = override(base, "ListVendorCredentials", () => ({
        $typeName: "delino.sandcrew.v1.ListVendorCredentialsResponse",
        credentials: [
          wire(VendorCredentialSchema, {
            vendorCredentialId: "0194c000-0000-7000-8000-0000000000a1",
            scope: CredentialScope.USER,
            vendor: AgentVendor.CLAUDE_CODE,
            kind: UNDECLARED,
            ownerUserId: MOCK_USER,
          }),
        ],
        nextPageToken: "",
      }));
      await renderConsole(`/orgs/${ACME}/settings`, lang, transport);
      await waitFor(() => expect(document.body.textContent).toContain(unknown));
      const rows = [...document.querySelectorAll(".list-row")].filter((row) =>
        row.textContent?.includes(unknown),
      );
      expect(rows.length).toBeGreaterThan(0);
      expect(missingTranslations()).toEqual([]);
    });

    test("shows the localized unknown label for an undeclared permission mode in the header and selector", async () => {
      const base = createMockTransport();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const reply = await base.unary(method, ...rest);
          if (method.name === "GetSession") {
            const { session } = reply.message as {
              session?: { permissionMode: number };
            };
            if (session) session.permissionMode = UNDECLARED;
          }
          if (method.name === "ListSessionEvents") {
            const page = reply.message as unknown as {
              events: {
                event: { case?: string; value?: { permissionMode?: number } };
              }[];
            };
            for (const entry of page.events) {
              if (entry.event.case === "modeChanged" && entry.event.value) {
                entry.event.value.permissionMode = UNDECLARED;
              }
            }
          }
          return reply;
        },
      };
      await renderConsole(
        `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`,
        lang,
        transport,
      );
      await screen.findByRole("button", {
        name: messages["chat.options.title"],
      });
      expect(await screen.findByText(`Claude Code · ${unknown}`)).toBeTruthy();
      await act(async () => {
        fireEvent.click(
          screen.getByRole("button", {
            name: messages["chat.options.title"],
          }),
        );
      });
      const dialog = await screen.findByRole("dialog", {
        name: messages["chat.options.title"],
      });
      const permissions = within(dialog).getByRole("combobox", {
        name: messages["chat.options.permissions"],
      });
      await waitFor(() => expect(permissions.textContent).toContain(unknown));
      expect(permissions.textContent).not.toContain(String(UNDECLARED));
      expect(missingTranslations()).toEqual([]);
    });

    test("shows an unknown stop reason in the turn-end divider and keeps known ones", async () => {
      const unknownEvent = wire(TranscriptEventSchema, {
        sequence: 1n,
        event: { case: "turnEnded", value: { stopReason: UNDECLARED } },
      });
      const knownEvent = wire(TranscriptEventSchema, {
        sequence: 2n,
        event: {
          case: "turnEnded",
          value: { stopReason: StopReason.END_TURN },
        },
      });
      const initial = await loadInitialLanguage([lang]);
      render(
        <I18nProvider initial={initial}>
          <TranscriptView
            transcript={buildTranscript([unknownEvent, knownEvent])}
            loaded
            loadError={undefined}
            onRetry={() => {}}
          />
        </I18nProvider>,
      );
      const dividers = screen.getAllByRole("note");
      expect(dividers.map((divider) => divider.textContent)).toEqual([
        unknown,
        ended,
      ]);
      expect(missingTranslations()).toEqual([]);
    });

    test.each([
      { name: "an unknown", outcome: UNDECLARED, request: true },
      { name: "an omitted", outcome: undefined, request: true },
      { name: "an unmatched unknown", outcome: UNDECLARED, request: false },
    ])(
      "shows $name permission outcome without an answer or approval",
      async ({ outcome, request }) => {
        const permission = await renderPermission(lang, request, {
          outcome,
          optionId: "allow",
          autoApproved: true,
        });
        const article = permission.textContent!;
        expect(article).toContain(unknown);
        expect(article).not.toContain("Allow once");
        expect(article).not.toContain("allow");
        expect(article).not.toContain(
          messages["chat.permission.autoApprovedBadge"],
        );
        expect(within(permission).queryAllByRole("button")).toEqual([]);
        expect(missingTranslations()).toEqual([]);
      },
    );

    test.each([
      { request: true, option: "Allow once", autoApproved: false },
      { request: true, option: "Allow once", autoApproved: true },
      { request: false, option: "allow", autoApproved: true },
    ])(
      "shows a selected outcome (request $request, auto $autoApproved)",
      async ({ request, option, autoApproved }) => {
        const permission = await renderPermission(lang, request, {
          outcome: PermissionOutcome.SELECTED,
          optionId: "allow",
          autoApproved,
        });
        const article = permission.textContent!;
        expect(article).toContain(
          messages["chat.permission.answer"].replace("{option}", option),
        );
        expect(
          within(permission).queryByText(
            messages["chat.permission.autoApprovedBadge"],
          ) !== null,
        ).toBe(autoApproved);
        expect(article).not.toContain(unknown);
      },
    );

    test("shows a canceled outcome without approval markers", async () => {
      const permission = await renderPermission(lang, true, {
        outcome: PermissionOutcome.CANCELLED,
        autoApproved: true,
      });
      const article = permission.textContent!;
      expect(article).toContain(messages["chat.permission.cancelled"]);
      expect(article).not.toContain(
        messages["chat.permission.autoApprovedBadge"],
      );
      expect(article).not.toContain(
        messages["chat.permission.autoApproved"].split("{subject}")[0],
      );
      expect(article).not.toContain(unknown);
    });
  },
);

describe.each([
  { lang: "en", messages: english },
  { lang: "ko", messages: korean },
  { lang: "ja", messages: japanese },
  { lang: "zh-Hans", messages: chinese },
  { lang: "es", messages: spanish },
  { lang: "fr", messages: french },
  { lang: "de", messages: german },
  { lang: "pt-BR", messages: portuguese },
])("input rejection reasons in $lang", ({ lang, messages }) => {
  test("shows the unknown label for an unrecognized or unspecified reason and keeps known ones", async () => {
    const cases = [
      [UNDECLARED, messages["enum.unknown"]],
      [InputRejectionReason.UNSPECIFIED, messages["enum.unknown"]],
      [
        InputRejectionReason.MALFORMED,
        messages["enum.inputRejection.malformed"],
      ],
      [
        InputRejectionReason.UNKNOWN_PERMISSION_REQUEST,
        messages["enum.inputRejection.unknownPermissionRequest"],
      ],
      [
        InputRejectionReason.UNKNOWN_OPTION,
        messages["enum.inputRejection.unknownOption"],
      ],
      [
        InputRejectionReason.NO_ACTIVE_TURN,
        messages["enum.inputRejection.noActiveTurn"],
      ],
      [
        InputRejectionReason.UNSUPPORTED,
        messages["enum.inputRejection.unsupported"],
      ],
    ] as const;
    const events = cases.map(([reason], index) =>
      wire(TranscriptEventSchema, {
        sequence: BigInt(index + 1),
        event: {
          case: "inputRejected",
          value: { inputId: `input-${index}`, reason },
        },
      }),
    );
    const initial = await loadInitialLanguage([lang]);
    render(
      <I18nProvider initial={initial}>
        <TranscriptView
          transcript={buildTranscript(events)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
        />
      </I18nProvider>,
    );
    const dividers = screen.getAllByRole("note");
    expect(dividers.map((divider) => divider.textContent)).toEqual(
      cases.map(([, label]) =>
        messages["chat.inputRejected"].replace("{reason}", label),
      ),
    );
    expect(missingTranslations()).toEqual([]);
  });
});

describe("unknown agent activity", () => {
  test("keeps Stop available during a running turn and requests the cancellation", async () => {
    const base = createMockTransport();
    const cancelled: string[] = [];
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === SessionService.method.cancelTurn.name) {
          cancelled.push(method.name);
        }
        const reply = await base.unary(method, ...rest);
        if (method.name !== SessionService.method.listSessionEvents.name) {
          return reply;
        }
        // The seeded session ends with WAITING_FOR_PERMISSION. A newer
        // protocol minor then reports an activity that this console lacks.
        const page = reply.message as unknown as {
          events: { sequence: bigint }[];
          nextSequence: bigint;
        };
        if (page.nextSequence !== 0n) return reply;
        const last = page.events[page.events.length - 1]!.sequence;
        return {
          ...reply,
          message: {
            ...page,
            events: [
              ...page.events,
              wire(TranscriptEventSchema, {
                sequence: last + 1n,
                event: {
                  case: "sessionState",
                  value: { state: UNDECLARED },
                },
              }),
            ],
          },
        } as never;
      },
    };
    await renderConsole(
      `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`,
      "en",
      transport,
    );
    const stop = await screen.findByRole("button", { name: "Stop" });
    expect(AgentActivity[UNDECLARED]).toBeUndefined();
    await act(async () => {
      fireEvent.click(stop);
    });
    await waitFor(() => expect(cancelled).toEqual(["CancelTurn"]));
    expect(missingTranslations()).toEqual([]);
  });
});
