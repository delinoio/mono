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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"go.yaml.in/yaml/v3"
)

var (
	ErrInvalid      = errors.New("invalid workspace configuration")
	ErrConfirmation = errors.New("preview the current changes before confirming")
)

// A problem inside the document continues the pointer of the YAML input field.
const yamlField = "/YAML"

var (
	errUnsafe = schema.New(ErrInvalid, yamlField, "The document contains a field name or a provider URL that can hold a credential.", "Register the credential with credential.set and name it in the Key field of a route.")
	errStale  = schema.New(ErrConfirmation, "/Confirmation", "The confirmation does not match a preview of the current settings.", "Preview the same change again and send its Confirmation value.")
)

type State struct {
	Workspace string
	Revisions []Revision
}

type Revision struct {
	Version   uint64
	AppliedAt time.Time
	Document  json.RawMessage
	// Actor is empty only for the externally provisioned baseline.
	Actor string `json:",omitempty"`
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

// Request is the decoder type of all revision actions. Each action reads a subset.
type Request = request

type request struct {
	YAML         string
	Version      uint64
	Confirmation string
}

// Execute returns a new active document only after successful confirmation.
// The actor is the authenticated caller, which a new revision records.
// A validator must reject unknown fields and check all credential references.
// It runs again at apply time, including during rollback.
func (s *State) Execute(workspace, actor, action string, input json.RawMessage, now time.Time, current json.RawMessage, validate func(json.RawMessage) error) (any, json.RawMessage, error) {
	if workspace == "" || (s.Workspace != "" && s.Workspace != workspace) {
		return nil, nil, ErrInvalid
	}
	var req request
	if err := schema.DecodeLoose(input, &req, ErrInvalid); err != nil {
		return nil, nil, err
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
			return nil, nil, schema.New(ErrInvalid, "/Version", "This revision does not exist.", "Call config.history and use one of its Version values.")
		}
		next = bytes.Clone(s.Revisions[req.Version-1].Document)
		// Check keys before decoding can merge fields. Keep the original JSON
		// bytes so decimal rates retain their precision.
		var doc yaml.Node
		if yaml.Unmarshal(next, &doc) != nil || len(doc.Content) != 1 || validNode(doc.Content[0], 0, foldField, documentFields) != nil {
			return nil, nil, schema.New(ErrInvalid, "/Version", "This revision has an invalid or ambiguous document.", "Apply a corrected document with config.apply.")
		}
	case "config.preview", "config.apply":
		doc, err := Parse(req.YAML)
		if err != nil {
			return nil, nil, err
		}
		next = doc
	default:
		return nil, nil, ErrInvalid
	}
	if validate == nil {
		return nil, nil, ErrInvalid
	}
	if err := validate(bytes.Clone(next)); err != nil {
		if action == "config.rollback" {
			// The input holds only a version, so it has no path to the setting.
			return nil, nil, schema.New(ErrInvalid, "/Version", "This revision does not fit the current providers and credentials.", "Apply a corrected document with config.apply.")
		}
		return nil, nil, schema.At(ErrInvalid, yamlField, err)
	}
	if len(current) == 0 {
		current = json.RawMessage("{}")
	}
	before, err := object(current)
	if err != nil || !safeConfig(before) {
		return nil, nil, ErrInvalid
	}
	after, err := object(next)
	if err != nil || !safeConfig(after) {
		return nil, nil, errUnsafe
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
		return nil, nil, errStale
	}
	s.Workspace = workspace
	if baseline {
		s.Revisions = append(s.Revisions, Revision{Version: 1, Document: bytes.Clone(current)})
	}
	s.Revisions = append(s.Revisions, Revision{Version: version, AppliedAt: now.UTC(), Document: bytes.Clone(next), Actor: actor})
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
	m, err := yamlObject(source, foldField, documentFields)
	if err != nil {
		return nil, err
	}
	if !safeConfig(m) {
		return nil, errUnsafe
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, ErrInvalid
	}
	return b, nil
}

