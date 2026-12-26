// SPDX-License-Identifier: FSL-1.1-ALv2
import { capture } from "./drafts.js";

self.addEventListener("activate", (event) =>
  event.waitUntil(self.clients.claim()),
);
self.addEventListener("fetch", (event) => {
  const request = event.request;
  if (
    request.url !== location.origin + "/share/receive" ||
    request.method !== "POST"
  )
    return;
  event.respondWith(receive(request));
});

async function receive(request) {
  const page = location.origin + "/share/#";
  try {
    if (
      request.mode === "navigate" &&
      /^multipart\/form-data;/i.test(request.headers.get("Content-Type")) &&
      Number(request.headers.get("Content-Length")) <= 33 * 1024 * 1024
    ) {
      // Navigations may omit Content-Length. Limit the body before parsing it.
      let remaining = 33 * 1024 * 1024;
      const limited = request.body.pipeThrough(
        new TransformStream({
          transform(chunk, controller) {
            remaining -= chunk.byteLength;
            if (remaining < 0) throw new Error("Share too large");
            controller.enqueue(chunk);
          },
        }),
      );
      const body = new Response(limited, { headers: request.headers });
      const handle = await capture(await body.formData());
      return Response.redirect(page + handle, 303);
    }
  } catch {
    // A missing permission or malformed share must not fall through to the network.
  }
  return Response.redirect(page + "invalid", 303);
}
