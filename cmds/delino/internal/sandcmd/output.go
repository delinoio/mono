// SPDX-License-Identifier: Apache-2.0

package sandcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
)

func (a *App) fields(w io.Writer, value map[string]any) error {
	out := &term.StickyWriter{W: w}
	for _, pair := range protoview.Fields(value) {
		fmt.Fprintf(out, "%s: %s\n", term.Paint(a.color(), term.Cyan, term.SafeText(pair[0])), term.SafeText(pair[1]))
	}
	return out.Err
}

// Single-record RPCs have one message field. Lists retain their pagination
// envelope, and empty lists must remain arrays for scripts.
func (a *App) Print(m proto.Message, columns ...string) error {
	v, err := protoview.Value(m)
	if err != nil {
		return err
	}
	fields := m.ProtoReflect().Descriptor().Fields()
	var items []any
	if fields.Len() > 0 && fields.Get(0).IsList() {
		key := string(fields.Get(0).Name())
		items, _ = v[key].([]any)
		if items == nil {
			v[key] = []any{}
		}
	} else if fields.Len() == 1 && fields.Get(0).Message() != nil {
		v, _ = v[string(fields.Get(0).Name())].(map[string]any)
		if v == nil {
			return fmt.Errorf("API response has no %s", fields.Get(0).Name())
		}
	}
	w := &term.StickyWriter{W: a.env.Stdout}
	if a.json {
		return json.NewEncoder(w).Encode(v)
	}
	if len(columns) == 0 {
		return a.fields(w, v)
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		record, _ := item.(map[string]any)
		row := make([]string, len(columns))
		for i, name := range columns {
			if value, ok := record[name]; ok {
				row[i] = fmt.Sprint(value)
			}
		}
		rows = append(rows, row)
	}
	if err := term.PrintTable(w, columns, rows); err != nil {
		return err
	}
	if token, ok := v["next_page_token"].(string); ok {
		return a.fields(a.env.Stderr, map[string]any{"next_page_token": token})
	}
	return nil
}

func (a *App) secret(meta proto.Message, secret string) error {
	if secret == "" || term.SafeText(secret) != secret || strings.TrimSpace(secret) != secret {
		return fmt.Errorf("invalid API key response")
	}
	w := &term.StickyWriter{W: a.env.Stdout}
	v, err := protoview.Value(meta)
	if err != nil {
		return err
	}
	if a.json {
		v["secret"] = secret
		return json.NewEncoder(w).Encode(v)
	}
	if _, err = fmt.Fprintln(w, secret); err != nil {
		return err
	}
	return a.fields(a.env.Stderr, v)
}