func yamlObject(source string, foldKey func(string) string, scope keyScope) (map[string]any, error) {
	if len(source) > 1<<20 {
		return nil, yamlError("", "The document can have at most 1 MiB.")
	}
	d := yaml.NewDecoder(strings.NewReader(source))
	var doc yaml.Node
	if err := d.Decode(&doc); err != nil && err != io.EOF {
		// Repeat only the line number, because a parser message can quote the
		// document.
		if line := yamlLine.FindStringSubmatch(err.Error()); line != nil {
			return nil, yamlError("", "The document is not valid YAML near line "+line[1]+".")
		}
		return nil, yamlError("", "The document is not valid YAML.")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, yamlError("", "The document must be one YAML mapping.")
	}
	if err := validNode(doc.Content[0], 0, foldKey, scope); err != nil {
		return nil, err
	}
	if d.Decode(new(yaml.Node)) != io.EOF {
		return nil, yamlError("", "The input must contain one YAML document only.")
	}
	var data map[string]any
	if doc.Decode(&data) != nil {
		return nil, yamlError("", "The document contains a value that is not valid.")
	}
	return data, nil
}

var yamlLine = regexp.MustCompile(`^yaml: line ([0-9]{1,8}):`)

func yamlError(path, message string) error {
	return schema.New(ErrInvalid, yamlField+path, message, "")
}

// Locate a structural problem by line. The document can be a configuration of
// another product, so its keys do not cross this boundary.
func nodeError(node *yaml.Node, message string) error {
	return yamlError("", message+" See line "+strconv.Itoa(node.Line)+".")
}

// keyScope tells validNode how to compare the keys of a mapping. Settings
// decode schema fields without regard to case, so their mappings reject keys
// that fold to the same name. Collections keyed by operator-chosen names keep
// each spelling, so only identical keys are duplicates.
type keyScope uint8

const (
	schemaFields   keyScope = iota // field names of a settings struct
	documentFields                 // top-level fields of a configuration document
	queueFields                    // fields of the Queue setting
	poolFields                     // fields of one pool
	collectionKeys                 // operator-chosen names whose values are schema fields
	poolNames                      // operator-chosen pool names whose values are pool fields
)

// childScope returns the scope of the value of field inside a mapping of scope.
func childScope(scope keyScope, field string) keyScope {
	switch scope {
	case documentFields:
		switch {
		case isField(field, "Providers", "Aliases", "Keys", "Customers"):
			return collectionKeys
		case isField(field, "Pools"):
			return poolNames
		case isField(field, "Queue"):
			return queueFields
		}
	case queueFields:
		if isField(field, "Priorities") {
			return collectionKeys
		}
	case poolFields:
		if isField(field, "Models") {
			return collectionKeys
		}
	case poolNames:
		return poolFields
	case collectionKeys:
		return schemaFields
	}
	return schemaFields
}

