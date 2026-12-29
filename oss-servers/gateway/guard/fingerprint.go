// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
)

const policyHashBlockSize = 4096

// PolicyFingerprint identifies the exact ordered policies used for inspection.
// Encode lengths and nil markers so an omitted allowlist stays distinct from
// an empty one. The encoding is private to a call and is never persisted.
func PolicyFingerprint(ctx context.Context, policies []Policy) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	hash := sha256.New()
	w := policyHash{ctx: ctx, buffer: bufio.NewWriterSize(hash, policyHashBlockSize)}
	w.length(len(policies), policies == nil)
	for _, p := range policies {
		w.length(len(p.Rules), p.Rules == nil)
		for _, rule := range p.Rules {
			for _, field := range [3]string{rule.ID, rule.Pattern, string(rule.Action)} {
				if err := w.text(field); err != nil {
					return digest, err
				}
			}
		}
		for _, list := range [4][]string{p.AllowNames, p.DenyNames, p.AllowTypes, p.DenyTypes} {
			if err := ctx.Err(); err != nil {
				return digest, err
			}
			w.length(len(list), list == nil)
			for _, entry := range list {
				if err := w.text(entry); err != nil {
					return digest, err
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return digest, err
	}
	_ = w.buffer.Flush()
	copy(digest[:], hash.Sum(nil))
	return digest, ctx.Err()
}

type policyHash struct {
	ctx    context.Context
	buffer *bufio.Writer
}

func (w policyHash) length(size int, absent bool) {
	var encoded [binary.MaxVarintLen64]byte
	n := uint64(size) + 1
	if absent {
		n = 0
	}
	// SHA-256 writes do not return errors.
	_, _ = w.buffer.Write(binary.AppendUvarint(encoded[:0], n))
}

func (w policyHash) text(text string) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	w.length(len(text), false)
	for len(text) > policyHashBlockSize {
		_, _ = w.buffer.WriteString(text[:policyHashBlockSize])
		text = text[policyHashBlockSize:]
		if err := w.ctx.Err(); err != nil {
			return err
		}
	}
	_, _ = w.buffer.WriteString(text)
	return nil
}
