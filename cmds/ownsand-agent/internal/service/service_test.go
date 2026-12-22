// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDefinitions(t *testing.T) {
	unit, err := SystemdUnit("/usr/local/bin/ownsand-agent", []string{"OWNSAND_AGENT_RUNTIME=firecracker"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart="/usr/local/bin/ownsand-agent" run`, "KillMode=control-group", "RestartPreventExitStatus=3", `Environment="OWNSAND_AGENT_RUNTIME=firecracker"`} {
		if !strings.Contains(unit, want) {
			t.Errorf("systemd unit lacks %q", want)
		}
	}
	plist, err := LaunchdDaemon("/usr/local/bin/ownsand-agent", []string{"A=<b>"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plist, "io.delino.ownsand-agent") || !strings.Contains(plist, "&lt;b&gt;") {
		t.Error("launchd plist")
	}
	if !strings.Contains(WindowsCommand(`C:\ownsand-agent.exe`), "sc.exe create ownsand-agent") {
		t.Error("windows command")
	}
}

type plistValueKind uint8

const (
	plistBoolean plistValueKind = iota + 1
	plistString
	plistArray
	plistDict
)

type plistValue struct {
	kind  plistValueKind
	text  string
	flag  bool
	array []plistValue
	dict  map[string]plistValue
}

func decodePlistValue(d *xml.Decoder, start xml.StartElement) (plistValue, error) {
	switch start.Name.Local {
	case "true", "false":
		// The plist DTD declares both Boolean elements EMPTY, so any text,
		// whitespace or child element before the matching end is invalid.
		tok, err := d.Token()
		if err != nil {
			return plistValue{}, err
		}
		if _, ok := tok.(xml.EndElement); !ok {
			return plistValue{}, fmt.Errorf("<%s> must be empty, found %T", start.Name.Local, tok)
		}
		return plistValue{kind: plistBoolean, flag: start.Name.Local == "true"}, nil
	case "string":
		var s string
		if err := d.DecodeElement(&s, &start); err != nil {
			return plistValue{}, err
		}
		return plistValue{kind: plistString, text: s}, nil
	case "array":
		v := plistValue{kind: plistArray}
		for {
			tok, err := d.Token()
			if err != nil {
				return plistValue{}, err
			}
			switch e := tok.(type) {
			case xml.StartElement:
				item, err := decodePlistValue(d, e)
				if err != nil {
					return plistValue{}, err
				}
				v.array = append(v.array, item)
			case xml.EndElement:
				return v, nil
			}
		}
	case "dict":
		v := plistValue{kind: plistDict, dict: map[string]plistValue{}}
		// The plist DTD requires every <key> to be followed by exactly one
		// value. haveKey is tracked apart from key because an empty-string key
		// is valid.
		key := ""
		haveKey := false
		for {
			tok, err := d.Token()
			if err != nil {
				return plistValue{}, err
			}
			switch e := tok.(type) {
			case xml.StartElement:
				if e.Name.Local == "key" {
					if haveKey {
						return plistValue{}, fmt.Errorf("<key> follows <key> %q before its value", key)
					}
					if err := d.DecodeElement(&key, &e); err != nil {
						return plistValue{}, err
					}
					haveKey = true
					continue
				}
				if !haveKey {
					return plistValue{}, fmt.Errorf("<%s> value has no preceding <key>", e.Name.Local)
				}
				item, err := decodePlistValue(d, e)
				if err != nil {
					return plistValue{}, err
				}
				v.dict[key] = item
				key, haveKey = "", false
			case xml.EndElement:
				if haveKey {
					return plistValue{}, fmt.Errorf("<key> %q has no value before the end of its <dict>", key)
				}
				return v, nil
			}
		}
	}
	return plistValue{}, fmt.Errorf("unsupported plist element %q", start.Name.Local)
}

// nextPlistToken skips XML whitespace and comments at document boundaries.
// The prologue can also contain the XML declaration and plist doctype.
func nextPlistToken(d *xml.Decoder, prologue bool) (xml.Token, error) {
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch e := tok.(type) {
		case xml.Comment:
			continue
		case xml.CharData:
			if strings.Trim(string(e), " \t\r\n") == "" {
				continue
			}
		case xml.ProcInst:
			if prologue && e.Target == "xml" {
				continue
			}
		case xml.Directive:
			if prologue && strings.HasPrefix(string(e), "DOCTYPE plist ") {
				continue
			}
		}
		return tok, nil
	}
}

func decodePlist(doc string) (map[string]plistValue, error) {
	d := xml.NewDecoder(strings.NewReader(doc))
	tok, err := nextPlistToken(d, true)
	if err != nil {
		return nil, fmt.Errorf("read plist root: %w", err)
	}
	root, ok := tok.(xml.StartElement)
	if !ok || root.Name != (xml.Name{Local: "plist"}) {
		return nil, errors.New("expected a plist root element")
	}

	tok, err = nextPlistToken(d, false)
	if err != nil {
		return nil, fmt.Errorf("read plist dictionary: %w", err)
	}
	dict, ok := tok.(xml.StartElement)
	if !ok || dict.Name != (xml.Name{Local: "dict"}) {
		return nil, errors.New("expected a dictionary inside the plist root")
	}
	value, err := decodePlistValue(d, dict)
	if err != nil {
		return nil, fmt.Errorf("decode plist dictionary: %w", err)
	}

	tok, err = nextPlistToken(d, false)
	if err != nil {
		return nil, fmt.Errorf("read plist root close: %w", err)
	}
	end, ok := tok.(xml.EndElement)
	if !ok || end.Name != root.Name {
		return nil, errors.New("expected the plist root to close after its dictionary")
	}
	_, err = nextPlistToken(d, false)
	if errors.Is(err, io.EOF) {
		return value.dict, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read after plist root: %w", err)
	}
	return nil, errors.New("unexpected content after the plist root")
}

func checkLaunchdRestartPolicy(plist map[string]plistValue) error {
	keepAlive := plist["KeepAlive"].dict
	successfulExit, ok := keepAlive["SuccessfulExit"]
	if len(keepAlive) != 1 || !ok {
		return fmt.Errorf("KeepAlive = %v, want only SuccessfulExit", keepAlive)
	}
	if successfulExit.kind != plistBoolean || successfulExit.flag {
		return errors.New("KeepAlive.SuccessfulExit must be Boolean false")
	}
	return nil
}

func TestLaunchdDaemonRunsWithLaunchdMarker(t *testing.T) {
	doc, err := LaunchdDaemon("/usr/local/bin/ownsand-agent", []string{"A=<b>"})
	if err != nil {
		t.Fatal(err)
	}
	plist, err := decodePlist(doc)
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	for _, a := range plist["ProgramArguments"].array {
		args = append(args, a.text)
	}
	want := []string{"/usr/local/bin/ownsand-agent", "run", "--service-manager", "launchd"}
	if strings.Join(args, "\n") != strings.Join(want, "\n") {
		t.Fatalf("ProgramArguments = %v, want %v", args, want)
	}
	if err := checkLaunchdRestartPolicy(plist); err != nil {
		t.Fatal(err)
	}
	if got := plist["EnvironmentVariables"].dict["A"].text; got != "<b>" {
		t.Fatalf("environment A = %q", got)
	}
	if runAtLoad := plist["RunAtLoad"]; runAtLoad.kind != plistBoolean || !runAtLoad.flag {
		t.Error("RunAtLoad must be Boolean true")
	}
}

func TestLaunchdDaemonRejectsInvalidPlist(t *testing.T) {
	doc, err := LaunchdDaemon("/usr/local/bin/ownsand-agent", []string{"A=<b>"})
	if err != nil {
		t.Fatal(err)
	}

	const successfulExitKey = "<key>SuccessfulExit</key>\n\t\t"
	const successfulExit = successfulExitKey + "<false/>"
	const runAtLoadKey = "<key>RunAtLoad</key>\n\t"
	const runAtLoad = runAtLoadKey + "<true/>"
	for _, tc := range []struct {
		name        string
		old         string
		replacement string
		decodeError bool
	}{
		{"string false", successfulExit, successfulExitKey + "<string>false</string>", false},
		{"Boolean true", successfulExit, successfulExitKey + "<true/>", false},
		{"missing SuccessfulExit", successfulExit, "", false},
		{"SuccessfulExit false with text", successfulExit, successfulExitKey + "<false>x</false>", true},
		{"SuccessfulExit false with whitespace", successfulExit, successfulExitKey + "<false> </false>", true},
		{"SuccessfulExit false with child", successfulExit, successfulExitKey + "<false><a/></false>", true},
		{"RunAtLoad true with text", runAtLoad, runAtLoadKey + "<true>x</true>", true},
		{"RunAtLoad true with whitespace", runAtLoad, runAtLoadKey + "<true> </true>", true},
		{"RunAtLoad true with child", runAtLoad, runAtLoadKey + "<true><a/></true>", true},
		{"missing plist close", "</plist>", "", true},
		{"mismatched plist close", "</plist>", "</wrong>", true},
		{"second root", "</plist>", "</plist>\n<dict/>", true},
		{"second dictionary", "</plist>", "<dict/>\n</plist>", true},
		{"trailing text", "</plist>", "</plist>\nextra", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			altered := strings.Replace(doc, tc.old, tc.replacement, 1)
			if altered == doc {
				t.Fatalf("renderer output has no %q to replace", tc.old)
			}
			plist, err := decodePlist(altered)
			if tc.decodeError {
				if err == nil {
					t.Fatal("decodePlist accepted an invalid document")
				}
				return
			}
			if err != nil {
				t.Fatalf("decodePlist rejected the policy test input: %v", err)
			}
			if err := checkLaunchdRestartPolicy(plist); err == nil {
				t.Fatal("restart policy accepted an invalid SuccessfulExit")
			}
		})
	}
}

// Every <key> in a plist dictionary is followed by exactly one value, so the
// decoder must not let a second key, a second value or a bare value overwrite
// or drop an entry silently.
func TestDecodePlistEnforcesKeyValuePairs(t *testing.T) {
	wrap := func(root string) string {
		return "<plist>" + root + "</plist>"
	}
	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"value without key", wrap("<dict><string>v</string></dict>")},
		{"second key before value", wrap("<dict><key>a</key><key>b</key><string>v</string></dict>")},
		{"second value after a pair", wrap("<dict><key>a</key><string>v</string><string>w</string></dict>")},
		{"close with pending key", wrap("<dict><key>a</key></dict>")},
		{"close with pending empty key", wrap("<dict><key></key></dict>")},
		{"nested value without key", wrap("<dict><key>a</key><dict><string>v</string></dict></dict>")},
		{"nested second key before value", wrap("<dict><key>a</key><dict><key>b</key><key>c</key><true/></dict></dict>")},
		{"nested second value after a pair", wrap("<dict><key>a</key><dict><key>b</key><true/><false/></dict></dict>")},
		{"nested close with pending key", wrap("<dict><key>a</key><dict><key>b</key></dict></dict>")},
		{"array element dict without key", wrap("<dict><key>a</key><array><dict><true/></dict></array></dict>")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if plist, err := decodePlist(tc.doc); err == nil {
				t.Fatalf("decodePlist accepted an unpaired dictionary: %v", plist)
			}
		})
	}

	empty, err := decodePlist(wrap("<dict/>"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty root dictionary = %v, %v", empty, err)
	}
	empty, err = decodePlist(wrap("<dict></dict>"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("explicitly closed empty root dictionary = %v, %v", empty, err)
	}
	plist, err := decodePlist(wrap("<dict><key></key><string>v</string><key>n</key><dict/></dict>"))
	if err != nil {
		t.Fatalf("decodePlist rejected an empty-string key paired with a value: %v", err)
	}
	if got := plist[""]; got.kind != plistString || got.text != "v" {
		t.Errorf("empty-string key value = %+v, want string v", got)
	}
	if got := plist["n"]; got.kind != plistDict || len(got.dict) != 0 {
		t.Errorf("nested empty dictionary = %+v", got)
	}
}

func TestLaunchdPlistAcceptsEmptyBooleanForms(t *testing.T) {
	doc, err := LaunchdDaemon("/usr/local/bin/ownsand-agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	altered := strings.Replace(doc, "<false/>", "<false></false>", 1)
	altered = strings.Replace(altered, "<true/>", "<true></true>", 1)
	if altered == doc {
		t.Fatal("renderer output has no Boolean to replace")
	}
	plist, err := decodePlist(altered)
	if err != nil {
		t.Fatalf("decodePlist rejected explicit empty Booleans: %v", err)
	}
	if err := checkLaunchdRestartPolicy(plist); err != nil {
		t.Fatal(err)
	}
	if runAtLoad := plist["RunAtLoad"]; runAtLoad.kind != plistBoolean || !runAtLoad.flag {
		t.Error("RunAtLoad must be Boolean true")
	}
}

// A carriage return must reach launchd as written: a literal CR or CRLF in
// the XML text is normalized to LF by a parser, so the plist writes &#13;.
func TestLaunchdDaemonRoundTripsLineBreaksAndSpecials(t *testing.T) {
	values := []string{
		"plain",
		"cr\rlf",
		"crlf\r\nend",
		"lf\nend",
		"tab\tend",
		"\r",
		"\r\n\r\n",
		`a&b<c>d"e'f&amp;g`,
		"unicode \u00e9\u4e16\U0001F600 \uFFFD \uD7FF\uE000",
	}
	for _, v := range values {
		exe := "/opt/dir " + v + "/ownsand-agent"
		doc, err := LaunchdDaemon(exe, []string{"K" + v + "=" + v})
		if err != nil {
			t.Fatalf("LaunchdDaemon(%q): %v", v, err)
		}
		if strings.Contains(doc, "\r") {
			t.Errorf("plist contains a literal CR for %q:\n%q", v, doc)
		}
		plist, err := decodePlist(doc)
		if err != nil {
			t.Fatalf("decodePlist for %q: %v", v, err)
		}
		if got := plist["ProgramArguments"].array[0].text; got != exe {
			t.Errorf("executable round trip = %q, want %q", got, exe)
		}
		if got, ok := plist["EnvironmentVariables"].dict["K"+v]; !ok || got.text != v {
			t.Errorf("environment round trip = %q (present %v), want %q", got.text, ok, v)
		}
	}
}

