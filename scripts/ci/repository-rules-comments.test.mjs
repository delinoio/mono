// SPDX-License-Identifier: Apache-2.0
// Which lines `non-english-comment` reports: comments on their own line or
// after code, and never the content of a literal.
import assert from "node:assert/strict";
import test from "node:test";
import { checkNonEnglishComments } from "./repository-rules.mjs";

// The reported line numbers of one file with the given lines.
function reported(path, ...lines) {
  const text = lines.join("\n");
  return checkNonEnglishComments({ files: [path], read: () => text }).map(
    (problem) => Number(problem.path.slice(path.length + 1)),
  );
}

test("a comment after code is reported like a comment on its own line", () => {
  assert.deepEqual(
    reported(
      "a.mjs",
      "const value = 1; // 설명",
      "// ガイド",
      "const other = 2; /* 說明 */ const next = 3;",
      "call(value); // English",
      "/* opens",
      "   continues without a star: 설명",
      "*/ const last = 4;",
    ),
    [1, 2, 3, 6],
  );
  for (const [path, line] of [
    ["a.go", "value := 1 // 설명"],
    ["a.rs", "let value = 1; // 설명"],
    ["a.proto", "int32 value = 1; // 설명"],
    ["a.css", "a { color: red; } /* 설명 */"],
    ["a.sh", "echo ok # 설명"],
    ["a.h", "#define SIZE 1 // 설명"],
    ["a.m", 'NSString *value = @"ok"; // 설명'],
    ["a.tsx", "const view = <p>text</p>; // 설명"],
  ]) {
    assert.deepEqual(reported(path, line), [1], path);
  }
});

test("a code span in a comment may hold localized text", () => {
  assert.deepEqual(
    reported(
      "a.ts",
      "const value = 1; // keeps `설명` here",
      "// keeps `설명` here",
      "// keeps 설명 here",
    ),
    [3],
  );
});

test("literals may be localized, with comment markers inside them", () => {
  assert.deepEqual(
    reported(
      "a.ts",
      'const a = "https://예시 # 설명"; // English',
      "const b = '/* 설명 */';",
      "const c = `",
      "# 日本語",
      "// 설명 ${value /* English */} // 설명",
      "`;",
      "const d = /[\"'`]\\/\\/ 설명/.test(a);",
      'const e = a.length / 2; const f = "// 설명";',
      "const g = a! / 2; // 설명",
      "const h = `${`// 설명`}`; // 설명",
    ),
    [9, 10],
  );
  assert.deepEqual(
    reported(
      "a.go",
      "var a = `",
      "// 설명",
      "`",
      'var b, c = \'"\', "// 설명"',
      "func set(p *string) {",
      '\t*p = "한국어"',
      "}",
    ),
    [],
  );
  assert.deepEqual(
    reported(
      "a.rs",
      '#[error("한국어")]',
      "fn f<'a>(x: &'a str) -> char { let q = '\"'; g(\"// 설명\"); q }",
      'const R: &str = r#"',
      '" // 설명',
      '"#;',
      "/* outer /* inner */ 설명 */",
    ),
    [6],
  );
  assert.deepEqual(
    reported(
      "a.css",
      "#한국어 { color: red; }",
      'a::after { content: "/* 설명 */"; }',
      "b { background: url(https://예시); }",
    ),
    [],
  );
  assert.deepEqual(
    reported(
      "a.m",
      '#define GREETING "// 설명"',
      "#pragma mark 설명",
      'NSString *url = @"https://예시"; char quote = \'"\';',
    ),
    [],
  );
  assert.deepEqual(
    reported("a.proto", 'option a = "// 설명";', "// 설명"),
    [2],
  );
});

test("a regular expression can follow the head of a statement", () => {
  assert.deepEqual(
    reported(
      "a.ts",
      'if (ready) /[//설명]/.test("x");',
      "while (next(a)) /[//설명]/.test(b);",
      "for (const a of b) /[//설명]/.test(a);",
      "for await (const a of b) /[//설명]/.test(a);",
      "if (a) b(); else /[//설명]/.test(c);",
      "const half = total(a) / 2; // 설명",
      "const rate = api.if(a) / 2; // 설명",
      "if ((a) / 2 > (b)) c = (d) / 2; // 설명",
    ),
    [6, 7, 8],
  );
});

