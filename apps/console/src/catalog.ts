// SPDX-License-Identifier: Apache-2.0
import {
  OrganizationRole,
  Product,
  ProductRole,
  type OrganizationMember,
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
