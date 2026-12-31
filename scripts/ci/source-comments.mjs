// SPDX-License-Identifier: Apache-2.0
//
// Finds the comments of a source file, so that the repository rules can check
// their language without reading string literals as comments. The
// `repository-rules` CI job installs no packages, so no language parser is
// available. This is not a parser: it recognizes only what decides whether
// `//`, `/*` or `#` starts a comment.

const Language = Object.freeze({
  Script: Symbol("script"),
  ScriptWithJsx: Symbol("script-with-jsx"),
  // C headers and Objective-C, where `#` starts a preprocessor directive.
  C: Symbol("c"),
  Go: Symbol("go"),
  Rust: Symbol("rust"),
  Proto: Symbol("proto"),
  Css: Symbol("css"),
  Shell: Symbol("shell"),
  Sql: Symbol("sql"),
  Python: Symbol("python"),
});

const LanguageByExtension = new Map([
  [".ts", Language.Script],
  [".mts", Language.Script],
  [".cts", Language.Script],
  [".mjs", Language.Script],
  [".cjs", Language.Script],
  [".tsx", Language.ScriptWithJsx],
  [".js", Language.ScriptWithJsx],
  [".h", Language.C],
  [".m", Language.C],
  [".go", Language.Go],
  [".rs", Language.Rust],
  [".proto", Language.Proto],
  [".css", Language.Css],
  [".sh", Language.Shell],
  [".sql", Language.Sql],
  [".py", Language.Python],
]);

// The position after the line that `start` is on, without the line break.
function lineEnd(text, start) {
  const end = text.indexOf("\n", start);
  return end === -1 ? text.length : end;
}

// The position after the next `closer`, or the end of the text.
function after(text, closer, start) {
  const found = text.indexOf(closer, start);
  return found === -1 ? text.length : found + closer.length;
}

function matchAt(pattern, text, start) {
  pattern.lastIndex = start;
  return pattern.exec(text);
}

// Skips the quoted literal that opens at `start`. A literal that may not span
// lines ends at the line break, which limits the effect of a stray quote.
function skipQuoted(text, start, { multiline = false } = {}) {
  const quote = text[start];
  for (let index = start + 1; index < text.length; index += 1) {
    if (text[index] === "\\") index += 1;
    else if (text[index] === quote) return index + 1;
    else if (text[index] === "\n" && !multiline) return index;
  }
  return text.length;
}

function skipLineComment(text, start, ranges) {
  const end = lineEnd(text, start);
  ranges.push([start, end]);
  return end;
}

// Rust block comments nest; the other languages end at the first `*/`.
function skipBlockComment(text, start, ranges, { nested = false } = {}) {
  let depth = 1;
  let index = start + 2;
  while (index < text.length && depth > 0) {
    if (text.startsWith("*/", index)) {
      depth -= 1;
      index += 2;
    } else if (nested && text.startsWith("/*", index)) {
      depth += 1;
      index += 2;
    } else {
      index += 1;
    }
  }
  ranges.push([start, index]);
  return index;
}

// C, Objective-C, Go, Rust, Protocol Buffers and CSS.

const RustWordPattern = /[\p{ID_Start}_][\p{ID_Continue}]*/uy;
const RustRawStringPattern = /[bc]?r(#*)"/y;

// A `'` in Rust opens a character literal or names a lifetime.
function skipRustQuote(text, start) {
  if (text[start + 1] === "\\") return after(text, "'", start + 3);
  const width = text.codePointAt(start + 1) > 0xffff ? 2 : 1;
  return text[start + 1 + width] === "'" ? start + 2 + width : start + 1;
}

function scanPlain(text, language, ranges) {
  const rust = language === Language.Rust;
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    const word = rust ? matchAt(RustWordPattern, text, index)?.[0] : undefined;
    if (text.startsWith("//", index) && language !== Language.Css) {
      index = skipLineComment(text, index, ranges);
    } else if (text.startsWith("/*", index)) {
      index = skipBlockComment(text, index, ranges, { nested: rust });
    } else if (char === "`" && language === Language.Go) {
      index = after(text, "`", index + 1);
    } else if (char === '"') {
      index = skipQuoted(text, index, { multiline: rust });
    } else if (char === "'") {
      index = rust ? skipRustQuote(text, index) : skipQuoted(text, index);
    } else if (word) {
      const raw = matchAt(RustRawStringPattern, text, index);
      index = raw
        ? after(text, `"${raw[1]}`, index + raw[0].length)
        : index + word.length;
    } else {
      index += 1;
    }
  }
}

