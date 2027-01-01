// SPDX-License-Identifier: Apache-2.0
import { randomBytes, X509Certificate, createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { chmodSync, readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { resolve } from "node:path";

export const root = resolve(import.meta.dirname, "../../..");
export const products = [
  "ownsand",
  "sandrun",
  "sandcrew",
  "sandflow",
  "gateway",
];
const services = ["accounts", ...products];
const apps = ["console", "accounts"];
const key = () => randomBytes(32).toString("base64");

export function usageServiceClients(machines) {
  return ["ownsand", "sandrun", "sandflow", "gateway"]
    .map((name) => machines[name].id + "=" + name)
    .join(",");
}

export function configure(dir, port) {
  const origin = (name) => `https://${name}.qa.test:${port}`;
  const api = (name) => origin(name + "-api");
  const issuer = origin("identity");
  const machines = Object.fromEntries(
    services.map((name) => [
      name,
      {
        id: "qa" + name,
        secret: randomBytes(24).toString("hex"),
      },
    ]),
  );
  const databasePassword = randomBytes(24).toString("hex");
  const database = (name) =>
    `postgres://postgres:${databasePassword}@db:5432/${name}?sslmode=disable`;
  const routes = {
    identity: "reverse_proxy logto:3001",
    ...Object.fromEntries(
      apps.map((name) => [
        name,
        `root * /site/${name}
    try_files {path} /index.html
    file_server`,
      ]),
    ),
    ...Object.fromEntries(
      services.map((name) => [name + "-api", `reverse_proxy ${name}:8080`]),
    ),
  };
  const compose = {
    networks: { default: { internal: true }, ingress: {} },
    services: {
      db: {
        image:
          "postgres:17.11-alpine@sha256:e5d2edd28b1f8d40a0a6c0c9cdc545b19b56a0d5d88f94bc11a97d970d4700d0",
        environment: {
          POSTGRES_PASSWORD: databasePassword,
          POSTGRES_DB: "logto",
        },
        healthcheck: {
          test: ["CMD", "pg_isready", "-h", "127.0.0.1", "-U", "postgres"],
          interval: "1s",
          retries: 30,
        },
      },
      logto: {
        image:
          "svhd/logto:1.47.0@sha256:178f43826ac7fca253e1bb730ad6b18a969bec17894fd462ad655f8de4cd8bbf",
        environment: {
          DB_URL: database("logto"),
          ENDPOINT: issuer,
          ADMIN_ENDPOINT: origin("admin"),
          TRUST_PROXY_HEADER: "1",
        },
        entrypoint: ["npm", "start"],
      },
      proxy: {
        image:
          "caddy:2-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0",
        ports: [`127.0.0.1:${port}:${port}`],
        networks: {
          default: {
            aliases: Object.keys(routes).map((name) => name + ".qa.test"),
          },
          ingress: {},
        },
        volumes: [
          "./Caddyfile:/etc/caddy/Caddyfile:ro",
          "./tls:/tls:ro",
          "./site:/site:ro",
        ],
      },
    },
  };
  const token = issuer + "/oidc/token";
  const settings = {
    accounts: {
      LOGTO_MANAGEMENT_ENDPOINT: issuer,
      LOGTO_MANAGEMENT_RESOURCE: "https://default.logto.app/api",
      PRODUCT_ACCESS_CLIENTS: products
        .map((name) => machines[name].id + "=" + name)
        .join(","),
      USAGE_SERVICE_CLIENTS: usageServiceClients(machines),
      RESEND_API_KEY: "fixture",
      EMAIL_FROM: "billing@example.test",
      PADDLE_ENVIRONMENT: "sandbox",
      PADDLE_API_KEY: "fixture",
      PADDLE_WEBHOOK_SECRET: "pdl_ntfset_" + key(),
      PADDLE_SUBSCRIPTION_PRICE_ID: "pri_01h00000000000000000000000",
      PADDLE_TOP_UP_PRODUCT_ID: "pro_01h00000000000000000000000",
    },
    ownsand: {
      ACCOUNTS_API_ORIGIN: api("accounts"),
      SANDRUN_CLIENT_ID: machines.sandrun.id,
      ACCOUNTS_M2M_CLIENT_ID: machines.ownsand.id,
      ACCOUNTS_M2M_CLIENT_SECRET: machines.ownsand.secret,
      ALLOW_DIRECT_CLIENT_ADDRESS: "true",
    },
    sandrun: {
      SANDRUN_SECRET_KEYS: "qa:" + key(),
      ALLOW_DIRECT_CLIENT_ADDRESS: "true",
      OWNSAND_API_ORIGIN: api("ownsand"),
      SANDCREW_CLIENT_ID: machines.sandcrew.id,
    },
    sandcrew: {
      SANDCREW_SECRET_KEYS: "qa:" + key(),
      SANDRUN_API_ORIGIN: api("sandrun"),
      SANDRUN_M2M_CLIENT_ID: machines.sandcrew.id,
      SANDRUN_M2M_CLIENT_SECRET: machines.sandcrew.secret,
      R2_BUCKET: "fixture",
      R2_ENDPOINT: origin("storage"),
      R2_ACCESS_KEY_ID: "fixture",
      R2_SECRET_ACCESS_KEY: "fixture",
    },
    sandflow: {
      SANDRUN_API_URL: api("sandrun"),
      SANDCREW_API_URL: api("sandcrew"),
    },
    gateway: { MASTER_KEY: key() },
  };
  for (const name of services) {
    compose.services[name] = {
      image:
        "alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2",
      user: "65534:65534",
      volumes: [`./bin/${name}-api:/api:ro`, "./tls/cert.pem:/ca.pem:ro"],
      entrypoint: name === "sandflow" ? ["/api", "-api-only"] : ["/api"],
      environment: {
        ADDR: ":8080",
        DATABASE_URL: database(name),
        SSL_CERT_FILE: "/ca.pem",
        CORS_ORIGINS: apps.map(origin).join(","),
        LOGTO_ISSUER: issuer + "/oidc",
        LOGTO_TOKEN_ENDPOINT: token,
        LOGTO_M2M_CLIENT_ID: machines[name].id,
        LOGTO_M2M_CLIENT_SECRET: machines[name].secret,
        ...(name === "accounts" ? {} : { ACCOUNTS_API_URL: api("accounts") }),
        ...settings[name],
      },
    };
  }
  for (const path of ["site", "tls", "bin"]) mkdirSync(resolve(dir, path));
  writeFileSync(resolve(dir, "compose.json"), JSON.stringify(compose));
  writeFileSync(
    resolve(dir, "Caddyfile"),
    `{
    admin off
    auto_https off
  }
  ` +
      Object.entries(routes)
        .map(
          ([name, route]) => `${origin(name)} {
    tls /tls/cert.pem /tls/key.pem
    ${route}
  }`,
        )
        .join("\n"),
  );
  execFileSync(
    "openssl",
    [
      "req",
      "-x509",
      "-newkey",
      "ec",
      "-pkeyopt",
      "ec_paramgen_curve:prime256v1",
      "-pkeyopt",
      "ec_param_enc:named_curve",
      "-nodes",
      "-days",
      "2",
      "-subj",
      "/CN=*.qa.test",
      "-addext",
      "subjectAltName=DNS:*.qa.test",
      "-keyout",
      "tls/key.pem",
      "-out",
      "tls/cert.pem",
    ],
    { cwd: dir },
  );
  // The containers run as uid 65534 and read the certificate through a bind
  // mount, which keeps the host inode mode. Set modes explicitly so that a
  // restrictive caller umask does not hide the public certificate, while the
  // private key stays readable only by its owner.
  chmodSync(resolve(dir, "tls/cert.pem"), 0o644);
  chmodSync(resolve(dir, "tls/key.pem"), 0o600);
  const cert = new X509Certificate(readFileSync(resolve(dir, "tls/cert.pem")));
  const pin = createHash("sha256")
    .update(cert.publicKey.export({ type: "spki", format: "der" }))
    .digest("base64");
  const env = {
    PUBLIC_API_ORIGIN: api("accounts"),
    PUBLIC_LOGTO_ENDPOINT: issuer,
    ...Object.fromEntries(
      products.map((name) => [
        "PUBLIC_" + name.toUpperCase() + "_API_ORIGIN",
        api(name),
      ]),
    ),
  };
  return {
    machines,
    services,
    env,
    pin,
    port,
    console: origin("console"),
    accounts: origin("accounts"),
  };
}