func TestLaunchdDaemonRejectsTextXMLCannotRepresent(t *testing.T) {
	bad := map[string]string{
		"nul":             "a\x00b",
		"bell":            "a\x07b",
		"escape":          "a\x1bb",
		"unit separator":  "a\x1fb",
		"U+FFFE":          "a\ufffeb",
		"U+FFFF":          "a\uffffb",
		"invalid UTF-8":   "a\xffb",
		"truncated UTF-8": "a\xe4\xb8",
		"surrogate half":  "a\xed\xa0\x80b",
		"overlong NUL":    "a\xc0\x80b",
	}
	for name, v := range bad {
		if doc, err := LaunchdDaemon("/usr/bin/ownsand-agent"+v, nil); err == nil || doc != "" {
			t.Errorf("%s in the executable: doc %q, err %v, want an error", name, doc, err)
		}
		if doc, err := LaunchdDaemon("/usr/bin/ownsand-agent", []string{"K=" + v}); err == nil || doc != "" {
			t.Errorf("%s in an environment value: doc %q, err %v, want an error", name, doc, err)
		}
		if doc, err := LaunchdDaemon("/usr/bin/ownsand-agent", []string{"K" + v + "=x"}); err == nil || doc != "" {
			t.Errorf("%s in an environment name: doc %q, err %v, want an error", name, doc, err)
		}
	}
	_, err := LaunchdDaemon("/usr/bin/ownsand-agent", []string{"NAME=a\x01b"})
	if err == nil || !strings.Contains(err.Error(), "NAME") || !strings.Contains(err.Error(), "U+0001") {
		t.Errorf("error %v does not name the variable and the character", err)
	}
}

