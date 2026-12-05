// SPDX-License-Identifier: Apache-2.0
//
// Local HTTPS server that stands in for GitHub's OIDC endpoint and Infisical
// when a fixture runs the real curl. It serves the fixture responses by URL
// path and records the body of the login request.
//
// Usage: node fixture-infisical-loopback.mjs <key> <cert> <stub-dir>
// It prints `listening <port>` on standard output once it accepts requests.
import { readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:https";
import { join } from "node:path";

const [keyFile, certFile, stubDir] = process.argv.slice(2);

function nameOf(path) {
  if (path.startsWith("/token")) return "oidc";
  if (path === "/api/v1/auth/oidc-auth/login") return "login";
  if (path.startsWith("/api/v4/secrets")) return "secrets";
  return undefined;
}

const server = createServer(
  { key: readFileSync(keyFile), cert: readFileSync(certFile) },
  (request, response) => {
    const name = nameOf(request.url ?? "");
    const chunks = [];
    request.on("data", (chunk) => chunks.push(chunk));
    request.on("end", () => {
      if (name === undefined) {
        response.writeHead(404).end();
        return;
      }
      if (name === "login") {
        writeFileSync(
          join(stubDir, "login-request.json"),
          Buffer.concat(chunks),
        );
      }
      const status = Number(
        readFileSync(join(stubDir, "responses", `${name}.status`), "utf8"),
      );
      response.writeHead(status, { "Content-Type": "application/json" });
      response.end(readFileSync(join(stubDir, "responses", `${name}.body`)));
    });
  },
);
server.listen(0, "127.0.0.1", () => {
  console.log(`listening ${server.address().port}`);
});