func validNode(node *yaml.Node, depth int, foldKey func(string) string, scope keyScope) error {
	if depth > 64 {
		return nodeError(node, "The document has too many nested levels.")
	}
	const plain = "Aliases, anchors, merge keys and custom tags are not supported."
	if node.Anchor != "" {
		return nodeError(node, plain)
	}
	switch node.Kind {
	case yaml.ScalarNode:
		switch node.ShortTag() {
		case "!!str", "!!bool", "!!int", "!!float", "!!null", "!!timestamp":
			return nil
		}
		return nodeError(node, plain)
	case yaml.MappingNode:
		if node.ShortTag() != "!!map" {
			return nodeError(node, plain)
		}
		operator := scope == collectionKeys || scope == poolNames
		seen := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			k := node.Content[i]
			key, message := foldKey(k.Value), "This mapping has the same key more than once. Upper and lower case do not differ."
			if operator {
				key, message = k.Value, "This mapping has the same key more than once."
			}
			switch {
			case k.ShortTag() == "!!merge":
				return nodeError(k, plain)
			case k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || k.Value == "":
				return nodeError(k, "Each key must be nonempty text. Quote a key that is a number, a date or a Boolean.")
			case seen[key]:
				return nodeError(k, message)
			}
			seen[key] = true
		}
	case yaml.SequenceNode:
		if node.ShortTag() != "!!seq" {
			return nodeError(node, plain)
		}
	default:
		return nodeError(node, plain)
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if err := validNode(key, depth+1, foldKey, schemaFields); err != nil {
				return err
			}
			if err := validNode(value, depth+1, foldKey, childScope(scope, key.Value)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, n := range node.Content {
		if err := validNode(n, depth+1, foldKey, schemaFields); err != nil {
			return err
		}
	}
	return nil
}

// foldField uses the smallest rune in each Unicode simple-fold cycle, as
// encoding/json does when matching struct fields.
func foldField(name string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}

var normalizedField = strings.NewReplacer("_", "", "-", "", " ", "")

func secretField(name string) bool {
	switch normalizedField.Replace(foldField(name)) {
	case "APIKEY", "ACCESSKEY", "SECRETKEY", "APISECRET", "SECRET", "CLIENTSECRET", "PASSWORD", "TOKEN", "ACCESSTOKEN", "REFRESHTOKEN", "AUTHORIZATION", "PRIVATEKEY", "CREDENTIAL", "CREDENTIALS", "PLAINTEXT", "BEARER", "HEADERS", "EXTRAHEADERS", "MASTERKEY":
		return true
	}
	return false
}

// safeConfig looks for inline credentials in a workspace configuration. The
// settings actions accept any name, guard pattern and text, such as an alias
// named "token" or the pattern `https?://\S+`, so names that key a collection
// are not field names and only a provider BaseURL is read as a URL. Unknown
// top-level fields get both checks. The caller's validator must reject unknown
// fields inside the known sections.
func safeConfig(doc map[string]any) bool {
	return safeFields(doc, func(field string, value any) bool {
		switch {
		case isField(field, "Providers"):
			return safeEntries(value, safeProvider)
		case isField(field, "Pools"):
			return safeEntries(value, safePool)
		case isField(field, "Aliases", "Keys", "Customers"):
			return safeEntries(value, safeText)
		case isField(field, "Queue"):
			return safeFields(value, func(field string, value any) bool {
				if isField(field, "Priorities") {
					return safeEntries(value, safeText)
				}
				return safeText(value)
			})
		case isField(field, "Policy", "Health", "DefaultAlias", "ShadowAlias"):
			return safeText(value)
		}
		return safeDocument(value)
	})
}

func safeProvider(value any) bool {
	return safeFields(value, func(field string, value any) bool {
		if isField(field, "BaseURL") {
			return safeDocument(value)
		}
		return safeText(value)
	})
}

// A model name keys each entry of Models, so it is not a field name.
func safePool(value any) bool {
	return safeFields(value, func(field string, value any) bool {
		if isField(field, "Models") {
			return safeEntries(value, safeText)
		}
		return safeText(value)
	})
}

// isField matches field names as encoding/json does, without regard to case.
func isField(field string, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(field, name) })
}

// safeFields checks each field name of an object and then its value. It checks
// a value of any other shape strictly.
func safeFields(value any, check func(field string, value any) bool) bool {
	fields, ok := value.(map[string]any)
	if !ok {
		return safeDocument(value)
	}
	for field, child := range fields {
		if secretField(field) || !check(field, child) {
			return false
		}
	}
	return true
}

// safeEntries checks a collection that operator-chosen names key. It checks a
// value of any other shape strictly.
func safeEntries(value any, check func(any) bool) bool {
	entries, ok := value.(map[string]any)
	if !ok {
		return safeDocument(value)
	}
	for _, entry := range entries {
		if !check(entry) {
			return false
		}
	}
	return true
}

// safeDocument rejects secret field names and URLs that can carry a credential.
func safeDocument(value any) bool { return safeValue(value, true) }

// safeText rejects secret field names, and does not read strings as URLs.
func safeText(value any) bool { return safeValue(value, false) }

func safeValue(value any, urls bool) bool {
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			if secretField(k) || !safeValue(child, urls) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !safeValue(child, urls) {
				return false
			}
		}
	case string:
		if urls && strings.Contains(v, "://") {
			u, err := url.Parse(v)
			if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return false
			}
		}
	}
	return true
}
