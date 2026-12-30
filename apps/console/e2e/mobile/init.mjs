// SPDX-License-Identifier: Apache-2.0
localStorage.clear();
localStorage.setItem(
  "delino.language.selection",
  JSON.stringify({ lang: "en", generation: 1 }),
);
location.hash = "";
