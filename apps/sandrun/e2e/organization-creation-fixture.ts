// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";

export const ORGANIZATION_CREATION_FIXTURE =
  "sandrun-e2e-organization-creation";

export const CREATED_ORGANIZATION_PAGE_TOKEN = "created-organization";

export enum OrganizationCreationMode {
  HoldList = "hold-list",
  HoldCreate = "hold-create",
  HoldCreateMissingOrganization = "hold-create-missing-organization",
  FailCreate = "fail-create",
  MissingOrganization = "missing-organization",
  EmptyId = "empty-id",
  MalformedId = "malformed-id",
}

export function organizationCreationFixture(
  mock: Transport,
  mode: OrganizationCreationMode,
) {
  const organizations = createClient(OrganizationService, mock);
  const state = {
    createdId: "",
    createCalls: 0,
    createPending: false,
    continuationPending: false,
  };
  let releaseCreate!: () => void;
  const createGate = new Promise<void>((resolve) => {
    releaseCreate = resolve;
  });
  let releaseContinuation!: () => void;
  const continuationGate = new Promise<void>((resolve) => {
    releaseContinuation = resolve;
  });
  let failNextCreate = mode === OrganizationCreationMode.FailCreate;

  const fixture = createRouterTransport((router) => {
    router.service(OrganizationService, {
      async createOrganization(request) {
        state.createCalls++;
        if (failNextCreate) {
          failNextCreate = false;
          throw new ConnectError("Organization creation failed", Code.Internal);
        }
        if (
          mode === OrganizationCreationMode.HoldCreate ||
          mode === OrganizationCreationMode.HoldCreateMissingOrganization
        ) {
          state.createPending = true;
          await createGate;
          state.createPending = false;
        }
        const response = await organizations.createOrganization(request);
        const organization = response.organization!;
        state.createdId = organization.organizationId;
        switch (mode) {
          case OrganizationCreationMode.MissingOrganization:
          case OrganizationCreationMode.HoldCreateMissingOrganization:
            return {};
          case OrganizationCreationMode.EmptyId:
            return { organization: { ...organization, organizationId: "" } };
          case OrganizationCreationMode.MalformedId:
            return {
              organization: { ...organization, organizationId: "invalid-id" },
            };
          default:
            return response;
        }
      },
      async listOrganizations(request, { signal }) {
        if (mode !== OrganizationCreationMode.HoldList || !state.createdId) {
          // Not generating continuations: forward the caller's token unchanged.
          return organizations.listOrganizations(request, { signal });
        }
        if (
          request.pageToken !== "" &&
          request.pageToken !== CREATED_ORGANIZATION_PAGE_TOKEN
        ) {
          throw new ConnectError(
            "Unexpected organization page token",
            Code.InvalidArgument,
          );
        }
        const response = await organizations.listOrganizations(
          { ...request, pageToken: "" },
          { signal },
        );

        if (!request.pageToken) {
          return {
            organizations: response.organizations.filter(
              (organization) => organization.organizationId !== state.createdId,
            ),
            nextPageToken: CREATED_ORGANIZATION_PAGE_TOKEN,
          };
        }
        state.continuationPending = true;
        await continuationGate;
        state.continuationPending = false;
        return {
          organizations: response.organizations.filter(
            (organization) => organization.organizationId === state.createdId,
          ),
        };
      },
    });
  });
  const transport: Transport = {
    ...mock,
    unary(method, ...args) {
      const selected =
        method.name === "CreateOrganization" ||
        method.name === "ListOrganizations"
          ? fixture
          : mock;
      return selected.unary(method, ...args);
    },
  };
  return {
    transport,
    state,
    releaseCreate,
    releaseContinuation,
  };
}
