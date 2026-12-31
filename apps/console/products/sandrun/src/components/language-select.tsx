// SPDX-License-Identifier: Apache-2.0
import { LanguageMenu } from "../../../../src/shared/language-menu.tsx";
import { useI18n } from "../i18n.ts";

/** The language menu of the top bars, on signed-in and signed-out pages. */
export function LanguageSelect() {
  return <LanguageMenu i18n={useI18n()} />;
}
