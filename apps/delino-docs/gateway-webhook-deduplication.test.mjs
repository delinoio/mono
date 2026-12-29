// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";

const root = new URL(".", import.meta.url);

const guidance = {
  en: [
    "deduplicate deliveries by the `ID` field in the signed body",
    "the signature does not cover this header",
  ],
  ko: [
    "서명된 본문의 `ID` 필드를 기준으로 전송을 중복 제거",
    "이 헤더는 서명에 포함되지 않습니다",
  ],
  ja: [
    "署名済み本文の `ID` フィールドを使って配信を重複排除",
    "このヘッダーは署名の対象ではありません",
  ],
  "zh-Hans": [
    "已签名请求体中的 `ID` 字段对投递去重",
    "该标头不在签名覆盖范围内",
  ],
  es: [
    "deduplique las entregas por el campo `ID` del cuerpo firmado",
    "la firma no cubre este encabezado",
  ],
  fr: [
    "dédupliquez les livraisons à l’aide du champ `ID` du corps signé",
    "la signature ne couvre pas cet en-tête",
  ],
  de: [
    "Deduplizieren Sie Zustellungen nach erfolgreicher Signaturprüfung anhand des Felds `ID` im signierten Body",
    "ist aber nicht von der Signatur abgedeckt",
  ],
  "pt-BR": [
    "deduplique as entregas pelo campo `ID` do corpo assinado",
    "a assinatura não cobre esse cabeçalho",
  ],
};

test("webhook guides use the signed body ID for deduplication in every language", async () => {
  for (const [lang, phrases] of Object.entries(guidance)) {
    const path = join(
      root.pathname,
      "docs",
      lang,
      "guide/gateway/monitoring.md",
    );
    const content = await readFile(path, "utf8");
    for (const phrase of phrases)
      assert.ok(content.includes(phrase), `${lang}: missing ${phrase}`);
    assert.ok(
      content.includes("X-Delino-Gateway-Event-ID"),
      `${lang}: missing event ID header`,
    );
  }
});

test("operator guidance and Gateway contract do not use the event ID header as the deduplication key", async () => {
  const operations = await readFile(
    join(root.pathname, "../../oss-servers/gateway/OPERATIONS.md"),
    "utf8",
  );
  const contract = await readFile(
    join(root.pathname, "../../docs/servers-delino-gateway-contract.md"),
    "utf8",
  );

  assert.match(operations, /deduplicate by the `ID` field in the signed body/u);
  assert.match(operations, /signature does not cover this header/u);
  assert.match(
    contract,
    /body `ID` is covered by the signature and is the receiver's deduplication key/u,
  );
  assert.match(contract, /it is not covered by the signature/u);
});
