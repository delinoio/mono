// SPDX-License-Identifier: Apache-2.0
import {
  OrganizationRole,
  Product,
  ProductRole,
  type OrganizationMember,
  type Organization,
} from "@delino/accounts-protos/v1/organization_pb";

export const products = [
  { product: Product.OWNSAND, path: "ownsand", name: "OwnSand" },
  { product: Product.SANDRUN, path: "sandrun", name: "SandRun" },
  { product: Product.SANDCREW, path: "sandcrew", name: "SandCrew" },
  { product: Product.SANDFLOW, path: "sandflow", name: "SandFlow" },
  { product: Product.GATEWAY, path: "gateway", name: "Gateway Cloud" },
] as const;

export function access(member: OrganizationMember, product: Product) {
  if (member.role === OrganizationRole.OWNER) return ProductRole.ADMIN;
  return (
    member.grants.find((grant) => grant.product === product)?.role ??
    ProductRole.UNSPECIFIED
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
  if (
    !entry ||
    !org?.membership ||
    !access(org.membership, entry.product) ||
    resource.some((segment) => !/^[a-z0-9_-]+$/i.test(segment))
  )
    return;
  return (
    "/" + [org.slug, entry.path, ...resource].map(encodeURIComponent).join("/")
  );
}
