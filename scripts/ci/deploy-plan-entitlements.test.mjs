// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { DeployPlanError, check } from "./deploy-plan.mjs";
import {
  status,
  validEntitlements,
  releaseFixture,
} from "./deploy-plan-fixtures.mjs";

test("check validates the content of the entitlements plist", async (t) => {
  const key = "<key>com.apple.security.virtualization</key>";
  const date = "2020-01-01T00:00:00Z";
  const wrap = (body) =>
    `<?xml version="1.0"?>\n<plist version="1.0">${body}</plist>\n`;
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const prefix = "tool: cmds/delino/entitlements.plist ";
  for (const { name, content, message } of [
    { name: "valid", content: validEntitlements },
    {
      name: "valid with other keys",
      content: wrap(
        `<dict><key>a</key><dict><key>b</key><true/></dict>${key}<true/><key>c</key><array><string>x</string></array></dict>`,
      ),
    },
    {
      name: "false",
      content: wrap(`<dict>${key}<false/></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <false/>`,
    },
    {
      name: "missing key",
      content: wrap("<dict><key>other</key><true/></dict>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "empty dict",
      content: wrap("<dict/>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "string",
      content: wrap(`<dict>${key}<string>true</string></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <string>`,
    },
    {
      name: "number",
      content: wrap(`<dict>${key}<integer>1</integer></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <integer>`,
    },
    {
      name: "nested dict",
      content: wrap(`<dict>${key}<dict><key>x</key><true/></dict></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <dict>`,
    },
    {
      name: "nested key only",
      content: wrap(`<dict><key>n</key><dict>${key}<true/></dict></dict>`),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "array top level",
      content: wrap("<array><true/></array>"),
      message: `${prefix}must have a <dict> at the top level, not <array>`,
    },
    {
      name: "malformed unclosed",
      content: wrap(`<dict>${key}<true/>`),
      message: `${prefix}is not a well-formed XML property list (expected </dict>)`,
    },
    {
      name: "malformed value",
      content: wrap(`<dict>${key}</dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </dict>)`,
    },
    {
      name: "not xml",
      content: "not a plist\n",
      message: `${prefix}is not a well-formed XML property list (expected a <plist> root element)`,
    },
    {
      name: "empty file",
      content: "",
      message: `${prefix}is not a well-formed XML property list (expected a <plist> root element)`,
    },
    {
      name: "valid single-quoted attribute and scalar forms",
      content: `<?xml version="1.0" encoding="UTF-8"?>\n<plist version='1.0'><dict>${key}<true/><key>n</key><integer>+4</integer><key>r</key><real>-1.5e3</real><key>d</key><date>2026-12-07T10:20:30Z</date><key>b</key><data>\n  AAEC\n  Aw==\n</data><key>e</key><data/><key>s</key><string/></dict></plist>\n`,
    },
    ...["0001-01-01", "0099-12-31", "0100-01-01"].map((day) => ({
      name: `valid date ${day}`,
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>${day}T00:00:00Z</date></dict>`,
      ),
    })),
    {
      name: "valid whitespace in scalar values",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>${date} \n</date><key>n</key><integer> 5 </integer><key>r</key><real> 1.5 </real><key>b</key><data> Q Q== </data></dict>`,
      ),
    },
    ...[
      { name: "space", xml: " ", decoded: " " },
      { name: "newline", xml: "\n", decoded: "\n" },
      { name: "space character reference", xml: "&#32;", decoded: " " },
    ].map(({ name, xml, decoded }) => ({
      name: `invalid date with leading ${name}`,
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>${xml}${date}</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value ${JSON.stringify(decoded + date)})`,
    })),
    {
      name: "unquoted attribute",
      content: `<plist version=1.0><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <plist version=1.0>)`,
    },
    {
      name: "attribute without value",
      content: `<plist version><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <plist version>)`,
    },
    {
      name: "repeated attribute",
      content: `<plist version="1.0" version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <plist version="1.0" version="1.0">)`,
    },
    {
      name: "attribute on a closing tag",
      content: `<plist version="1.0"><dict>${key}<true/></dict foo="1"></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag </dict foo="1">)`,
    },
    {
      name: "junk after the tag name",
      content: `<plist version="1.0"><dict>${key}<true$x/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <true$x/>)`,
    },
    {
      name: "invalid integer with the entitlement set",
      content: wrap(
        `<dict>${key}<true/><key>n</key><integer>four</integer></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <integer> value "four")`,
    },
    {
      name: "empty integer",
      content: wrap(`<dict>${key}<true/><key>n</key><integer/></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid <integer> value "")`,
    },
    {
      name: "invalid real",
      content: wrap(`<dict>${key}<true/><key>r</key><real>1.2.3</real></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid <real> value "1.2.3")`,
    },
    {
      name: "invalid date",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>2026-02-30T00:00:00Z</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value "2026-02-30T00:00:00Z")`,
    },
    {
      name: "invalid date in year 0000",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>0000-01-01T00:00:00Z</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value "0000-01-01T00:00:00Z")`,
    },
    {
      name: "invalid date in a non-leap year before 0100",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>0099-02-29T00:00:00Z</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value "0099-02-29T00:00:00Z")`,
    },
    {
      name: "invalid data",
      content: wrap(`<dict>${key}<true/><key>b</key><data>AAE</data></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid <data> value "AAE")`,
    },
    {
      name: "valid escaped text, entities and character references",
      content: wrap(
        `<dict>${key}<true/><key>a &amp; b &lt;&gt;&quot;&apos;</key><string>A &amp; B &#65;&#x42;&#x1F600;&#9;</string></dict>`,
      ),
    },
    {
      name: "escaped text without the entitlement",
      content: wrap("<dict><key>other</key><string>A &amp; B</string></dict>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "valid CDATA string with an ampersand",
      content: wrap(
        `<dict>${key}<true/><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
    },
    {
      name: "valid CDATA with markup and an undeclared entity as literal text",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string><![CDATA[<b>&author; &#0; & ]]]></string></dict>`,
      ),
    },
    {
      name: "valid CDATA mixed with escaped text and a comment",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>A &amp; <![CDATA[B & C]]><!-- c --> &#65;<![CDATA[]]></string></dict>`,
      ),
    },
    {
      name: "valid CDATA in a key and a scalar",
      content: wrap(
        `<dict><key><![CDATA[com.apple.security.virtualization]]></key><true/><key><![CDATA[a & b]]></key><integer><![CDATA[42]]></integer></dict>`,
      ),
    },
    {
      name: "CDATA string without the entitlement",
      content: wrap(
        "<dict><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>",
      ),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "CDATA string with the entitlement set to false",
      content: wrap(
        `<dict>${key}<false/><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <false/>`,
    },
    {
      name: "CDATA string with the entitlement set to a string",
      content: wrap(
        `<dict>${key}<string>true</string><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <string>`,
    },
    {
      name: "CDATA string with the entitlement nested",
      content: wrap(
        `<dict><key>nested</key><dict>${key}<true/></dict><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "unterminated CDATA section",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string><![CDATA[VM & guest</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (unterminated CDATA section)`,
    },
    {
      name: "CDATA section closed by a partial terminator",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string><![CDATA[x]]</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (unterminated CDATA section)`,
    },
    {
      name: "invalid scalar value in CDATA",
      content: wrap(
        `<dict>${key}<true/><key>n</key><integer><![CDATA[four]]></integer></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <integer> value "four")`,
    },
    {
      name: "entity reference split by CDATA",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&am<![CDATA[p;]]></string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "entity reference split by a comment",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&am<!-- c -->p;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "CDATA between dictionary entries",
      content: wrap(`<dict>${key}<true/><![CDATA[ ]]></dict>`),
      message: `${prefix}is not a well-formed XML property list (expected <key> in <dict>)`,
    },
    {
      name: "CDATA outside the root element",
      content: `<?xml version="1.0"?>\n<![CDATA[ ]]><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (expected a <plist> root element)`,
    },
    {
      name: "bare ampersand in a string",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>A & B</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "bare ampersand in a key",
      content: wrap(
        `<dict>${key}<true/><key>a & b</key><string>x</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "ampersand without a terminating semicolon",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&amp B</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "undeclared entity",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&author;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (undeclared entity &author;)`,
    },
    {
      name: "entity name that is a property of Object",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&constructor;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (undeclared entity &constructor;)`,
    },
    {
      name: "predefined entity in the wrong case",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&AMP;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (undeclared entity &AMP;)`,
    },
    {
      name: "character reference to NUL",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#0;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#0; is not an XML character)`,
    },
    {
      name: "hexadecimal character reference to a control character",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#x1F;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#x1F; is not an XML character)`,
    },
    {
      name: "character reference to a surrogate",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#xD800;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#xD800; is not an XML character)`,
    },
    {
      name: "character reference past the last code point",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#x110000;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#x110000; is not an XML character)`,
    },
    {
      name: "valid comments with single hyphens",
      content: wrap(
        `<dict><!-- line with a single - hyphen --><!----><!--- leading hyphen --><!-->-->${key}<true/></dict>`,
      ),
    },
    {
      name: "comment with a double hyphen",
      content: wrap(`<dict><!-- invalid -- interior -->${key}<true/></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid comment: "--" is not allowed in a comment)`,
    },
    {
      name: "comment ending in a hyphen",
      content: wrap(`<dict><!-- invalid --->${key}<true/></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid comment: "--" is not allowed in a comment)`,
    },
    {
      name: "valid comment without the entitlement",
      content: wrap("<dict><!-- line with a single - hyphen --></dict>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "full XML declaration and another processing instruction",
      content: `\uFEFF<?xml version = '1.0' encoding="UTF-8" standalone="no" ?>\n<?xml-stylesheet href="a"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "XML declaration with an unquoted version",
      content: `<?xml version=1.0?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with mismatched quotes",
      content: `<?xml version="1.0'?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration without a version",
      content: `<?xml encoding="UTF-8"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with misordered attributes",
      content: `<?xml version="1.0" standalone="yes" encoding="UTF-8"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with an invalid standalone value",
      content: `<?xml version="1.0" standalone="true"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with an uppercase target",
      content: `<?XML version="1.0"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration after whitespace",
      content: ` <?xml version="1.0"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "repeated XML declaration",
      content: `<?xml version="1.0"?><?xml version="1.0"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "self-closing empty key",
      content: wrap(`<dict><key/><string>value</string>${key}<true/></dict>`),
    },
    {
      name: "expanded empty key",
      content: wrap(
        `<dict><key></key><string>value</string>${key}<true/></dict>`,
      ),
    },
    {
      name: "self-closing empty key without a value",
      content: wrap(`<dict>${key}<true/><key/></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </dict>)`,
    },
    {
      name: "self-closing empty key without the entitlement",
      content: wrap(`<dict><key/><true/></dict>`),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "self-closing empty key with the entitlement set to false",
      content: wrap(`<dict><key/><true/>${key}<false/></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <false/>`,
    },
    {
      name: "no doctype",
      content: `<?xml version="1.0"?>\n<plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "doctype with a name only",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "doctype with a system identifier that contains >",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist SYSTEM "a>b"><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "unrecognized markup declaration",
      content: `<?xml version="1.0"?>\n<!unknown><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unrecognized markup declaration)`,
    },
    {
      name: "lowercase doctype",
      content: `<?xml version="1.0"?>\n<!doctype plist><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unrecognized markup declaration)`,
    },
    {
      name: "element declaration",
      content: `<?xml version="1.0"?>\n<!ELEMENT plist ANY><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unrecognized markup declaration)`,
    },
    {
      name: "doctype without a name",
      content: `<?xml version="1.0"?>\n<!DOCTYPE><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unsupported or unterminated doctype)`,
    },
    {
      name: "doctype with an unquoted identifier",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist SYSTEM plist.dtd><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unsupported or unterminated doctype)`,
    },
    {
      name: "doctype with an internal subset",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist [ ]><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unsupported or unterminated doctype)`,
    },
    {
      name: "repeated doctype",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist><!DOCTYPE plist><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (repeated or misplaced doctype)`,
    },
    {
      name: "doctype after the root element",
      content: `<?xml version="1.0"?>\n<plist version="1.0"><dict>${key}<true/></dict></plist><!DOCTYPE plist>\n`,
      message: `${prefix}is not a well-formed XML property list (repeated or misplaced doctype)`,
    },
    {
      name: "doctype without the entitlement",
      content: `<!DOCTYPE plist><plist version="1.0"><dict/></plist>`,
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "expanded boolean elements",
      content: wrap(
        `<dict>${key}<true></true><key>f</key><false></false></dict>`,
      ),
    },
    {
      name: "stray closing true tags",
      content: wrap(`<dict>${key}</true></true></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </true>)`,
    },
    {
      name: "stray closing false tags",
      content: wrap(`<dict>${key}</false></false></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </false>)`,
    },
    {
      name: "stray closing true tags after the entitlement",
      content: wrap(`<dict>${key}<true/><key>a</key></true></true></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </true>)`,
    },
    {
      name: "stray closing true tags in an array",
      content: wrap(
        `<dict>${key}<true/><key>a</key><array></true></true></array></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (unexpected </true>)`,
    },
    {
      name: "stray closing string tags",
      content: wrap(`<dict>${key}</string></string></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </string>)`,
    },
    {
      name: "literal ]]> in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a]]>b</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list ("]]>" is not allowed in text; write ]]&gt;)`,
    },
    {
      name: "literal ]]> in a key",
      content: wrap(`<dict>${key}<true/><key>a]]>b</key><true/></dict>`),
      message: `${prefix}is not a well-formed XML property list ("]]>" is not allowed in text; write ]]&gt;)`,
    },
    {
      name: "literal ]]> after a CDATA section",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string><![CDATA[a]]>]]></string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list ("]]>" is not allowed in text; write ]]&gt;)`,
    },
    {
      name: "escaped ]]> in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a]]&gt;b</string></dict>`,
      ),
    },
    {
      name: "text that only resembles ]]>",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>]] > ]]<!---->> ]]<![CDATA[>]]></string></dict>`,
      ),
    },
    {
      name: "]]> in a comment",
      content: wrap(
        `<dict>${key}<true/><!-- ]]> --><key>note</key><string>x</string></dict>`,
      ),
    },
    {
      name: "literal U+0000 in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\u0000b</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+0000 is not an XML character)`,
    },
    {
      name: "literal U+0001 in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\u0001b</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal U+000C in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\fb</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+000C is not an XML character)`,
    },
    {
      name: "literal U+FFFE in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\uFFFEb</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+FFFE is not an XML character)`,
    },
    {
      name: "literal U+0001 in a key",
      content: wrap(`<dict>${key}<true/><key>a\u0001b</key><true/></dict>`),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal U+0001 in a comment",
      content: wrap(`<dict>${key}<true/><!--\u0001--></dict>`),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal U+0001 in a CDATA section",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string><![CDATA[\u0001]]></string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal tab, line breaks and U+007F in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\tb\nc\rd\u007Fe</string></dict>`,
      ),
    },
    {
      name: "literal character outside the basic plane",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>\u{1F600}</string></dict>`,
      ),
    },
    {
      name: "binary",
      content: "bplist00\u0000",
      message: `${prefix}a binary property list is not supported; use an XML property list`,
    },
  ]) {
    await t.test(name, (t) => {
      const dir = releaseFixture(t);
      writeFileSync(join(dir, "LICENSE"), "license\n");
      writeFileSync(join(dir, "cmds/delino/entitlements.plist"), content);
      const run = spawnSync(process.execPath, [cli, "--check", dir], {
        encoding: "utf8",
      });
      if (message) {
        assert.throws(
          () => check(dir),
          (error) => {
            assert.ok(error instanceof DeployPlanError);
            assert.equal(error.message, message);
            return true;
          },
        );
        assert.equal(run.status, 2, run.stderr);
        assert.equal(JSON.parse(run.stderr.trim()).message, message);
      } else {
        check(dir);
        assert.equal(run.status, 0, run.stderr);
      }
    });
  }
});
