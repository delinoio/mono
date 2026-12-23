// SPDX-License-Identifier: Apache-2.0
import { readFile, stat } from "node:fs/promises";
import { extname, join, resolve, sep } from "node:path";

/** One answer of the emulated static host. */
export interface PagesAnswer {
  /** HTTP status of the answer: 200 for an asset or page, 404 for a fallback. */
  status: number;
  /** Absolute path of the file that the host serves. */
  file: string;
  contentType: string;
}

const contentTypes: Record<string, string> = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".txt": "text/plain; charset=utf-8",
  ".md": "text/markdown; charset=utf-8",
  ".xml": "application/xml; charset=utf-8",
};

async function isFile(path: string) {
  return (await stat(path).catch(() => undefined))?.isFile() === true;
}

function answer(status: number, file: string): PagesAnswer {
  return {
    status,
    file,
    contentType: contentTypes[extname(file)] ?? "application/octet-stream",
  };
}

/**
 * Emulates how Cloudflare Pages answers a request for a directory of built
 * static files, offline. A path that names a file, a `.html` file or a
 * directory `index.html` is served with status 200. Any other path gets the
 * closest `404.html` with status 404: Pages looks in the directory of the
 * missing path first and then in each parent directory up to the root, and the
 * browser URL stays the missing one. Returns `undefined` when no `404.html`
 * exists on that path, where Pages would show its own default page.
 *
 * Scope: only the routing the 404 pages need. Redirects and `_headers` are not
 * emulated.
 */
export async function resolvePagesRequest(
  outDir: string,
  urlPath: string,
): Promise<PagesAnswer | undefined> {
  const root = resolve(outDir);
  const segments = decodeURIComponent(urlPath.split(/[?#]/, 1)[0])
    .split("/")
    .filter(Boolean);
  if (segments.some((segment) => segment === ".." || segment === ".")) {
    return undefined;
  }
  const requested = join(root, ...segments);
  if (requested !== root && !requested.startsWith(root + sep)) {
    return undefined;
  }
  const trailingSlash = urlPath.split(/[?#]/, 1)[0].endsWith("/");
  const candidates = trailingSlash
    ? [join(requested, "index.html")]
    : [requested, `${requested}.html`, join(requested, "index.html")];
  for (const candidate of candidates) {
    if (candidate !== root && (await isFile(candidate))) {
      return answer(200, candidate);
    }
  }
  // The directory of a directory URL is the requested directory itself, and
  // the directory of a file URL is its parent.
  const deepest = trailingSlash ? segments.length : segments.length - 1;
  for (let depth = deepest; depth >= 0; depth -= 1) {
    const notFound = join(root, ...segments.slice(0, depth), "404.html");
    if (await isFile(notFound)) {
      return answer(404, notFound);
    }
  }
  return undefined;
}

/** Reads the body of an answer. */
export async function readPagesAnswer(found: PagesAnswer) {
  return readFile(found.file);
}
