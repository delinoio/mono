// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
)

func (a *app) paint(code, s string) string { return term.Paint(a.color, code, s) }

func (a *app) bold(s string) string { return a.paint(term.Bold, s) }

// writeJSON writes one JSON value and a newline.
func writeJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
}

// printMessage prints m as JSON, or as key-value lines in text mode.
func (a *app) printMessage(m proto.Message) error {
	if a.fmt == FormatJSON {
		b, err := protoview.JSON.Marshal(m)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(a.env.Stdout, "%s\n", b)
		return err
	}
	return a.printFields(a.env.Stdout, m)
}

// printFields prints the populated fields of m as "key: value" lines.
func (a *app) printFields(w io.Writer, m proto.Message) error {
	v, err := protoview.Value(m)
	if err != nil {
		return err
	}
	for _, l := range protoview.Fields(v) {
		if _, err := fmt.Fprintf(w, "%s: %s\n", a.paint(term.Cyan, term.SafeText(l[0])), term.SafeText(l[1])); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) printTable(w io.Writer, headers []string, rows [][]string) error {
	return term.PrintTable(w, headers, rows)
}

// printList prints the whole list response as one JSON object or a text table.
func (a *app) printList(m proto.Message, headers []string, rows [][]string) error {
	if a.fmt == FormatJSON {
		value, err := protoview.Value(m)
		if err != nil {
			return err
		}
		// Protobuf JSON omits empty lists. Restore the top-level arrays only.
		message := m.ProtoReflect()
		fields := message.Descriptor().Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			if field.IsList() && !message.Has(field) {
				value[string(field.Name())] = []any{}
			}
		}
		return writeJSON(a.env.Stdout, value)
	}
	if a.color {
		headers = slices.Clone(headers)
		for i := range headers {
			headers[i] = strings.ToUpper(headers[i])
		}
	}
	return a.printTable(a.env.Stdout, headers, rows)
}

// printSecret prints a newly issued secret once: in text mode the secret
// alone on standard output and the other fields on standard error; in JSON
// mode one object with both on standard output.
func (a *app) printSecret(meta proto.Message, secretField, secret string) error {
	if a.fmt == FormatJSON {
		v, err := protoview.Value(meta)
		if err != nil {
			return err
		}
		v[secretField] = secret
		return writeJSON(a.env.Stdout, v)
	}
	// The server issued the secret and shows it only once, so a failure to
	// write the fields on standard error must not stop the secret from
	// reaching standard output. The first error is returned after both writes.
	metaErr := a.printFields(a.env.Stderr, meta)
	if metaErr == nil {
		_, metaErr = fmt.Fprintln(a.env.Stderr, a.paint(term.Yellow, "The secret is shown once; store it now."))
	}
	if _, err := fmt.Fprintln(a.env.Stdout, secret); err != nil {
		return err
	}
	return metaErr
}