func TestLaunchdExitCode(t *testing.T) {
	// With KeepAlive SuccessfulExit=false, launchd restarts the job after a
	// nonzero exit only. restarts is that predicate.
	for _, tc := range []struct {
		name     string
		code     int
		updated  bool
		want     int
		restarts bool
	}{
		{"installed update", 0, true, ExitLaunchdRestart, true},
		{"clean stop", 0, false, 0, false},
		{"not enrolled or removed", ExitNotEnrolled, false, 0, false},
		{"error", 1, false, 1, true},
		{"usage error", 2, false, 2, true},
	} {
		got := LaunchdExitCode(tc.code, tc.updated)
		if got != tc.want || (got != 0) != tc.restarts {
			t.Errorf("%s: LaunchdExitCode(%d, %v) = %d, want %d (restart %v)", tc.name, tc.code, tc.updated, got, tc.want, tc.restarts)
		}
	}
	if ExitLaunchdRestart == 0 || ExitLaunchdRestart == ExitNotEnrolled {
		t.Errorf("ExitLaunchdRestart = %d must be a nonzero code that differs from ExitNotEnrolled", ExitLaunchdRestart)
	}
}

func TestWindowsExitStatus(t *testing.T) {
	// With failure actions and the non-crash failure flag, the service
	// control manager restarts the service after a nonzero exit status only.
	for _, tc := range []struct {
		name          string
		code          int
		updated, stop bool
		specific      bool
		exit          uint32
	}{
		{"installed update", 0, true, false, true, ExitWindowsRestart},
		{"error", 1, false, false, true, 1},
		{"usage error", 2, false, false, true, 2},
		{"not enrolled or removed", ExitNotEnrolled, false, false, false, 0},
		{"clean stop", 0, false, false, false, 0},
		{"stop request after an error", 1, false, true, false, 0},
		{"stop request after an update", 0, true, true, false, 0},
	} {
		specific, exit := WindowsExitStatus(tc.code, tc.updated, tc.stop)
		if specific != tc.specific || exit != tc.exit {
			t.Errorf("%s: WindowsExitStatus(%d, %v, %v) = (%v, %d), want (%v, %d)", tc.name, tc.code, tc.updated, tc.stop, specific, exit, tc.specific, tc.exit)
		}
	}
	if ExitWindowsRestart == 0 || ExitWindowsRestart == ExitNotEnrolled {
		t.Errorf("ExitWindowsRestart = %d must be a nonzero code that differs from ExitNotEnrolled", ExitWindowsRestart)
	}
}

