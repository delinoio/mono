// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var errSentinel = errors.New("invalid")

type color string

func (color) EnumValues() []string { return []string{"red", "blue"} }

type limits struct{ Budget int64 }

type item struct {
	Name  string
	Color color
	limits
}

type fixture struct {
	Items   []item
	Named   map[string]item
	Ranks   map[string]int
	At      time.Time
	Wait    time.Duration
	Raw     json.RawMessage
	Archive []byte
	Ratio   float64
	Enabled bool
	Count   *int64
	Tagged  string `json:"tagged,omitempty"`
	Hidden  string `json:"-"`
	private string
}

func problem(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || !errors.Is(err, errSentinel) || err.Error() != errSentinel.Error() {
		t.Fatalf("unexpected error %v", err)
	}
	return e
}

func TestDecodeLocatesProblem(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, field, message, hint string }{
		{`[]`, "", "Expected an object.", ""},
		{`{"Items":`, "", "The input is not valid JSON.", ""},
		{`{} {}`, "", "The input is not valid JSON.", ""},
		{`{"Item":[]}`, "/Item", "This field is unknown.", "Did you mean Items?"},
		{`{"Zzzzzzz":1}`, "/Zzzzzzz", "This field is unknown.", "Valid fields: Archive, At, Count, Enabled, Items, Named, Ranks, Ratio, Raw, Wait, tagged."},
		{`{"private":"x"}`, "/private", "This field is unknown.", ""},
		{`{"Hidden":"x"}`, "/Hidden", "This field is unknown.", ""},
		{`{"Items":[{"Name":"a"},{"Name":1}]}`, "/Items/1/Name", "Expected a string.", ""},
		{`{"items":[{"budget":"5"}]}`, "/Items/0/Budget", "Expected a whole number.", ""},
		{`{"Items":[{"Budget":1.5}]}`, "/Items/0/Budget", "Expected a whole number.", ""},
		{`{"Items":[{"Budget":9223372036854775808}]}`, "/Items/0/Budget", "This number is out of range.", ""},
		{`{"Named":{"a/b~c":{"Color":[]}}}`, "/Named/a~1b~0c/Color", "Expected a string.", ""},
		{`{"Named":[]}`, "/Named", "Expected an object.", ""},
		{`{"Items":{}}`, "/Items", "Expected an array.", ""},
		{`{"At":"tomorrow"}`, "/At", "Expected a date and time in RFC 3339 format, such as 2026-01-31T09:00:00Z.", ""},
		{`{"Archive":"%"}`, "/Archive", "Expected a base64 string.", ""},
		{`{"Ratio":"1"}`, "/Ratio", "Expected a number.", ""},
		{`{"Enabled":"yes"}`, "/Enabled", "Expected true or false.", ""},
		{`{"Wait":"1s"}`, "/Wait", "Expected a whole number.", ""},
	} {
		var out fixture
		e := problem(t, Decode(json.RawMessage(tc.input), &out, errSentinel))
		if e.Field != tc.field || e.Message != tc.message || tc.hint != "" && e.Hint != tc.hint {
			t.Errorf("%s: %+v", tc.input, e)
		}
	}
	for _, input := range []string{"", "{}", `{"items":null,"At":null,"Raw":{"any":[1]},"tagged":"x","Count":-1}`} {
		if err := Decode(json.RawMessage(input), &fixture{}, errSentinel); err != nil {
			t.Errorf("%q: %v", input, err)
		}
	}
	if err := DecodeLoose(json.RawMessage(`{"Other":1,"Items":[{"Other":2}]}`), &fixture{}, errSentinel); err != nil {
		t.Error(err)
	}
	if e := problem(t, DecodeLoose(json.RawMessage(`{"Other":1,"Ratio":true}`), &fixture{}, errSentinel)); e.Field != "/Ratio" {
		t.Error(e)
	}
}

// Any value can be a misplaced credential, even a field name.
func TestProblemsNeverRepeatValues(t *testing.T) {
	t.Parallel()
	const secret = "sk-9f8e7d6c5b4a"
	for _, input := range []string{
		`{"` + secret + `":1}`,
		`{"Items":[{"` + secret + `":1}]}`,
		`{"Items":["` + secret + `"]}`,
		`{"At":"` + secret + `"}`,
		`{"Ratio":"` + secret + `"}`,
		`{"Archive":"` + secret + `"}`,
		`{"Items":[{"Color":"` + secret + `"}]}`,
		`"` + secret + `"`,
		`{"Items":` + secret,
	} {
		e := problem(t, Notes{}.Check(json.RawMessage(input), Object{Type: reflect.TypeFor[fixture]()}, errSentinel))
		if text := e.Field + e.Message + e.Hint + e.Error(); strings.Contains(text, "9f8e") || e.Message == "" {
			t.Errorf("%s: %s", input, text)
		}
	}
	if got := Path("a\nb", strings.Repeat("x", 129), "ok"); got != "/*/*/ok" {
		t.Error(got)
	}
}

