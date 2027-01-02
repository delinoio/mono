// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  ConfigOptionCategory,
  ConfigOptionSchema,
  ConfigOptionValueSchema,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  CredentialUpdateSource,
  GuestOs,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  ListSessionSecretsResponseSchema,
  ListVendorCredentialsResponseSchema,
  VendorCredentialSchema,
} from "@delino/sandcrew-protos/v1/credential_pb";
import {
  ListRunnerProfilesResponseSchema,
  RunnerProfileSchema,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { GetAgentOptionsResponseSchema } from "@delino/sandcrew-protos/v1/session_pb";
import { create, isMessage } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { render, screen } from "@testing-library/react";
import { Console } from "./App.tsx";
import { AuthContextProvider } from "./auth.tsx";
import {
  ACME,
  afterEach as afterEachConsoleTest,
  auth,
  beforeEach as beforeEachConsoleTest,
  click,
  config,
  recording,
  testQueryClient,
} from "./console-test-support.tsx";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

/** A transport that answers with one model choice and no modes. */
function newSessionTransport() {
  const base = createMockTransport({ agentStepMs: 5 });
  return recording({
    ...base,
    async unary(method, ...rest) {
      const response = await base.unary(method, ...rest);
      if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
        return {
          ...response,
          message: create(ListRunnerProfilesResponseSchema, {
            profiles: [
              create(RunnerProfileSchema, {
                runnerProfileId: MOCK_IDS.linuxProfile,
                name: "Linux 4 vCPU",
                guestOs: GuestOs.LINUX,
                vcpuCount: 4,
                memoryMib: 8192n,
                diskGib: 64n,
                allowed: true,
                selectable: true,
              }),
            ],
            nextPageToken: "",
          }),
        } as never;
      }
      if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
        return {
          ...response,
          message: create(ListVendorCredentialsResponseSchema, {
            credentials: [
              create(VendorCredentialSchema, {
                vendorCredentialId: "credential-1",
                scope: CredentialScope.ORGANIZATION,
                vendor: AgentVendor.CLAUDE_CODE,
                kind: VendorCredentialKind.API_KEY,
                ownerUserId: "",
                createdAt: timestampFromMs(1_700_000_000_000),
                valueSetAt: timestampFromMs(1_700_000_000_000),
                updatedBy: CredentialUpdateSource.USER,
              }),
            ],
            nextPageToken: "",
          }),
        } as never;
      }
      if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
        return {
          ...response,
          message: create(ListSessionSecretsResponseSchema, {
            secrets: [],
            nextPageToken: "",
          }),
        } as never;
      }
      if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
        return {
          ...response,
          message: create(GetAgentOptionsResponseSchema, {
            availableModes: [],
            configOptions: [
              create(ConfigOptionSchema, {
                configOptionId: "model",
                name: "Model",
                category: ConfigOptionCategory.MODEL,
                values: [
                  create(ConfigOptionValueSchema, {
                    valueId: "simple",
                    name: "Simple",
                  }),
                ],
              }),
            ],
          }),
        } as never;
      }
      return response;
    },
  });
}

async function renderNewSession(lang: string, transport: Transport) {
  const initial = await loadInitialLanguage([lang]);
  window.history.replaceState(null, "", `/orgs/${ACME}/sessions/new`);
  render(
    <AuthContextProvider value={auth()}>
      <I18nProvider initial={initial}>
        <Console
          config={config}
          transport={transport}
          queryClient={testQueryClient()}
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
}

const cases = [
  {
    lang: "en",
    modeLabel: "Mode",
    defaultMode: "Agent default",
    defaultModel: "Agent default model",
  },
  {
    lang: "ko",
    modeLabel: "모드",
    defaultMode: "에이전트 기본값",
    defaultModel: "에이전트 기본 모델",
  },
  {
    lang: "ja",
    modeLabel: "モード",
    defaultMode: "エージェントのデフォルト",
    defaultModel: "エージェントのデフォルトモデル",
  },
  {
    lang: "zh-Hans",
    modeLabel: "模式",
    defaultMode: "智能体默认模式",
    defaultModel: "智能体默认模型",
  },
  {
    lang: "es",
    modeLabel: "Modo",
    defaultMode: "Modo predeterminado del agente",
    defaultModel: "Modelo predeterminado del agente",
  },
  {
    lang: "fr",
    modeLabel: "Mode",
    defaultMode: "Mode par défaut de l’agent",
    defaultModel: "Modèle par défaut de l’agent",
  },
  {
    lang: "de",
    modeLabel: "Modus",
    defaultMode: "Standardmodus des Agenten",
    defaultModel: "Standardmodell des Agenten",
  },
  {
    lang: "pt-BR",
    modeLabel: "Modo",
    defaultMode: "Padrão do agente",
    defaultModel: "Modelo padrão do agente",
  },
] as const;

describe("new-session model language", () => {
  test.each(cases)(
    "describes the default model without naming a mode in $lang",
    async ({ lang, modeLabel, defaultMode, defaultModel }) => {
      const { transport, calls } = newSessionTransport();
      await renderNewSession(lang, transport);

      const model = await screen.findByRole("combobox", { name: "Model" });
      expect(model.textContent).toBe(defaultModel);
      expect(screen.queryByRole("combobox", { name: modeLabel })).toBeNull();

      await click(model);
      expect(
        await screen.findByRole("option", { name: defaultModel }),
      ).toBeTruthy();
      expect(screen.getByRole("option", { name: "Simple" })).toBeTruthy();
      expect(screen.queryByRole("option", { name: defaultMode })).toBeNull();
      expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
    },
  );
}, 20_000);
