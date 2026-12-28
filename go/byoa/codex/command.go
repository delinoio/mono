// SPDX-License-Identifier: Apache-2.0

package codex

import "strings"

// displayCommand unwraps the shell invocation Codex uses to present a script.
// Keep the original text unless it is exactly three literal shell words.
func displayCommand(command string) string {
	if strings.IndexByte(command, 0) >= 0 {
		return command
	}
	shell, rest, ok := literalShellWord(command)
	if !ok || (strings.Contains(shell, "/") && !strings.HasPrefix(shell, "/")) {
		return command
	}
	switch shell[strings.LastIndexByte(shell, '/')+1:] {
	case "bash", "zsh", "sh":
	default:
		return command
	}
	flag, rest, ok := literalShellWord(rest)
	if !ok || (flag != "-c" && flag != "-lc") {
		return command
	}
	script, rest, ok := literalShellWord(rest)
	if !ok || strings.Trim(rest, " \t") != "" || strings.TrimSpace(script) == "" {
		return command
	}
	return script
}

// literalShellWord decodes POSIX quoting and escaping for one literal word.
// Shell operators, substitutions and other expansions make the input ineligible.
func literalShellWord(text string) (word, rest string, ok bool) {
	text = strings.TrimLeft(text, " \t")
	if text == "" {
		return "", "", false
	}
	var decoded strings.Builder
	var quote byte
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case quote != 0 && ch == quote:
			quote = 0
		case quote == '\'':
			decoded.WriteByte(ch)
		case ch == '\\':
			if i+1 == len(text) || text[i+1] == '\n' || text[i+1] == '\r' {
				return "", "", false
			}
			if quote == 0 || strings.ContainsRune("\"$`\\", rune(text[i+1])) {
				i++
			}
			decoded.WriteByte(text[i])
		case quote == '"':
			if ch == '$' || ch == '`' || ch == '!' {
				return "", "", false
			}
			decoded.WriteByte(ch)
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == ' ' || ch == '\t':
			return decoded.String(), text[i:], true
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			strings.ContainsRune("_./-,:@%+=", rune(ch)):
			decoded.WriteByte(ch)
		default:
			return "", "", false
		}
	}
	return decoded.String(), "", quote == 0
}