func TestCheckValues(t *testing.T) {
	t.Parallel()
	notes := Notes{Required: map[reflect.Type][]string{reflect.TypeFor[item](): {"Name"}}}
	object := Object{Type: reflect.TypeFor[fixture](), Fields: []string{"Items", "Ranks", "Count", "Named"}, Required: []string{"Items"}}
	for input, field := range map[string]string{
		`{}`:                                   "/Items",
		`{"Items":[]}`:                         "/Items",
		`{"Items":null}`:                       "/Items",
		`{"Items":[{}]}`:                       "/Items/0/Name",
		`{"Items":[{"Name":""}]}`:              "/Items/0/Name",
		`{"Items":[{"Name":"a","Color":"x"}]}`: "/Items/0/Color",
		`{"Items":[{"Name":"a","Budget":-1}]}`: "/Items/0/Budget",
		`{"Items":[{"Name":"a"}],"Count":-1}`:  "/Count",
		`{"Items":[{"Name":"a"}],"At":null}`:   "/At",
		`{"Items":[{"Name":"a"}],"Named":{"b":{"Name":"c","Budget":-1}}}`: "/Named/b/Budget",
	} {
		if e := problem(t, notes.Check(json.RawMessage(input), object, errSentinel)); e.Field != field {
			t.Errorf("%s: %+v", input, e)
		}
	}
	for _, input := range []string{`{"Items":[{"Name":"a","Color":"red"}]}`, `{"items":[{"name":"a","Color":""}],"Ranks":{"low":-1}}`} {
		if err := notes.Check(json.RawMessage(input), object, errSentinel); err != nil {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()
	notes := Notes{
		Required: map[reflect.Type][]string{reflect.TypeFor[item](): {"Name"}},
		Help:     map[string]string{"schema.limits.Budget": "Specific.", "Budget": "General.", "Name": "A name."},
	}
	got, err := json.Marshal(notes.JSON(Object{Type: reflect.TypeFor[fixture](), Fields: []string{"Items", "Ranks", "At", "Wait", "Raw", "Archive", "Count"}, Required: []string{"Items"}}))
	want := `{"additionalProperties":false,"properties":{` +
		`"Archive":{"contentEncoding":"base64","type":["string","null"]},` +
		`"At":{"format":"date-time","type":"string"},` +
		`"Count":{"minimum":0,"type":["integer","null"]},` +
		`"Items":{"items":{"additionalProperties":false,"properties":{"Budget":{"description":"Specific.","minimum":0,"type":"integer"},"Color":{"enum":["","red","blue"],"type":"string"},"Name":{"description":"A name.","minLength":1,"type":"string"}},"required":["Name"],"type":"object"},"minItems":1,"type":"array"},` +
		`"Ranks":{"additionalProperties":{"type":"integer"},"type":["object","null"]},` +
		`"Raw":{},` +
		`"Wait":{"description":"Duration in nanoseconds.","minimum":0,"type":"integer"}},"required":["Items"],"type":"object"}`
	if err != nil || string(got) != want {
		t.Fatalf("%s\n%v", got, err)
	}
}

func TestAtAndClosest(t *testing.T) {
	t.Parallel()
	inner := New(errors.New("inner"), "/Period", "message", "hint")
	if e := problem(t, At(errSentinel, "/Windows/0", inner)); e.Field != "/Windows/0/Period" || e.Message != "message" || e.Hint != "hint" {
		t.Error(e)
	}
	if e := problem(t, At(errSentinel, "/Windows", errors.New("plain private text"))); e.Field != "/Windows" || strings.Contains(e.Message, "private") {
		t.Error(e)
	}
	if At(errSentinel, "/x", nil) != nil {
		t.Error("created an error")
	}
	names := []string{"BaseURL", "Name", "Provider", "RequiresKey"}
	for name, want := range map[string]string{"baseUrl": "BaseURL", "Base_URL": "BaseURL", "Nmae": "Name", "ProviderName": "Provider", "requires_key": "RequiresKey", "Unrelated": "", "": "", strings.Repeat("Name", 100): ""} {
		if got := Closest(name, names); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
}
