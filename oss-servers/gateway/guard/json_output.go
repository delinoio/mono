// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// jsonOutput serializes values from the guard decoder. As with encoding/json,
// it sorts object keys and retains the spelling of each json.Number. It uses
// encoding/json to quote small UTF-8 pieces without scanning a whole string
// between cancellation checks. Use Encoder directly once it can cancel while
// encoding a value.
type jsonOutput struct {
	ctx     context.Context
	blocks  [][]byte
	size    int
	quoted  bytes.Buffer
	encoder *json.Encoder
}

func encodeJSONContext(ctx context.Context, value any, escapeHTML bool) (*jsonOutput, error) {
	w := &jsonOutput{ctx: ctx}
	w.encoder = json.NewEncoder(&w.quoted)
	w.encoder.SetEscapeHTML(escapeHTML)
	if err := w.value(value); err != nil {
		return nil, err
	}
	return w, ctx.Err()
}

func (w *jsonOutput) write(text string) error {
	for len(text) > 0 {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		last := len(w.blocks) - 1
		if last < 0 {
			w.blocks = append(w.blocks, make([]byte, 0, 128))
			last = 0
		} else if len(w.blocks[last]) == jsonReadSize {
			w.blocks = append(w.blocks, make([]byte, 0, jsonReadSize))
			last++
		}
		block := w.blocks[last]
		n := min(len(text), jsonReadSize-len(block))
		w.blocks[last] = append(block, text[:n]...)
		w.size += n
		text = text[n:]
	}
	return nil
}

func (w *jsonOutput) text() (string, error) {
	if err := w.ctx.Err(); err != nil {
		return "", err
	}
	var result strings.Builder
	result.Grow(w.size)
	for _, block := range w.blocks {
		if err := w.ctx.Err(); err != nil {
			return "", err
		}
		result.Write(block)
	}
	return result.String(), w.ctx.Err()
}

func (w *jsonOutput) bytes() ([]byte, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	result := make([]byte, w.size)
	offset := 0
	for _, block := range w.blocks {
		if err := w.ctx.Err(); err != nil {
			return nil, err
		}
		offset += copy(result[offset:], block)
	}
	return result, w.ctx.Err()
}

func (w *jsonOutput) value(value any) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	switch v := value.(type) {
	case nil:
		return w.write("null")
	case bool:
		if v {
			return w.write("true")
		}
		return w.write("false")
	case json.Number:
		return w.write(string(v))
	case string:
		return w.string(v)
	case []any:
		if err := w.write("["); err != nil {
			return err
		}
		for i, item := range v {
			if i > 0 {
				if err := w.write(","); err != nil {
					return err
				}
			}
			if err := w.value(item); err != nil {
				return err
			}
		}
		return w.write("]")
	case map[string]any:
		return w.object(v)
	default:
		return ErrPayload
	}
}

func (w *jsonOutput) string(text string) error {
	if err := w.write(`"`); err != nil {
		return err
	}
	for start := 0; start < len(text); {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		end := min(len(text), start+jsonReadSize)
		// Strings from the decoder contain valid UTF-8. Avoid splitting a rune.
		for end < min(len(text), start+jsonReadSize+utf8.UTFMax) && !utf8.RuneStart(text[end]) {
			end++
		}
		w.quoted.Reset()
		if err := w.encoder.Encode(text[start:end]); err != nil {
			return err
		}
		quoted := w.quoted.String()
		if err := w.write(quoted[1 : len(quoted)-2]); err != nil {
			return err
		}
		start = end
	}
	return w.write(`"`)
}

func (w *jsonOutput) object(obj map[string]any) error {
	keys, err := jsonObjectKeys(w.ctx, obj)
	if err != nil {
		return err
	}
	if err := w.write("{"); err != nil {
		return err
	}
	for i, key := range keys {
		if i > 0 {
			if err := w.write(","); err != nil {
				return err
			}
		}
		if err := w.string(key); err != nil {
			return err
		}
		if err := w.write(":"); err != nil {
			return err
		}
		if err := w.value(obj[key]); err != nil {
			return err
		}
	}
	return w.write("}")
}

// Merge ordered runs with a cancellation check at each comparison and copy.
func jsonObjectKeys(ctx context.Context, obj map[string]any) ([]string, error) {
	keys := make([]string, 0, len(obj))
	for key := range obj {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if len(keys) < 2 {
		return keys, ctx.Err()
	}
	sorted := make([]string, len(keys))
	for width := 1; width < len(keys); width *= 2 {
		for start := 0; start < len(keys); start += 2 * width {
			mid, end := min(start+width, len(keys)), min(start+2*width, len(keys))
			left, right := start, mid
			for i := start; i < end; i++ {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				takeLeft := right == end
				if left < mid && right < end {
					order, err := compareJSONText(ctx, keys[left], keys[right])
					if err != nil {
						return nil, err
					}
					takeLeft = order <= 0
				}
				if takeLeft {
					sorted[i] = keys[left]
					left++
				} else {
					sorted[i] = keys[right]
					right++
				}
			}
		}
		keys, sorted = sorted, keys
	}
	return keys, ctx.Err()
}

func compareJSONText(ctx context.Context, left, right string) (int, error) {
	if ctx.Done() == nil {
		return strings.Compare(left, right), nil
	}
	length := min(len(left), len(right))
	for i := 0; i < length; i += jsonReadSize {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		end := min(length, i+jsonReadSize)
		if order := strings.Compare(left[i:end], right[i:end]); order != 0 {
			return order, nil
		}
	}
	return len(left) - len(right), ctx.Err()
}