func TestWindowsDefinitionWithoutEnvironmentPrintsTheRecoveryCommands(t *testing.T) {
	source := `C:\Downloads\ownsand-agent.exe`
	exe := `C:\Program Files\OwnSand Agent\ownsand-service.exe`
	def, err := WindowsDefinition(source, exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(def, "\n"), "\n")
	want := []string{
		`"C:\Downloads\ownsand-agent.exe" service prepare`,
		WindowsCommand(exe),
		"sc.exe failure ownsand-agent reset= 86400 actions= restart/5000",
		"sc.exe failureflag ownsand-agent 1",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("WindowsDefinition() lines = %q, want %q", lines, want)
	}
	if empty, err := WindowsDefinition(source, exe, []string{}); err != nil || strings.Contains(empty, "reg.exe") {
		t.Fatal("an empty environment must not print a reg.exe command")
	}
}

func TestWindowsDefinitionPrintsTheEnvironmentCommand(t *testing.T) {
	env := []string{"OWNSAND_AGENT_LOG_LEVEL=debug", `OWNSAND_AGENT_STATE_DIR=D:\ownsand test\`}
	def, err := WindowsDefinition(`C:\a.exe`, `C:\launcher.exe`, env)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(def, "\n"), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[1], "sc.exe create ownsand-agent") ||
		!strings.HasPrefix(lines[2], "sc.exe failure ownsand-agent") || !strings.HasPrefix(lines[3], "sc.exe failureflag ownsand-agent") {
		t.Fatalf("definition lines = %q", lines)
	}
	// The trailing backslash in front of the closing quote is doubled, and
	// `#` is the first separator that no entry contains.
	want := `reg.exe add "HKLM\SYSTEM\CurrentControlSet\Services\ownsand-agent" /v Environment /t REG_MULTI_SZ /s "#" /d "OWNSAND_AGENT_LOG_LEVEL=debug#OWNSAND_AGENT_STATE_DIR=D:\ownsand test\\" /f`
	if lines[4] != want {
		t.Fatalf("reg command:\n got %s\nwant %s", lines[4], want)
	}
}

func TestWindowsEnvironmentCommandAvoidsSeparatorsInValues(t *testing.T) {
	// `\0` in a value must not be read as the default separator, and a
	// separator character inside a value must not be chosen.
	cmd, err := WindowsEnvironmentCommand([]string{`A=D:\0data#x`, `B=q r`})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `/s "~"`) {
		t.Errorf("separator must skip # (in a value): %s", cmd)
	}
	if !strings.Contains(cmd, `/d "A=D:\0data#x~B=q r"`) {
		t.Errorf("data string quoting: %s", cmd)
	}
	if got, err := WindowsEnvironmentCommand(nil); got != "" || err != nil {
		t.Errorf("empty environment: %q, %v", got, err)
	}
}

