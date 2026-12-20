// SPDX-License-Identifier: Apache-2.0

// Package config manages workspace configuration revisions. The caller supplies
// the typed runtime validator and stores revisions and active state atomically.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

var (
	ErrInvalid      = errors.New("invalid workspace configuration")
	ErrConfirmation = errors.New("preview the current changes before confirming")
)

type State struct {
	Workspace string
	Revisions []Revision
}

type Revision struct {
	Version   uint64
	AppliedAt time.Time
	Document  json.RawMessage
}

type Operation string

const (
	Add     Operation = "add"
	Remove  Operation = "remove"
	Replace Operation = "replace"
)

type Change struct {
	Path      string
	Operation Operation
}

type Preview struct {
	Version      uint64
	Changes      []Change
	Confirmation string
}

type request struct {
	YAML         string
	Version      uint64
	Confirmation string
}

// Execute returns a new active document only after successful confirmation.
// A validator must reject unknown fields and check all credential references.
// It runs again at apply time, including during rollback.
func (s *State) Execute(workspace, action string, input json.RawMessage, now time.Time, current json.RawMessage, validate func(json.RawMessage) error) (any, json.RawMessage, error) {
	if workspace == "" || (s.Workspace != "" && s.Workspace != workspace) {
		return nil, nil, ErrInvalid
	}
	var req request
	if json.Unmarshal(input, &req) != nil {
		return nil, nil, ErrInvalid
	}
	var next json.RawMessage
	switch action {
	case "config.import":
		report, err := Import(req.YAML)
		return report, nil, err
	case "config.history":
		return s.Revisions, nil, nil
	case "config.rollback":
		if req.Version == 0 || req.Version > uint64(len(s.Revisions)) {
			return nil, nil, ErrInvalid
		}
		next = bytes.Clone(s.Revisions[req.Version-1].Document)
	case "config.preview", "config.apply":
		doc, err := Parse(req.YAML)
		if err != nil {
			return nil, nil, err
		}
		next = doc
	default:
		return nil, nil, ErrInvalid
	}
	if validate == nil || validate(bytes.Clone(next)) != nil {
		return nil, nil, ErrInvalid
	}
	if len(current) == 0 {
		current = json.RawMessage("{}")
	}
	before, err := object(current)
	if err != nil || !safeDocument(before) {
		return nil, nil, ErrInvalid
	}
	after, err := object(next)
	if err != nil || !safeDocument(after) {
		return nil, nil, ErrInvalid
	}
	version := uint64(len(s.Revisions) + 1)
	// Include an existing, externally provisioned baseline in the first history.
	baseline := len(s.Revisions) == 0 && len(before) > 0
	if baseline {
		version++
	}
	preview := Preview{Version: version, Changes: []Change{}, Confirmation: digest(workspace, version, before, after)}
	diff(&preview.Changes, "", before, after)
	if action == "config.preview" || (action == "config.rollback" && req.Confirmation == "") {
		return preview, nil, nil
	}
	if req.Confirmation == "" || req.Confirmation != preview.Confirmation {
		return nil, nil, ErrConfirmation
	}
	s.Workspace = workspace
	if baseline {
		s.Revisions = append(s.Revisions, Revision{Version: 1, Document: bytes.Clone(current)})
	}
	s.Revisions = append(s.Revisions, Revision{Version: version, AppliedAt: now.UTC(), Document: bytes.Clone(next)})
	return preview, bytes.Clone(next), nil
}

func digest(parts ...any) string {
	b, err := json.Marshal(parts)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func object(raw json.RawMessage) (map[string]any, error) {
	var value map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !json.Valid(raw) || d.Decode(&value) != nil || value == nil {
		return nil, ErrInvalid
	}
	return value, nil
}

// Changes contain JSON Pointer paths, never old or new values.
func diff(changes *[]Change, path string, before, after map[string]any) {
	keys := make([]string, 0, len(before)+len(after))
	for k := range before {
		keys = append(keys, k)
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		p := path + "/" + strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
		left, exists := before[k]
		right, present := after[k]
		if exists && present && reflect.DeepEqual(left, right) {
			continue
		}
		operation := Replace
		switch {
		case !exists:
			operation = Add
		case !present:
			operation = Remove
		default:
			l, lok := left.(map[string]any)
			r, rok := right.(map[string]any)
			if lok && rok {
				diff(changes, p, l, r)
				continue
			}
		}
		*changes = append(*changes, Change{p, operation})
	}
}

// Parse accepts a single bounded YAML mapping. Disallow aliases, merge keys,
// custom tags and ambiguous field names before any schema-specific decoding.
func Parse(source string) (json.RawMessage, error) {
	m, err := yamlObject(source)
	if err != nil || !safeDocument(m) {
		return nil, ErrInvalid
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, ErrInvalid
	}
	return b, nil
}

func yamlObject(source string) (map[string]any, error) {
	if len(source) > 1<<20 {
		return nil, ErrInvalid
	}
	d := yaml.NewDecoder(strings.NewReader(source))
	var doc yaml.Node
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || !validNode(doc.Content[0], 0) || d.Decode(new(yaml.Node)) != io.EOF {
		return nil, ErrInvalid
	}
	var data map[string]any
	if doc.Decode(&data) != nil {
		return nil, ErrInvalid
	}
	return data, nil
}

func validNode(node *yaml.Node, depth int) bool {
	if depth > 64 || node.Anchor != "" {
		return false
	}
	switch node.Kind {
	case yaml.ScalarNode:
		switch node.ShortTag() {
		case "!!str", "!!bool", "!!int", "!!float", "!!null", "!!timestamp":
			return true
		}
		return false
	case yaml.MappingNode:
		if node.ShortTag() != "!!map" {
			return false
		}
		seen := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			k := node.Content[i]
			lower := strings.ToLower(k.Value)
			if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || lower == "" || seen[lower] {
				return false
			}
			seen[lower] = true
		}
	case yaml.SequenceNode:
		if node.ShortTag() != "!!seq" {
			return false
		}
	default:
		return false
	}
	for _, n := range node.Content {
		if !validNode(n, depth+1) {
			return false
		}
	}
	return true
}

var normalizedField = strings.NewReplacer("_", "", "-", "", " ", "")

func secretField(name string) bool {
	switch normalizedField.Replace(strings.ToLower(name)) {
	case "apikey", "accesskey", "secretkey", "apisecret", "secret", "clientsecret", "password", "token", "accesstoken", "refreshtoken", "authorization", "privatekey", "credential", "credentials", "plaintext", "bearer", "headers", "extraheaders", "masterkey":
		return true
	}
	return false
}

func safeDocument(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			if secretField(k) || !safeDocument(child) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !safeDocument(child) {
				return false
			}
		}
	case string:
		if strings.Contains(v, "://") {
			u, err := url.Parse(v)
			if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return false
			}
		}
	}
	return true
}