test("shell quotes, expansions and here-documents are not comments", () => {
  assert.deepEqual(
    reported(
      "a.sh",
      "#!/usr/bin/env bash",
      "echo '# 설명' \"# 설명\" ${#list} $# a#설명",
      'title="$(printf %s "# 설명") # 설명"',
      "cat <<-'EOF' >notes.md",
      "\t# 설명",
      "\tEOF",
      "bits=$((1<<shift)) # 설명",
      "bash -c '",
      "  # 설명",
      "'",
      'value="$(',
      "  true # 설명",
      ')"',
    ),
    [7, 12],
  );
});

test("a shell hash inside a word is not a comment", () => {
  assert.deepEqual(
    reported(
      "a.sh",
      "printf '%s\\n' foo\\ #설명",
      "echo $(echo a)#설명 `echo a`#설명 $((1))#설명 <(true)#설명",
      "echo foo\\",
      "#설명",
      "echo foo \\",
      "#설명",
      "(true)#설명",
      "echo a\\  #설명",
    ),
    [6, 7, 8],
  );
});

test("a shell hash inside a parameter expansion is not a comment", () => {
  assert.deepEqual(
    reported(
      "a.sh",
      "echo ${foo:- #설명}",
      'echo "${foo:-" #설명"}" ${#list[@]} ${path##*/} $${',
      "echo ${foo:-",
      "#설명}",
      'echo "${value#\'}\'}" "${value//\'"\'/ #설명}" "${foo:-\'}"',
      "echo ${foo:-$(true # 설명",
      ")}",
      'echo "${foo:-`true # 설명`}"',
      "echo ${foo:-<(true # 설명",
      ")}",
      "echo ${ true; # 설명",
      "}",
      "echo ${foo} # 설명",
    ),
    [6, 8, 9, 11, 13],
  );
});

test("a here-document ends at its whole delimiter word", () => {
  for (const [opener, terminator] of [
    ["EOF.json", "EOF.json"],
    ['"EOF".json', "EOF.json"],
    ["'END OF'.x", "END OF.x"],
    ["E\\OF", "EOF"],
    ["!", "!"],
  ]) {
    assert.deepEqual(
      reported(
        "a.sh",
        `cat <<${opener} >out`,
        "# 설명",
        terminator,
        "echo ok # 설명",
      ),
      [4],
      opener,
    );
  }
  assert.deepEqual(reported("a.sh", "values[1<<2]=x", "# 설명"), [2]);
});

test("JSX text is not code, and comments inside JSX are comments", () => {
  assert.deepEqual(
    reported(
      "a.tsx",
      "const view = (",
      "  <>",
      "    <p title='//설명'>don't open https://예시 // 설명</p>",
      "    {/* 설명 */}",
      "    <List<string> items={items} // 설명",
      "    />",
      '    {ok ? <b>"설명</b> : `// 설명`}',
      "  </>",
      "); // 설명",
    ),
    [4, 5, 9],
  );
  // A generic is not an element, so the code after it stays code.
  assert.deepEqual(
    reported(
      "a.tsx",
      "const same = <T,>(value: T) => value; // 설명",
      "const keep = <T extends object>(value: T) => value; // 설명",
      "type Fn = <T>(value: T) => T; // 설명",
      "const s = '// 설명';",
    ),
    [1, 2, 3],
  );
});

test("comments inside JSX type arguments are comments", () => {
  assert.deepEqual(
    reported(
      "a.tsx",
      "const view = <List</* 설명 */ string> />;",
      "const list = (",
      "  <List<",
      "    // 설명",
      '    { id: ">//설명"; key: `>//설명` }',
      "  > />",
      "); // 설명",
    ),
    [1, 4, 7],
  );
});