func TestWindowsEnvironmentCommandErrorsWithoutAFreeSeparator(t *testing.T) {
	all := "A=" + windowsSeparators
	if _, err := WindowsEnvironmentCommand([]string{all}); err == nil {
		t.Fatal("expected an error when every separator occurs in a value")
	}
	out, err := WindowsDefinition(`C:\a.exe`, `C:\launcher.exe`, []string{all})
	if err == nil || !strings.Contains(err.Error(), "no reg.exe separator") || !strings.Contains(err.Error(), "service install") {
		t.Fatalf("WindowsDefinition() error = %v, want the separator error that names service install", err)
	}
	if out != "" {
		t.Fatalf("definition must be empty on error, got %q", out)
	}
}

func TestWindowsDefinitionRejectsPercentSigns(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want []string
	}{
		{"delimited variable", []string{`OWNSAND_AGENT_STATE_DIR=D:\%TEMP%\state`}, []string{"OWNSAND_AGENT_STATE_DIR"}},
		{"percent signs across entries", []string{"A=x%", "B=ok", "C=%y"}, []string{"A", "C"}},
		{"substring form", []string{`A=%PATH:a=b%`}, []string{"A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := WindowsDefinition(`C:\a.exe`, `C:\launcher.exe`, tc.env)
			if err == nil {
				t.Fatalf("WindowsDefinition() = %q, want an error", out)
			}
			if out != "" {
				t.Fatalf("definition must be empty on error, got %q", out)
			}
			msg := err.Error()
			if !strings.Contains(msg, "service install") || !strings.Contains(msg, "percent") {
				t.Fatalf("error = %q, want a percent sign error that names service install", msg)
			}
			for _, name := range tc.want {
				if !strings.Contains(msg, name) {
					t.Errorf("error = %q, want it to name %s", msg, name)
				}
			}
			for _, entry := range tc.env {
				_, value, _ := strings.Cut(entry, "=")
				if strings.Contains(msg, value) {
					t.Errorf("error = %q must not contain the value %q", msg, value)
				}
			}
			if _, err := WindowsEnvironmentCommand(tc.env); err == nil {
				t.Error("WindowsEnvironmentCommand() must reject the same environment")
			}
		})
	}
}