// Shell.

// `<<`, the optional `-` and the blanks before the delimiter word.
const HeredocPattern = /<<(-?)[ \t]*/y;
// One part of a delimiter word: quoted, escaped or plain characters. The word
// ends at a blank or an operator.
const DelimiterPartPattern =
  /'([^'\n]*)'|"((?:\\.|[^"\\\n])*)"|\\(.)|([^\s;&|()<>'"\\]+)/y;
const ShellWordBreakPattern = /[\s;&|()<>`]/;
// The `case` keywords that decide whether a `)` closes a pattern or a command
// substitution. The word ends at a word break.
const CaseKeywordPattern = /(case|in|esac)(?=[\s;&|()<>`]|$)/y;
// The end of a `case` branch.
const CaseBranchEndPattern = /;;&?|;&/y;
// Keywords after which a command starts.
const CommandKeywordPattern =
  /(?:^|[\s;&|(){}`])(?:then|do|else|elif|time)[ \t]+$/;
// The `case` clause states: after `case`, up to `in`; between `in` or `;;` and
// the `)` that ends a pattern; and in the commands of a branch.
const CaseState = Object.freeze({
  Subject: Symbol("subject"),
  Pattern: Symbol("pattern"),
  Body: Symbol("body"),
});
// `${` opens a parameter expansion. Before a blank or `|`, it opens a function
// substitution instead, which holds code.
const ShellParameterPattern = /\$\{(?![\s|])/y;
// An expansion with a pattern, where `'` quotes also inside double quotes.
const ShellPatternExpansionPattern =
  /\$\{!?(?:[A-Za-z_]\w*|\d+|[@*#?$!-])(?:\[[^\]\n]*\])?[#%/^,]/y;

// Reads the here-document opener at `start`. The terminator line is the whole
// delimiter word without its quotes and escapes.
function readHeredoc(text, start) {
  const opener = matchAt(HeredocPattern, text, start);
  const wordStart = start + opener[0].length;
  // A digit or `=` there is the operand of a shift, as in `values[1<<2]`. A
  // named operand is the caller's concern: it knows the subscript context.
  if (/[\d=]/.test(text[wordStart] ?? "")) return null;
  let delimiter = null;
  let end = wordStart;
  let part;
  while ((part = matchAt(DelimiterPartPattern, text, end))) {
    const [matched, single, double, escaped, plain] = part;
    delimiter =
      (delimiter ?? "") +
      (single ?? double?.replace(/\\([$`"\\])/g, "$1") ?? escaped ?? plain);
    end += matched.length;
  }
  if (delimiter === null) return null;
  return { stripTabs: opener[1] === "-", delimiter, end };
}

function skipHeredoc(text, start, { stripTabs, delimiter }) {
  let index = start;
  while (index < text.length) {
    const end = lineEnd(text, index);
    let line = text.slice(index, end);
    // A CRLF ending leaves its carriage return on the line. A terminator
    // never contains one, so only that one is removed.
    if (line.endsWith("\r")) line = line.slice(0, -1);
    if (stripTabs) line = line.replace(/^\t+/, "");
    index = end + 1;
    if (line === delimiter) break;
  }
  return index;
}

// Whether a command can start at `index`, so that a word there is a keyword.
function startsCommand(text, index) {
  let previous = index - 1;
  while (previous >= 0 && (text[previous] === " " || text[previous] === "\t"))
    previous -= 1;
  if (previous < 0 || "\n;&|({`!".includes(text[previous])) return true;
  return CommandKeywordPattern.test(text.slice(Math.max(0, index - 12), index));
}

// Whether the `[` at `index` opens the subscript of an array name, as in
// `values[1<<shift]`, where `<<` is a shift. The name is a plain word.
function opensSubscript(text, index) {
  let start = index;
  while (start > 0 && /\w/.test(text[start - 1])) start -= 1;
  return start < index && !/\d/.test(text[start]);
}

// Skips `((...))`, where `<<` is a shift and not a here-document.
function skipArithmetic(text, start) {
  let depth = 0;
  for (let index = start; index < text.length; index += 1) {
    if (text[index] === "(") depth += 1;
    else if (text[index] === ")" && (depth -= 1) === 0) return index + 1;
  }
  return text.length;
}

// Skips the parameter expansion that opens at `start`. A `#` there is a part of
// its words, so only a substitution in it holds comments.
function skipShellParameter(text, start, ranges, { quoted }) {
  const singleQuotes =
    !quoted || matchAt(ShellPatternExpansionPattern, text, start) !== null;
  let index = start + 2;
  while (index < text.length) {
    const char = text[index];
    if (char === "}") return index + 1;
    if (char === "\\") index += 2;
    else if (char === '"')
      index = scanShellDoubleQuoted(text, index + 1, ranges);
    else if (singleQuotes && char === "'") index = after(text, "'", index + 1);
    else if (singleQuotes && text.startsWith("$'", index))
      index = skipQuoted(text, index + 1, { multiline: true });
    else if (
      !quoted &&
      (char === "<" || char === ">") &&
      text[index + 1] === "("
    )
      index = scanShell(text, index + 2, ranges, ")");
    else
      index =
        skipShellSubstitution(text, index, ranges, { quoted }) ?? index + 1;
  }
  return text.length;
}

// Skips the `$` expansion or backquoted substitution at `start`, or returns
// null when there is none.
function skipShellSubstitution(text, start, ranges, { quoted }) {
  // `$$` is a parameter, so its second `$` opens nothing.
  if (text.startsWith("$$", start)) return start + 2;
  if (matchAt(ShellParameterPattern, text, start))
    return skipShellParameter(text, start, ranges, { quoted });
  if (text.startsWith("$((", start)) return skipArithmetic(text, start + 1);
  if (text.startsWith("$(", start))
    return scanShell(text, start + 2, ranges, ")");
  if (text[start] === "`") return scanShell(text, start + 1, ranges, "`");
  return null;
}

function scanShellDoubleQuoted(text, start, ranges) {
  let index = start;
  while (index < text.length) {
    if (text[index] === "\\") index += 2;
    else if (text[index] === '"') return index + 1;
    else
      index =
        skipShellSubstitution(text, index, ranges, { quoted: true }) ??
        index + 1;
  }
  return text.length;
}

// Moves the `case` clauses by one keyword that starts a command, and returns
// whether the keyword was a part of a clause. `in` follows the subject, so only
// the other keywords must start a command.
function advanceCase(cases, keyword, atCommand) {
  const state = cases.at(-1);
  if (keyword === "in" && state === CaseState.Subject) {
    cases[cases.length - 1] = CaseState.Pattern;
  } else if (keyword === "case" && atCommand()) {
    cases.push(CaseState.Subject);
  } else if (
    keyword === "esac" &&
    (state === CaseState.Pattern || state === CaseState.Body) &&
    atCommand()
  ) {
    cases.pop();
  } else {
    return false;
  }
  return true;
}

// Scans shell code. With `closer`, it returns after the end of a command
// substitution.
function scanShell(text, start, ranges, closer = null) {
  // For each open `(`, whether it opens a substitution, which is a part of
  // the word around it.
  const parentheses = [];
  // The open `case` clauses, innermost last. Inside a pattern, the `)` that
  // ends it does not close a command substitution.
  const cases = [];
  // The number of open array subscripts, where `<<` is a shift.
  let subscripts = 0;
  let heredocs = [];
  let index = start;
  // A position where the word goes on, although the character before it
  // separates words elsewhere: after an escape or a substitution.
  let continued = -1;
  let keyword;
  let branchEnd;
  while (index < text.length) {
    const char = text[index];
    const startsWord =
      index === 0 ||
      (index !== continued && ShellWordBreakPattern.test(text[index - 1]));
    if (char === "\\") {
      // A line continuation joins the lines, so it keeps what preceded it.
      if (text[index + 1] !== "\n" || !startsWord) continued = index + 2;
      index += 2;
    } else if (char === "\n") {
      // A stray `[` ends with its line, which limits its effect.
      subscripts = 0;
      index += 1;
      for (const heredoc of heredocs) index = skipHeredoc(text, index, heredoc);
      heredocs = [];
    } else if (char === "#" && startsWord) {
      // The interpreter line is not a comment.
      if (index === 0 && text[1] === "!") index = lineEnd(text, index);
      else index = skipLineComment(text, index, ranges);
    } else if (char === "'") {
      index = after(text, "'", index + 1);
    } else if (text.startsWith("$$", index)) {
      index += 2;
    } else if (matchAt(ShellParameterPattern, text, index)) {
      index = skipShellParameter(text, index, ranges, { quoted: false });
    } else if (text.startsWith("$'", index)) {
      index = skipQuoted(text, index + 1, { multiline: true });
    } else if (char === '"') {
      index = scanShellDoubleQuoted(text, index + 1, ranges);
    } else if (char === "`") {
      if (closer === "`") return index + 1;
      index = scanShell(text, index + 1, ranges, "`");
      continued = index;
    } else if (text.startsWith("$((", index)) {
      index = skipArithmetic(text, index + 1);
      continued = index;
    } else if (startsWord && text.startsWith("((", index)) {
      index = skipArithmetic(text, index);
    } else if (text.startsWith("<<<", index)) {
      index += 3;
    } else if (text.startsWith("<<", index) && subscripts > 0) {
      index += 2;
    } else if (text.startsWith("<<", index)) {
      const heredoc = readHeredoc(text, index);
      if (heredoc) heredocs.push(heredoc);
      index = heredoc?.end ?? index + 2;
    } else if (
      startsWord &&
      (keyword = matchAt(CaseKeywordPattern, text, index)?.[1]) &&
      advanceCase(cases, keyword, () => startsCommand(text, index))
    ) {
      index += keyword.length;
    } else if (
      cases.at(-1) === CaseState.Body &&
      (branchEnd = matchAt(CaseBranchEndPattern, text, index))
    ) {
      cases[cases.length - 1] = CaseState.Pattern;
      index += branchEnd[0].length;
    } else {
      if (char === "[" && opensSubscript(text, index)) {
        subscripts += 1;
      } else if (char === "]" && subscripts > 0) {
        subscripts -= 1;
      } else if (char === "(") {
        parentheses.push(index > 0 && "$<>".includes(text[index - 1]));
      } else if (char === ")") {
        if (parentheses.length === 0 && cases.at(-1) === CaseState.Pattern) {
          cases[cases.length - 1] = CaseState.Body;
        } else {
          if (parentheses.length === 0 && closer === ")") return index + 1;
          if (parentheses.pop()) continued = index + 1;
        }
      }
      index += 1;
    }
  }
  return text.length;
}

// JavaScript and TypeScript.

const ScriptWordPattern = /[\p{ID_Start}$_#][\p{ID_Continue}$\u200c\u200d]*/uy;
const ScriptNumberPattern = /\d[\w.]*/y;
const RegExpFlagsPattern = /[a-z]*/y;
const JsxNamePattern = /[\p{ID_Start}$_][\p{ID_Continue}$.:-]*/uy;
const WhitespacePattern = /\s*/y;

// Keywords after which `/` opens a regular expression and `<` opens an element.
const ExpressionKeywords = new Set([
  "await",
  "case",
  "default",
  "delete",
  "do",
  "else",
  "extends",
  "in",
  "instanceof",
  "new",
  "of",
  "return",
  "throw",
  "typeof",
  "void",
  "yield",
]);

// Keywords whose parenthesized head is followed by a statement, so an
// expression can start after its `)`.
const StatementHeadKeywords = new Set(["for", "if", "while", "with"]);

// The position after the regular expression that opens at `start`, or null
// when the line does not close it, so the `/` is a division.
function regExpEnd(text, start) {
  let inClass = false;
  for (let index = start + 1; index < text.length; index += 1) {
    const char = text[index];
    if (char === "\n") return null;
    if (char === "\\") index += 1;
    else if (char === "[") inClass = true;
    else if (char === "]") inClass = false;
    else if (char === "/" && !inClass) {
      matchAt(RegExpFlagsPattern, text, index + 1);
      return RegExpFlagsPattern.lastIndex;
    }
  }
  return null;
}

// Skips whitespace and comments inside a JSX tag.
function skipTrivia(state, start) {
  const { text, ranges } = state;
  let index = start;
  for (;;) {
    matchAt(WhitespacePattern, text, index);
    index = WhitespacePattern.lastIndex;
    if (text.startsWith("//", index))
      index = skipLineComment(text, index, ranges);
    else if (text.startsWith("/*", index))
      index = skipBlockComment(text, index, ranges);
    else return index;
  }
}

// The position after the JSX element or fragment that opens at `start`, or
// null when the `<` there does not open one. A TypeScript generic such as
// `<T>(value: T) => value` also reaches this function.
function jsxElementEnd(state, start) {
  if (state.notElements.has(start)) return null;
  const mark = state.ranges.length;
  const end = parseJsxElement(state, start);
  if (end === null) {
    state.ranges.length = mark;
    state.notElements.add(start);
  }
  return end;
}

function parseJsxElement(state, start) {
  const { text } = state;
  let index = start + 1;
  const name = matchAt(JsxNamePattern, text, index)?.[0] ?? "";
  index += name.length;
  if (name === "" && text[index] !== ">") return null;
  // Type arguments of a generic component, which may hold comments and
  // literals.
  if (text[index] === "<") {
    let depth = 0;
    do {
      index = skipTrivia(state, index);
      const char = text[index];
      if (char === '"' || char === "'") {
        index = skipQuoted(text, index);
      } else if (char === "`") {
        index = skipTemplate(state, index);
      } else {
        if (char === "<") depth += 1;
        else if (char === ">" && text[index - 1] !== "=") depth -= 1;
        index += 1;
      }
    } while (depth > 0 && index < text.length);
  }

  // Attributes.
  for (;;) {
    index = skipTrivia(state, index);
    if (text[index] === ">") break;
    if (text.startsWith("/>", index)) return index + 2;
    if (text[index] === "{") {
      index = scanScript(state, index + 1, { inBraces: true });
      continue;
    }
    const attribute = matchAt(JsxNamePattern, text, index);
    if (!attribute) return null;
    index = skipTrivia(state, index + attribute[0].length);
    if (text[index] !== "=") continue;
    index = skipTrivia(state, index + 1);
    const value = text[index];
    if (value === '"' || value === "'") index = after(text, value, index + 1);
    else if (value === "{")
      index = scanScript(state, index + 1, { inBraces: true });
    else if (value === "<") index = jsxElementEnd(state, index);
    else return null;
    if (index === null) return null;
  }

  // Children. The text between them is not code, so `//` and quotes there
  // mean nothing. JSX text cannot hold a bare `>` or `}`.
  index += 1;
  while (index < text.length) {
    const char = text[index];
    if (char === "{") {
      index = scanScript(state, index + 1, { inBraces: true });
    } else if (text.startsWith("</", index)) {
      index = skipTrivia(state, index + 2);
      const closing = matchAt(JsxNamePattern, text, index)?.[0] ?? "";
      index = skipTrivia(state, index + closing.length);
      return closing === name && text[index] === ">" ? index + 1 : null;
    } else if (char === "<") {
      index = jsxElementEnd(state, index);
      if (index === null) return null;
    } else if (char === ">" || char === "}") {
      return null;
    } else {
      index += 1;
    }
  }
  return null;
}

function skipTemplate(state, start) {
  const { text } = state;
  let index = start + 1;
  while (index < text.length) {
    if (text[index] === "\\") index += 2;
    else if (text[index] === "`") return index + 1;
    else if (text.startsWith("${", index))
      index = scanScript(state, index + 2, { inBraces: true });
    else index += 1;
  }
  return text.length;
}

// Scans script code. With `inBraces`, it returns after the unmatched `}`.
function scanScript(state, start, { inBraces = false } = {}) {
  const { text, ranges, jsx } = state;
  let depth = 0;
  // Whether an expression can start here. It decides whether `/` opens a
  // regular expression and whether `<` opens an element.
  let expression = true;
  // Whether the next word is a property name, which is never a keyword.
  let member = false;
  // For each open `(`, whether it follows a keyword of `StatementHeadKeywords`.
  const parentheses = [];
  let statementHead = false;
  let index = start;
  while (index < text.length) {
    const char = text[index];
    if (/\s/.test(char)) {
      index += 1;
      continue;
    }
    if (text.startsWith("//", index)) {
      index = skipLineComment(text, index, ranges);
      continue;
    }
    if (text.startsWith("/*", index)) {
      index = skipBlockComment(text, index, ranges);
      continue;
    }
    const property = member;
    member = false;
    const head = statementHead;
    statementHead = false;
    const word = matchAt(ScriptWordPattern, text, index)?.[0];
    if (word) {
      statementHead =
        !property &&
        (StatementHeadKeywords.has(word) || (head && word === "await"));
      expression = !property && ExpressionKeywords.has(word);
      index += word.length;
    } else if (matchAt(ScriptNumberPattern, text, index)) {
      expression = false;
      index = ScriptNumberPattern.lastIndex;
    } else if (char === '"' || char === "'") {
      expression = false;
      index = skipQuoted(text, index);
    } else if (char === "`") {
      expression = false;
      index = skipTemplate(state, index);
    } else if (char === "/") {
      const end = expression ? regExpEnd(text, index) : null;
      expression = end === null;
      index = end ?? index + 1;
    } else if (char === "<" && jsx && expression) {
      const end = jsxElementEnd(state, index);
      expression = end === null;
      index = end ?? index + 1;
    } else if (text.startsWith("...", index)) {
      expression = true;
      index += 3;
    } else if (text.startsWith("++", index) || text.startsWith("--", index)) {
      index += 2;
    } else if (char === "!" && !expression && text[index + 1] !== "=") {
      // A TypeScript non-null assertion keeps the operand before it.
      index += 1;
    } else {
      if (char === "{") {
        depth += 1;
      } else if (char === "}") {
        if (depth === 0 && inBraces) return index + 1;
        depth -= 1;
      }
      member = char === ".";
      expression = char !== ")" && char !== "]";
      if (char === "(") parentheses.push(head);
      else if (char === ")") expression = parentheses.pop() ?? false;
      index += 1;
    }
  }
  return text.length;
}

// SQL.

const SqlIdentifierCharPattern = /[\p{ID_Continue}$]/u;
const SqlDollarQuotePattern = /\$(?:[\p{ID_Start}_][\p{ID_Continue}]*)?\$/uy;

// An `E'...'` string is the one SQL string literal where a backslash escapes
// the next character. Standard string literals escape a quote by doubling it.
function opensSqlEscapedString(text, quoteIndex) {
  const prefix = quoteIndex - 1;
  if (
    prefix < 0 ||
    (text[prefix] !== "e" && text[prefix] !== "E") ||
    (prefix > 0 && SqlIdentifierCharPattern.test(text[prefix - 1]))
  )
    return false;
  return true;
}

function skipSqlQuoted(text, start, { backslash = false } = {}) {
  const quote = text[start];
  let index = start + 1;
  while (index < text.length) {
    const char = text[index];
    if (backslash && char === "\\") index += 2;
    else if (char === quote) {
      if (text[index + 1] === quote) index += 2;
      else return index + 1;
    } else index += 1;
  }
  return text.length;
}

function skipSqlDollarQuote(text, start, delimiter) {
  const end = text.indexOf(delimiter, start + delimiter.length);
  return end === -1 ? text.length : end + delimiter.length;
}

function scanSql(text, ranges) {
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    if (text.startsWith("--", index)) {
      index = skipLineComment(text, index, ranges);
    } else if (text.startsWith("/*", index)) {
      index = skipBlockComment(text, index, ranges, { nested: true });
    } else if (char === "'" || char === '"') {
      index = skipSqlQuoted(text, index, {
        backslash: char === "'" && opensSqlEscapedString(text, index),
      });
    } else if (char === "$") {
      const delimiter =
        index === 0 || !SqlIdentifierCharPattern.test(text[index - 1])
          ? matchAt(SqlDollarQuotePattern, text, index)?.[0]
          : undefined;
      index = delimiter
        ? skipSqlDollarQuote(text, index, delimiter)
        : index + 1;
    } else {
      index += 1;
    }
  }
}

// Python.

const PythonStringPrefixPattern = /^[rubf]{1,2}$/i;
const PythonIdentifierCharPattern = /[\p{ID_Continue}]/u;

// Whether the string literal that opens at `quoteIndex` is an f-string. A
// prefix letter that continues an identifier is not a string prefix.
function opensPythonFString(text, quoteIndex) {
  for (const length of [2, 1]) {
    const start = quoteIndex - length;
    if (start < 0) continue;
    const prefix = text.slice(start, quoteIndex);
    if (
      PythonStringPrefixPattern.test(prefix) &&
      (start === 0 || !PythonIdentifierCharPattern.test(text[start - 1]))
    )
      return /f/i.test(prefix);
  }
  return false;
}

function skipPythonEscape(text, start) {
  if (text[start + 1] === "\r" && text[start + 2] === "\n") return start + 3;
  return start + 2;
}

// Scans the replacement field of an f-string, after its `{`, and returns the
// position after its closing `}`. A top-level `:` switches to the format spec,
// where `#` is a literal character, and fields inside the format spec are
// replacement fields again.
function scanPythonField(text, start, ranges) {
  const stack = [];
  let index = start;
  while (index < text.length) {
    const char = text[index];
    if (char === "#") {
      index = skipLineComment(text, index, ranges);
    } else if (char === "'" || char === '"') {
      index = skipPythonString(text, index, ranges);
    } else if (char === "(" || char === "[" || char === "{") {
      stack.push(char === "(" ? ")" : char === "[" ? "]" : "}");
      index += 1;
    } else if (char === ")" || char === "]" || char === "}") {
      if (stack.length > 0) {
        if (stack.at(-1) === char) stack.pop();
        index += 1;
      } else if (char === "}") {
        return index + 1;
      } else {
        index += 1;
      }
    } else if (char === ":" && stack.length === 0) {
      return scanPythonFormatSpec(text, index + 1, ranges);
    } else {
      index += 1;
    }
  }
  return text.length;
}

function scanPythonFormatSpec(text, start, ranges) {
  let index = start;
  while (index < text.length) {
    const char = text[index];
    if (char === "}") return index + 1;
    if (char === "{") {
      if (text[index + 1] === "{") index += 2;
      else index = scanPythonField(text, index + 1, ranges);
    } else {
      index += 1;
    }
  }
  return text.length;
}

function skipPythonString(text, start, ranges) {
  const quote = text[start];
  const triple = text.startsWith(quote.repeat(3), start);
  const delimiter = triple ? quote.repeat(3) : quote;
  const formatted = opensPythonFString(text, start);
  let index = start + delimiter.length;
  while (index < text.length) {
    const char = text[index];
    if (text.startsWith(delimiter, index)) return index + delimiter.length;
    if (char === "\\") {
      // A backslash escapes a quote in an f-string literal, but it does not
      // escape a replacement-field brace.
      index =
        formatted && text[index + 1] === "{"
          ? index + 1
          : skipPythonEscape(text, index);
    } else if (formatted && char === "{") {
      index =
        text[index + 1] === "{"
          ? index + 2
          : scanPythonField(text, index + 1, ranges);
    } else if (!triple && (char === "\n" || char === "\r")) {
      return index;
    } else {
      index += 1;
    }
  }
  return text.length;
}

function scanPython(text, ranges) {
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    if (char === "#") index = skipLineComment(text, index, ranges);
    else if (char === "'" || char === '"')
      index = skipPythonString(text, index, ranges);
    else index += 1;
  }
}

// The comment text of each line that has a comment, by 1-based line number.
// The extension selects the language; an unknown extension has no comments.
export function commentLines(text, extension) {
  const language = LanguageByExtension.get(extension);
  const ranges = [];
  if (language === Language.Shell) {
    scanShell(text, 0, ranges);
  } else if (
    language === Language.Script ||
    language === Language.ScriptWithJsx
  ) {
    const state = {
      text,
      ranges,
      jsx: language === Language.ScriptWithJsx,
      notElements: new Set(),
    };
    scanScript(state, text.startsWith("#!") ? lineEnd(text, 0) : 0);
  } else if (language === Language.Sql) {
    scanSql(text, ranges);
  } else if (language === Language.Python) {
    scanPython(text, ranges);
  } else if (language !== undefined) {
    scanPlain(text, language, ranges);
  }

  const lines = new Map();
  let line = 1;
  let counted = 0;
  for (const [start, end] of ranges) {
    for (; counted < start; counted += 1) {
      if (text[counted] === "\n") line += 1;
    }
    text
      .slice(start, end)
      .split("\n")
      .forEach((part, offset) => {
        const previous = lines.get(line + offset);
        lines.set(
          line + offset,
          previous === undefined ? part : `${previous} ${part}`,
        );
      });
  }
  return lines;
}
