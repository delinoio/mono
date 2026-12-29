// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"regexp/syntax"
	"strings"
	"unicode/utf8"
)

const maxMaskMatches = 65536

func (p *pattern) matches(ctx context.Context, text string) (bool, error) {
	if p.search == nil {
		return p.re.MatchString(text), nil
	}
	_, found, err := p.search.find(ctx, text, 0, true)
	return found, err
}

func (p *pattern) maskMatches(ctx context.Context, text string) ([][]int, error) {
	if p.search == nil {
		return p.re.FindAllStringIndex(text, maxMaskMatches+1), nil
	}
	var matches [][]int
	for pos, previousEnd := 0, -1; pos <= len(text) && len(matches) <= maxMaskMatches; {
		match, found, err := p.search.find(ctx, text, pos, false)
		if err != nil {
			return nil, err
		}
		if !found {
			break
		}
		start, end := match[0], match[1]
		// Follow FindAllStringIndex's progress rule for empty matches. An
		// empty match touching the previous match does not count as a match.
		if end != pos || start != previousEnd {
			matches = append(matches, []int{start, end})
		}
		if end == pos {
			_, width := utf8.DecodeRuneInString(text[pos:])
			pos += max(1, width)
		} else {
			pos = end
		}
		previousEnd = end
	}
	return matches, nil
}

func compileRegexpSearch(ctx context.Context, expression string) (*regexpSearch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	expr, err := syntax.Parse(expression, syntax.Perl)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	simple := expr.Simplify()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	program, err := syntax.Compile(simple)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefix, _ := program.Prefix()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absolute := program.StartCond()&syntax.EmptyBeginText != 0
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &regexpSearch{
		program:  program,
		prefix:   prefix,
		absolute: absolute,
		seen:     make([]uint64, len(program.Inst)),
	}, ctx.Err()
}

type regexpThread struct {
	pc    uint32
	start int
}

// regexpSearch runs Go's compiled instructions with cancellation checkpoints
// for request inspection. Replace it when regexp can enumerate matches with
// cancellation. Inspections without a cancellation context use regexp directly.
type regexpSearch struct {
	program  *syntax.Prog
	prefix   string
	absolute bool
	seen     []uint64
	epoch    uint64
	queues   [2][]regexpThread
	stack    []regexpThread
}

// find searches from offset in the full text, so anchors and word boundaries
// still see the rune immediately before offset. When anyMatch is false, it
// returns the leftmost-first match. Each instruction is visited at most once
// per rune, and the active threads stay ordered by start position and by the
// branch order of the compiled program.
func (s *regexpSearch) find(ctx context.Context, text string, offset int, anyMatch bool) ([2]int, bool, error) {
	var match [2]int
	if err := ctx.Err(); err != nil {
		return match, false, err
	}
	current, next := &s.queues[0], &s.queues[1]
	*current, *next = (*current)[:0], (*next)[:0]
	before := rune(-1)
	if offset > 0 {
		before, _ = utf8.DecodeLastRuneInString(text[:offset])
	}
	found := false
	steps := 0
	for pos := offset; ; {
		if s.absolute && pos > 0 && len(*current) == 0 {
			return match, found, ctx.Err()
		}
		if !s.absolute && !found && len(*current) == 0 && s.prefix != "" {
			start, err := findRegexpPrefix(ctx, text, s.prefix, pos)
			if err != nil || start < 0 {
				return match, false, err
			}
			if start > pos {
				before, _ = utf8.DecodeLastRuneInString(text[:start])
				pos = start
			}
		}
		after, width := utf8.DecodeRuneInString(text[pos:])
		if width == 0 {
			after = -1
		}
		boundary := syntax.EmptyOpContext(before, after)
		s.epoch++
		if !found && (!s.absolute || pos == 0) {
			*current = append(*current, regexpThread{pc: uint32(s.program.Start), start: pos})
		}
	threads:
		for _, seed := range *current {
			s.stack = append(s.stack[:0], seed)
			for len(s.stack) > 0 {
				steps++
				if steps == 256 {
					steps = 0
					if err := ctx.Err(); err != nil {
						return [2]int{}, false, err
					}
				}
				last := len(s.stack) - 1
				t := s.stack[last]
				s.stack = s.stack[:last]
				if s.seen[t.pc] == s.epoch {
					continue
				}
				s.seen[t.pc] = s.epoch
				inst := &s.program.Inst[t.pc]
				out := regexpThread{pc: inst.Out, start: t.start}
				switch inst.Op {
				case syntax.InstAlt, syntax.InstAltMatch:
					s.stack = append(s.stack, regexpThread{pc: inst.Arg, start: t.start}, out)
				case syntax.InstNop, syntax.InstCapture:
					s.stack = append(s.stack, out)
				case syntax.InstEmptyWidth:
					if flags := syntax.EmptyOp(inst.Arg); boundary&flags == flags {
						s.stack = append(s.stack, out)
					}
				case syntax.InstMatch:
					match, found = [2]int{t.start, pos}, true
					if anyMatch {
						return match, true, ctx.Err()
					}
					// Only the higher-priority threads already in next can
					// replace this match. Drop the rest of the current queue.
					break threads
				case syntax.InstRune:
					if width > 0 && inst.MatchRune(after) {
						*next = append(*next, out)
					}
				case syntax.InstRune1:
					if after == inst.Rune[0] {
						*next = append(*next, out)
					}
				case syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
					if width > 0 && (inst.Op == syntax.InstRuneAny || after != '\n') {
						*next = append(*next, out)
					}
				case syntax.InstFail:
					// This branch cannot match.
				default:
					return [2]int{}, false, ErrPayload
				}
			}
		}
		if width == 0 || (found && len(*next) == 0) {
			return match, found, ctx.Err()
		}
		*current = (*current)[:0]
		current, next = next, current
		pos, before = pos+width, after
	}
}

// Search for a required literal in bounded byte ranges. Include enough
// trailing bytes to recognize a prefix that crosses a range boundary.
func findRegexpPrefix(ctx context.Context, text, prefix string, pos int) (int, error) {
	const stride = 4096
	for pos+len(prefix) <= len(text) {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		end := min(len(text), pos+stride+len(prefix)-1)
		if i := strings.Index(text[pos:end], prefix); i >= 0 {
			return pos + i, nil
		}
		pos += stride
	}
	return -1, ctx.Err()
}