func TestWindowsDefinitionRejectsPercentSignsInPaths(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   string
		launcher string
		role     string
	}{
		{"delimited variable in the source", `C:\%TEMP%\ownsand-agent.exe`, `C:\launcher.exe`, "source"},
		{"delimited variable in the launcher", `C:\a.exe`, `C:\%ProgramFiles%\launcher.exe`, "launcher"},
		{"two literal percent signs", `C:\100%\50%\a.exe`, `C:\launcher.exe`, "source"},
		{"substring form in the launcher", `C:\a.exe`, `C:\%PATH:a=b%\launcher.exe`, "launcher"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := WindowsDefinition(tc.source, tc.launcher, nil)
			if err == nil {
				t.Fatalf("WindowsDefinition() = %q, want an error", out)
			}
			if out != "" {
				t.Fatalf("definition must be empty on error, got %q", out)
			}
			msg := err.Error()
			if !strings.Contains(msg, "percent") || !strings.Contains(msg, tc.role) || !strings.Contains(msg, "service install") {
				t.Fatalf("error = %q, want a percent sign error for the %s path that names service install", msg, tc.role)
			}
			for _, path := range []string{tc.source, tc.launcher} {
				if strings.Contains(msg, path) {
					t.Errorf("error = %q must not contain the path %q", msg, path)
				}
			}
		})
	}
}

func TestWindowsDefinitionKeepsASinglePercentSignInPaths(t *testing.T) {
	// One percent sign per command line cannot delimit a variable name, so the
	// shell keeps it and the printed commands carry the paths unchanged. The
	// source and the launcher are on separate command lines.
	source, launcher := `C:\100% agent\a.exe`, `C:\50% launcher\l.exe`
	def, err := WindowsDefinition(source, launcher, nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(def, "\n"), "\n")
	if lines[0] != `"`+source+`" service prepare` || lines[1] != WindowsCommand(launcher) {
		t.Fatalf("definition lines = %q", lines)
	}
}

func TestWindowsDefinitionKeepsASinglePercentSign(t *testing.T) {
	// One percent sign cannot delimit a variable name, so the shell keeps it.
	def, err := WindowsDefinition(`C:\a.exe`, `C:\launcher.exe`, []string{`A=D:\100% done`, "B=plain"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, `/d "A=D:\100% done#B=plain"`) {
		t.Fatalf("definition = %q", def)
	}
}

func TestWindowsDefinitionRejectsValuesThatCommandPromptChanges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		env    []string
		reason string
		want   []string
	}{
		{"balanced quotes", []string{`A=D:\a "b" c`, "B=ok"}, "double quotes", []string{"A"}},
		{"quote before a metacharacter", []string{`A=D:\a"&b`}, "double quotes", []string{"A"}},
		{"delayed variable", []string{`A=D:\!TEMP!\state`}, "exclamation", []string{"A"}},
		{"exclamation marks across entries", []string{"A=x!", "B=ok", "C=!y"}, "exclamation", []string{"A", "C"}},
		{"exclamation mark and caret", []string{`A=D:\a^b`, `C=D:\c!`}, "exclamation", []string{"A", "C"}},
		{"line feed", []string{"A=first\nsecond"}, "control", []string{"A"}},
		{"carriage return", []string{"A=first\rsecond"}, "control", []string{"A"}},
		{"tab", []string{"A=first\tsecond"}, "control", []string{"A"}},
		{"end of file character", []string{"A=first\x1asecond"}, "control", []string{"A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := WindowsDefinition(`C:\a.exe`, `C:\launcher.exe`, tc.env)
			if err == nil {
				t.Fatalf("WindowsDefinition() = %q, want an error", out)
			}
			if out != "" {
				t.Fatalf("definition must be empty on error, got %q", out)
			}
			msg := err.Error()
			if !strings.Contains(msg, "service install") || !strings.Contains(msg, tc.reason) {
				t.Fatalf("error = %q, want a %s error that names service install", msg, tc.reason)
			}
			if !strings.Contains(msg, "("+strings.Join(tc.want, ", ")+")") {
				t.Errorf("error = %q, want it to name %v", msg, tc.want)
			}
			for _, entry := range tc.env {
				_, value, _ := strings.Cut(entry, "=")
				if value != "ok" && strings.Contains(msg, value) {
					t.Errorf("error = %q must not contain the value %q", msg, value)
				}
			}
		})
	}
}

