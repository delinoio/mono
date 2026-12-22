// SPDX-License-Identifier: Apache-2.0

/**
 * Lists a fixed fixture page by page until the next page token is empty.
 *
 * `expectedPages` bounds the walk. The fake answers in process, so a repeated
 * or cycling token would otherwise keep the loop running and collecting rows,
 * and the test would not reach its assertions.
 */
export async function walkPages<Page extends { nextPageToken: string }>(
  expectedPages: number,
  list: (pageToken: string) => Promise<Page>,
  visit: (page: Page) => void,
): Promise<void> {
  let pageToken = "";
  for (let count = 0; count < expectedPages; count++) {
    const page = await list(pageToken);
    visit(page);
    pageToken = page.nextPageToken;
    if (pageToken === "") return;
  }
  throw new Error(
    `unexpected next page token after ${expectedPages} pages: ${JSON.stringify(pageToken)}`,
  );
}
