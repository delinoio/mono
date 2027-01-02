// SPDX-License-Identifier: Apache-2.0
import {
  OrganizationRole,
  Product,
  ProductRole,
  type Organization,
  type OrganizationMember,
} from "@delino/accounts-protos/v1/organization_pb";
import type { MessageKey } from "./i18n.ts";

export interface ProductEntry {
  readonly product: Product;
  readonly path: "ownsand" | "sandrun" | "sandcrew" | "sandflow" | "gateway";
  readonly name: string;
  readonly descriptionKey: MessageKey;
}

export const products = [
  {
    product: Product.OWNSAND,
    path: "ownsand",
    name: "OwnSand",
    descriptionKey: "product.ownsand.description",
  },
  {
    product: Product.SANDRUN,
    path: "sandrun",
    name: "SandRun",
    descriptionKey: "product.sandrun.description",
  },
  {
    product: Product.SANDCREW,
    path: "sandcrew",
    name: "SandCrew",
    descriptionKey: "product.sandcrew.description",
  },
  {
    product: Product.SANDFLOW,
    path: "sandflow",
    name: "SandFlow",
    descriptionKey: "product.sandflow.description",
  },
  {
    product: Product.GATEWAY,
    path: "gateway",
    name: "Gateway Cloud",
    descriptionKey: "product.gateway.description",
  },
] as const satisfies readonly ProductEntry[];

export type ProductPath = (typeof products)[number]["path"];

export function access(member: OrganizationMember, product: Product) {
  if (member.role === OrganizationRole.OWNER) return ProductRole.ADMIN;
  return (
    member.grants.find((grant) => grant.product === product)?.role ??
    ProductRole.UNSPECIFIED
  );
}

const UUID_TEXT =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// A team can choose a UUID as its slug. Keep bare UUIDs unambiguous for
// links from clients that know only the organization ID.
export function organizationPath(slug: string) {
  return (
    "/orgs/" + (UUID_TEXT.test(slug) ? "~" : "") + encodeURIComponent(slug)
  );
}

// Organization IDs are UUIDs, which the API accepts in either letter case
// (`go/uuidv7`) and returns in lowercase. A link can carry the other case, so
// compare two UUID texts without regard to case and anything else exactly.
export function sameOrganizationId(a: string, b: string) {
  if (a === b) return true;
  return (
    UUID_TEXT.test(a) &&
    UUID_TEXT.test(b) &&
    a.toLowerCase() === b.toLowerCase()
  );
}

export function callbackTarget() {
  const path = sessionStorage.getItem("console.return");
  sessionStorage.removeItem("console.return");
  if (!path || !/^\/(?!\/)[^\\?#\s]*$/.test(path)) return "/";
  const url = new URL(path, window.location.origin);
  return url.pathname === path && path !== "/callback" ? path : "/";
}

/** Resolve links from clients that know only an immutable organization ID. */
export function productTarget(org: Organization | undefined, parts: string[]) {
  const [path, ...resource] = parts;
  const entry = products.find((item) => item.path === path);
  if (!entry || !org?.membership || !access(org.membership, entry.product))
    return;
  const decoded: string[] = [];
  for (const segment of resource) {
    let value: string;
    try {
      value = decodeURIComponent(segment);
    } catch {
      return;
    }
    // Percent-encoded path separators and dot segments decode before this
    // check, so they cannot escape the resource or select another route.
    if (!/^[a-z0-9_-]+$/i.test(value)) return;
    decoded.push(value);
  }
  return (
    organizationPath(org.slug) +
    "/" +
    [entry.path, ...decoded].map(encodeURIComponent).join("/")
  );
}