func TestWindowsEnvironmentCommandKeepsASingleExclamationMark(t *testing.T) {
	// One `!` without a `^` stays literal with and without delayed expansion.
	cmd, err := WindowsEnvironmentCommand([]string{`A=D:\wow!`, "B=plain"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `/s "#" /d "A=D:\wow!#B=plain"`) {
		t.Fatalf("command = %s", cmd)
	}
}

func TestWindowsEnvironmentCommandSeparatorSurvivesDelayedExpansion(t *testing.T) {
	// `!` is never a separator, and `^` is not one next to a `!`.
	cmd, err := WindowsEnvironmentCommand([]string{"A=#~|@$*?;:!", "B=x"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `/s "&"`) {
		t.Fatalf("command = %s", cmd)
	}
	if cmd, err = WindowsEnvironmentCommand([]string{"A=#~|@$*?;:", "B=x"}); err != nil || !strings.Contains(cmd, `/s "^"`) {
		t.Fatalf("command = %s, %v", cmd, err)
	}
}

func TestInstallWindowsRecovery(t *testing.T) {
	boom := errors.New("boom")
	ok := func() error { return nil }
	fail := func() error { return boom }
	run := func(setActions, setFlag func() error, removeErr error) (error, int, int) {
		flagCalls, removed := 0, 0
		err := InstallWindowsRecovery(setActions,
			func() error { flagCalls++; return setFlag() },
			func() error { removed++; return removeErr })
		return err, flagCalls, removed
	}
	if err, flags, removed := run(ok, ok, nil); err != nil || flags != 1 || removed != 0 {
		t.Fatalf("success: err=%v flag calls=%d removed=%d", err, flags, removed)
	}
	err, flags, removed := run(fail, ok, nil)
	if !errors.Is(err, boom) || flags != 0 || removed != 1 || !strings.Contains(err.Error(), "the new service was removed") {
		t.Fatalf("actions failure: err=%v flag calls=%d removed=%d", err, flags, removed)
	}
	err, flags, removed = run(ok, fail, nil)
	if !errors.Is(err, boom) || flags != 1 || removed != 1 {
		t.Fatalf("flag failure: err=%v flag calls=%d removed=%d", err, flags, removed)
	}
	if err, _, _ := run(ok, fail, errors.New("rm")); err == nil || !strings.Contains(err.Error(), "removing the new service also failed") {
		t.Fatalf("remove failure: err=%v", err)
	}
}

func TestInstallWindowsEnvironment(t *testing.T) {
	env := []string{"OWNSAND_AGENT_STATE_DIR=D:\\secret-value"}
	t.Run("no entries touch nothing", func(t *testing.T) {
		err := InstallWindowsEnvironment(nil,
			func([]string) error { t.Fatal("setEnv called"); return nil },
			func() error { t.Fatal("remove called"); return nil })
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("writes the entries and keeps the service", func(t *testing.T) {
		var got []string
		err := InstallWindowsEnvironment(env,
			func(e []string) error { got = e; return nil },
			func() error { t.Fatal("remove called"); return nil })
		if err != nil || strings.Join(got, "\n") != strings.Join(env, "\n") {
			t.Fatalf("err=%v got=%v", err, got)
		}
	})
	t.Run("a write failure removes the service and hides the values", func(t *testing.T) {
		removed := false
		err := InstallWindowsEnvironment(env,
			func([]string) error { return errors.New("access denied") },
			func() error { removed = true; return nil })
		if err == nil || !removed {
			t.Fatalf("err=%v removed=%v", err, removed)
		}
		if !strings.Contains(err.Error(), "access denied") || strings.Contains(err.Error(), "secret-value") {
			t.Fatalf("error text: %v", err)
		}
	})
	t.Run("a failed removal is reported too", func(t *testing.T) {
		err := InstallWindowsEnvironment(env,
			func([]string) error { return errors.New("access denied") },
			func() error { return errors.New("delete denied") })
		if err == nil || !strings.Contains(err.Error(), "access denied") || !strings.Contains(err.Error(), "delete denied") {
			t.Fatalf("error text: %v", err)
		}
	})
}

// decodeSystemdWord decodes one double-quoted systemd word that starts at the
// beginning of s and returns the text after the closing quote. It follows the
// rules of systemd.syntax(7) for the escapes that strconv.Quote writes, then
// expands specifiers like systemd does: %% is a literal percent sign and any
// other %X is an unresolved specifier, which makes systemd drop the
// assignment. A $ stays literal: systemd substitutes no variables in
// Environment= values or in the executable of ExecStart=.
func decodeSystemdWord(s string) (string, string, error) {
	if !strings.HasPrefix(s, `"`) {
		return "", "", fmt.Errorf("word %q does not start with a quote", s)
	}
	// Unquote the C-style escapes first; the quoted text ends at the first
	// unescaped quote.
	end := -1
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			end = i
			break
		}
	}
	if end < 0 {
		return "", "", fmt.Errorf("word %q has no closing quote", s)
	}
	raw, err := strconv.Unquote(s[:end+1])
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '%':
			if i+1 >= len(raw) || raw[i+1] != '%' {
				return "", "", fmt.Errorf("unresolved specifier in %q", raw)
			}
			b.WriteByte('%')
			i++
		default:
			b.WriteByte(raw[i])
		}
	}
	return b.String(), s[end+1:], nil
}

func TestSystemdUnitEnvironmentQuotesSpecifiers(t *testing.T) {
	values := []string{
		"OWNSAND_AGENT_API_URL=https://h/a%20b",
		"A=100%",
		"B=%%",
		"C=%h/%t/%n",
		"D=%",
		"E=a b",
		`F=say "hi"`,
		`G=C:\data\%USERPROFILE%`,
		"H=line1\nline2\ttab\x01",
		"I=héllo 世界 😀",
		"J=$FOO ${BAR} $$",
		"K=",
	}
	unit, err := SystemdUnit("/usr/bin/ownsand-agent", values)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(unit, "\n") {
		rest, ok := strings.CutPrefix(line, "Environment=")
		if !ok {
			continue
		}
		v, tail, err := decodeSystemdWord(rest)
		if err != nil || tail != "" {
			t.Fatalf("Environment line %q: decoded %q, tail %q, err %v", line, v, tail, err)
		}
		got = append(got, v)
	}
	if len(got) != len(values) {
		t.Fatalf("decoded %d Environment lines, want %d:\n%s", len(got), len(values), unit)
	}
	for i, want := range values {
		if got[i] != want {
			t.Errorf("Environment line %d decodes to %q, want %q", i, got[i], want)
		}
		if !utf8.ValidString(got[i]) {
			t.Errorf("Environment line %d decodes to invalid UTF-8", i)
		}
	}
}

// systemd text is UTF-8 and strconv.Quote writes invalid UTF-8 as \xNN escapes
// that systemd decodes and then drops, so SystemdUnit rejects it instead of
// rendering a unit whose value differs from the input.
func TestSystemdUnitRejectsInvalidUTF8(t *testing.T) {
	bad := map[string]string{
		"invalid byte":    "a\xffb",
		"truncated UTF-8": "a\xe4\xb8",
		"surrogate half":  "a\xed\xa0\x80b",
		"overlong NUL":    "a\xc0\x80b",
	}
	for name, v := range bad {
		if unit, err := SystemdUnit("/usr/bin/ownsand-agent"+v, nil); err == nil || unit != "" {
			t.Errorf("%s in the executable: unit %q, err %v, want an error", name, unit, err)
		}
		unit, err := SystemdUnit("/usr/bin/ownsand-agent", []string{"A=ok", "OWNSAND_AGENT_STATE_DIR=/var/lib/" + v})
		if err == nil || unit != "" {
			t.Errorf("%s in an environment value: unit %q, err %v, want an error", name, unit, err)
		} else if !strings.Contains(err.Error(), "OWNSAND_AGENT_STATE_DIR") {
			t.Errorf("%s in an environment value: error %q does not name the variable", name, err)
		}
		if unit, err := SystemdUnit("/usr/bin/ownsand-agent", []string{"K" + v + "=x"}); err == nil || unit != "" {
			t.Errorf("%s in an environment name: unit %q, err %v, want an error", name, unit, err)
		}
	}
	// Valid multibyte text and the replacement character itself stay valid.
	if _, err := SystemdUnit("/opt/世界/agent", []string{"A=héllo \ufffd 😀"}); err != nil {
		t.Errorf("valid UTF-8 rejected: %v", err)
	}
}

func TestSystemdUnitEnvironmentWithoutPercentIsUnchanged(t *testing.T) {
	unit, err := SystemdUnit("/usr/bin/ownsand-agent", []string{"A=b c", `B=q"\`})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Environment=\"A=b c\"\n", "Environment=" + strconv.Quote(`B=q"\`) + "\n"} {
		if !strings.Contains(unit, want) {
			t.Errorf("systemd unit lacks %q:\n%s", want, unit)
		}
	}
}

func TestSystemdUnitExecStartQuotesExecutable(t *testing.T) {
	for _, exe := range []string{
		"/usr/local/bin/ownsand-agent",
		"/opt/OwnSand Agent/ownsand-agent",
		"/opt/100%/own sand/agent",
		"/opt/%h/agent",
		"/opt/$HOME/$$x/agent",
		`/opt/back\slash "q"/agent`,
		"/opt/-dash/@at/agent",
		"/opt/世界 é/agent",
	} {
		unit, err := SystemdUnit(exe, nil)
		if err != nil {
			t.Errorf("exe %q: %v", exe, err)
			continue
		}
		var line string
		for _, l := range strings.Split(unit, "\n") {
			if rest, ok := strings.CutPrefix(l, "ExecStart="); ok {
				line = rest
			}
		}
		word, tail, err := decodeSystemdWord(line)
		if err != nil {
			t.Errorf("exe %q: ExecStart=%s: %v", exe, line, err)
			continue
		}
		if word != exe {
			t.Errorf("exe %q: ExecStart executable decodes to %q", exe, word)
		}
		// The command line has exactly one more word, the argument run.
		if tail != " run" {
			t.Errorf("exe %q: ExecStart arguments are %q, want %q", exe, tail, " run")
		}
		for _, want := range []string{"Restart=always\n", "RestartSec=5\n", "KillMode=control-group\n", "StateDirectory=ownsand-agent\n", "StateDirectoryMode=0700\n"} {
			if !strings.Contains(unit, want) {
				t.Errorf("exe %q: systemd unit lacks %q", exe, want)
			}
		}
	}
}
