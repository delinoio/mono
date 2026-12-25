// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The documented defaults are string literals on purpose. They mirror the
// Default column of the Configuration table in
// docs/servers-accounts-api-foundation.md and must change together with it.
// Tests compare Load results with these literals, never with DefaultAddr,
// DefaultAudience or DefaultWebOrigin, so that a change to one of those
// constants without a documentation change fails a test.
const (
	documentedAddr          = "127.0.0.1:18100"
	documentedLogLevel      = "info"
	documentedLogtoAudience = "https://accounts.api.delino.io"
	documentedWebOrigin     = "https://accounts.delino.io"
)

// requiredValues are valid values of every required variable. lookupFrom
// adds them so that a test only names the variables it checks.
var requiredValues = map[string]string{
	EnvDatabaseURL:             "postgres://accounts@127.0.0.1:5432/accounts",
	EnvLogtoIssuer:             "https://tenant.logto.app/oidc",
	EnvLogtoManagementEndpoint: "https://tenant.logto.app",
	EnvLogtoM2MClientID:        "m2m-client",
	EnvLogtoM2MClientSecret:    "m2m-secret",
	EnvResendAPIKey:            "re_test",
	EnvEmailFrom:               "Delino <billing@delino.io>",
	EnvPaddleEnvironment:       "sandbox",
	EnvPaddleAPIKey:            "pdl_sdbx_apikey_test",
	EnvPaddleWebhookSecret:     "pdl_ntfset_test",
	EnvPaddlePriceID:           "pri_01aaaaaaaaaaaaaaaaaaaaaaaa",
	EnvPaddleTopUpProductID:    "pro_01bbbbbbbbbbbbbbbbbbbbbbbb",
}

// lookupFrom returns a lookup over values on top of requiredValues. A value
// in values replaces the required value; use rawLookup to leave one unset.
func lookupFrom(values map[string]string) func(string) (string, bool) {
	merged := map[string]string{}
	for name, value := range requiredValues {
		merged[name] = value
	}
	for name, value := range values {
		merged[name] = value
	}
	return rawLookup(merged)
}

func rawLookup(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{EnvAddr: "  ", EnvLogLevel: ""}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != documentedAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, documentedAddr)
	}
	if string(cfg.LogLevel) != documentedLogLevel {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, documentedLogLevel)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{EnvAddr: "0.0.0.0:9000", EnvLogLevel: "DEBUG"}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != "0.0.0.0:9000" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "0.0.0.0:9000")
	}
	if cfg.LogLevel != LogLevelDebug {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, LogLevelDebug)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"missing port":   {EnvAddr: "127.0.0.1"},
		"port too large": {EnvAddr: "127.0.0.1:70000"},
		"named port":     {EnvAddr: "127.0.0.1:http"},
		"unknown level":  {EnvLogLevel: "verbose"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(lookupFrom(values)); err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
		})
	}
}

func TestLoadRejectsInvalidAddrHost(t *testing.T) {
	for name, tc := range map[string]struct{ addr, host string }{
		"space in host":        {"not a host:8100", "not a host"},
		"userinfo":             {"user@127.0.0.1:8100", "user@127.0.0.1"},
		"path":                 {"127.0.0.1/path:8100", "127.0.0.1/path"},
		"trailing space":       {"127.0.0.1 :8100", "127.0.0.1 "},
		"empty label":          {"127..0.1:8100", "127..0.1"},
		"leading hyphen":       {"-bad.example.com:8100", "-bad.example.com"},
		"trailing hyphen":      {"bad-.example.com:8100", "bad-.example.com"},
		"underscore":           {"bad_host:8100", "bad_host"},
		"non-ASCII":            {"höst:8100", "höst"},
		"only a dot":           {".:8100", "."},
		"label too long":       {strings.Repeat("a", 64) + ":8100", strings.Repeat("a", 64)},
		"hostname too long":    {strings.Repeat("a.", 127) + "a:8100", strings.Repeat("a.", 127) + "a"},
		"bad IPv6 in brackets": {"[::1%]:8100", "::1%"},
		"invalid IPv4 octet":   {"256.0.0.1:8100", "256.0.0.1"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvAddr: tc.addr}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.HasPrefix(err.Error(), EnvAddr+" host ") {
				t.Errorf("error = %q, want prefix %q", err, EnvAddr+" host ")
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.host)) {
				t.Errorf("error = %q, want it to name host %q", err, tc.host)
			}
		})
	}
}

func TestLoadAcceptsValidAddrHost(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:8100",
		"0.0.0.0:9000",
		":8100",
		"[::1]:8100",
		"[::]:8100",
		"[fe80::1%lo0]:8100",
		"localhost:8100",
		"example.com:8100",
		"example.com.:8100",
		"my-host.internal:0",
		"A1.b2.C3:65535",
		strings.Repeat("a", 63) + ":8100",
	} {
		t.Run(addr, func(t *testing.T) {
			cfg, err := Load(lookupFrom(map[string]string{EnvAddr: addr}))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Addr != addr {
				t.Errorf("Addr = %q, want %q", cfg.Addr, addr)
			}
		})
	}
}

func TestLoadKeepsExistingAddrMessages(t *testing.T) {
	for addr, want := range map[string]string{
		"127.0.0.1":       "ADDR must be a host:port address",
		":70000":          "ADDR port must be a number from 0 to 65535",
		":http":           "ADDR port must be a number from 0 to 65535",
		"not a host:http": "ADDR port must be a number from 0 to 65535",
	} {
		t.Run(addr, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvAddr: addr}))
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Load() error = %v, want prefix %q", err, want)
			}
		})
	}
}

func TestSlogLevel(t *testing.T) {
	for level, want := range map[LogLevel]string{
		LogLevelDebug: "DEBUG",
		LogLevelInfo:  "INFO",
		LogLevelWarn:  "WARN",
		LogLevelError: "ERROR",
	} {
		if got := level.SlogLevel().String(); got != want {
			t.Errorf("%q.SlogLevel() = %s, want %s", level, got, want)
		}
	}
}

// unicodeWhiteSpace lists Unicode white space characters that
// strings.TrimSpace removes but that are not ASCII white space.
var unicodeWhiteSpace = map[string]string{
	"U+00A0": " ",
	"U+0085": "\u0085",
	"U+1680": " ",
	"U+2000": " ",
	"U+200A": " ",
	"U+2028": " ",
	"U+2029": " ",
	"U+202F": " ",
	"U+205F": " ",
	"U+3000": "　",
}

// requireErrorOmitsValue fails when err formats value into its message. It
// checks the raw value, the value without ASCII padding, and the quoted
// forms that strconv.Quote and the %q verb produce, with and without the
// surrounding quotes (for example "\u00a0" and \u00a0). Marker substring
// checks cannot see a value that is only white space, because the value
// has no visible marker and %q renders it as an escape sequence.
func requireErrorOmitsValue(t *testing.T, err error, value string) {
	t.Helper()
	quoted := strconv.Quote(value)
	forbidden := map[string]string{
		"raw value":                   value,
		"value without ASCII pad":     strings.Trim(value, " \t\r\n\v\f"),
		"strconv.Quote form":          quoted,
		"%q form":                     fmt.Sprintf("%q", value),
		"strconv.Quote form unquoted": strings.Trim(quoted, `"`),
	}
	for form, needle := range forbidden {
		// An empty needle matches every message, so it proves nothing.
		if needle == "" {
			continue
		}
		if strings.Contains(err.Error(), needle) {
			t.Errorf("error = %q, must not contain the %s %q", err, form, needle)
		}
	}
}

func TestLoadRejectsUnicodeWhiteSpaceAddr(t *testing.T) {
	values := map[string]string{
		"U+3000 before address":    "　127.0.0.1:9000",
		"U+00A0 after address":     "127.0.0.1:9000 ",
		"ASCII space then U+00A0":  "  ",
		"U+00A0 before port":       " :8100",
		"U+00A0 around ASCII pads": "  127.0.0.1:9000  ",
	}
	for name, value := range unicodeWhiteSpace {
		values[name+" only"] = value
	}
	for name, addr := range values {
		t.Run(name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvAddr: addr}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), EnvAddr) {
				t.Errorf("error = %q, want it to name %s", err, EnvAddr)
			}
		})
	}
}

func TestLoadRejectsUnicodeWhiteSpaceLogLevel(t *testing.T) {
	values := map[string]string{
		"U+00A0 only":            " ",
		"U+3000 only":            "　",
		"U+00A0 before level":    " debug",
		"U+00A0 after level":     "debug ",
		"U+2028 before level":    " info",
		"ASCII and U+00A0 mixed": "   ",
	}
	for name, level := range values {
		t.Run(name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvLogLevel: level}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), EnvLogLevel) {
				t.Errorf("error = %q, want it to name %s", err, EnvLogLevel)
			}
		})
	}
}

func TestLoadDefaultsForEveryASCIIWhiteSpace(t *testing.T) {
	for name, value := range map[string]string{
		"space":           " ",
		"tab":             "\t",
		"carriage return": "\r",
		"line feed":       "\n",
		"vertical tab":    "\v",
		"form feed":       "\f",
		"all six":         " \t\r\n\v\f",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(lookupFrom(map[string]string{EnvAddr: value, EnvLogLevel: value}))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Addr != documentedAddr {
				t.Errorf("Addr = %q, want %q", cfg.Addr, documentedAddr)
			}
			if string(cfg.LogLevel) != documentedLogLevel {
				t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, documentedLogLevel)
			}
		})
	}
}

func TestLoadTrimsASCIIPadding(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvAddr:     " \t127.0.0.1:9000\r\n\v\f ",
		EnvLogLevel: " debug ",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr != "127.0.0.1:9000" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9000")
	}
	if cfg.LogLevel != LogLevelDebug {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, LogLevelDebug)
	}
}

func TestLoadRejectsNonASCIILogLevelThatFoldsToLevelName(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		want  string
	}{
		"U+0130 then NFO":             {value: "İNFO", want: "İNFO"},
		"U+0130 then nfo":             {value: "İnfo", want: "İnfo"},
		"U+0130 with ASCII padding":   {value: " İNFO ", want: "İNFO"},
		"U+212A (Kelvin sign) in nfo": {value: "KNFO", want: "KNFO"},
		"U+0131 (dotless i) nfo":      {value: "ınfo", want: "ınfo"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvLogLevel: tc.value}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			want := fmt.Sprintf("LOG_LEVEL must be one of debug, info, warn, error; got %q", tc.want)
			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
		})
	}
}

func TestLoadAcceptsASCIILogLevelInAnyCase(t *testing.T) {
	for value, want := range map[string]LogLevel{
		"DEBUG": LogLevelDebug,
		"WARN":  LogLevelWarn,
		"Error": LogLevelError,
		"INFO":  LogLevelInfo,
		"iNfO":  LogLevelInfo,
	} {
		t.Run(value, func(t *testing.T) {
			cfg, err := Load(lookupFrom(map[string]string{EnvLogLevel: value}))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.LogLevel != want {
				t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, want)
			}
		})
	}
}

func TestLoadBillingDefaults(t *testing.T) {
	cfg, err := Load(lookupFrom(nil))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.RunMigrations {
		t.Error("RunMigrations = false, want true")
	}
	if cfg.LogtoAudience != documentedLogtoAudience {
		t.Errorf("LogtoAudience = %q, want %q", cfg.LogtoAudience, documentedLogtoAudience)
	}
	if len(cfg.CORSOrigins) != 1 || cfg.CORSOrigins[0] != documentedWebOrigin {
		t.Errorf("CORSOrigins = %q, want [%q]", cfg.CORSOrigins, documentedWebOrigin)
	}
	if cfg.WebOrigin != documentedWebOrigin {
		t.Errorf("WebOrigin = %q, want %q", cfg.WebOrigin, documentedWebOrigin)
	}
	if cfg.DatabaseURL != requiredValues[EnvDatabaseURL] || cfg.LogtoM2MClientSecret != "m2m-secret" || cfg.ResendAPIKey != "re_test" {
		t.Errorf("required values were not loaded: %+v", cfg)
	}
}

func TestLoadDirectDatabaseURL(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{EnvDirectDatabaseURL: " \t"}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DirectDatabaseURL != "" {
		t.Errorf("DirectDatabaseURL = %q, want empty", cfg.DirectDatabaseURL)
	}

	const direct = "postgres://accounts@db.example:5432/accounts"
	cfg, err = Load(lookupFrom(map[string]string{
		EnvDatabaseURL:       "postgres://accounts@db.example:6432/accounts",
		EnvDirectDatabaseURL: " " + direct + "\n",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DatabaseURL != "postgres://accounts@db.example:6432/accounts" || cfg.DirectDatabaseURL != direct {
		t.Errorf("DatabaseURL = %q, DirectDatabaseURL = %q", cfg.DatabaseURL, cfg.DirectDatabaseURL)
	}
}

func TestLoadBillingOverrides(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvRunMigrations:           "false",
		EnvLogtoIssuer:             "\t https://tenant.example.test:443/oidc/ \r",
		EnvLogtoAudience:           "https://accounts.api.example",
		EnvLogtoManagementEndpoint: " http://127.0.0.1:8080/ ",
		EnvCORSOrigins:             " https://accounts.delino.io , http://127.0.0.1:13100,",
		EnvWebOrigin:               "http://127.0.0.1:13100",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.RunMigrations {
		t.Error("RunMigrations = true, want false")
	}
	if cfg.LogtoIssuer != "https://tenant.example.test:443/oidc" {
		t.Errorf("LogtoIssuer = %q", cfg.LogtoIssuer)
	}
	if cfg.LogtoManagementEndpoint != "http://127.0.0.1:8080" {
		t.Errorf("LogtoManagementEndpoint = %q", cfg.LogtoManagementEndpoint)
	}
	if cfg.LogtoAudience != "https://accounts.api.example" {
		t.Errorf("LogtoAudience = %q", cfg.LogtoAudience)
	}
	if strings.Join(cfg.CORSOrigins, " ") != "https://accounts.delino.io http://127.0.0.1:13100" {
		t.Errorf("CORSOrigins = %q", cfg.CORSOrigins)
	}
	if cfg.WebOrigin != "http://127.0.0.1:13100" {
		t.Errorf("WebOrigin = %q", cfg.WebOrigin)
	}
}

func TestLoadLogtoManagementResource(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{EnvLogtoManagementResource: " \t "}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.LogtoManagementResource != "" {
		t.Errorf("LogtoManagementResource = %q, want empty (the directory client derives <endpoint>/api)", cfg.LogtoManagementResource)
	}
	for _, value := range []string{"https://default.logto.app/api", "https://default.logto.app/api/"} {
		cfg, err := Load(lookupFrom(map[string]string{EnvLogtoManagementResource: " " + value + " "}))
		if err != nil {
			t.Fatalf("Load(%q) error = %v", value, err)
		}
		if cfg.LogtoManagementResource != value {
			t.Errorf("LogtoManagementResource = %q, want %q unchanged", cfg.LogtoManagementResource, value)
		}
	}
	for _, value := range []string{"default.logto.app/api", "ftp://default.logto.app/api", "https://:443/api", "https://default.logto.app/api?x=1", "https://default.logto.app:70000/api"} {
		_, err := Load(lookupFrom(map[string]string{EnvLogtoManagementResource: value}))
		if err == nil || err.Error() != EnvLogtoManagementResource+" must be an http or https URL" {
			t.Errorf("Load(%q) error = %v, want an invalid URL error that names the variable", value, err)
		}
	}
}

func TestLoadRequiresBillingValues(t *testing.T) {
	for name := range requiredValues {
		t.Run(name, func(t *testing.T) {
			values := map[string]string{}
			for n, v := range requiredValues {
				if n != name {
					values[n] = v
				}
			}
			_, err := Load(rawLookup(values))
			if err == nil || err.Error() != name+" is required" {
				t.Fatalf("Load() error = %v, want %q", err, name+" is required")
			}
			values[name] = " \t "
			if _, err := Load(rawLookup(values)); err == nil {
				t.Fatal("Load() accepted a value of only white space")
			}
		})
	}
}

func TestLoadRejectsInvalidBillingValues(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"run migrations":          {EnvRunMigrations: "yes please"},
		"issuer scheme":           {EnvLogtoIssuer: "ftp://tenant.logto.app/oidc"},
		"issuer query":            {EnvLogtoIssuer: "https://tenant.logto.app/oidc?x=1"},
		"management relative":     {EnvLogtoManagementEndpoint: "tenant.logto.app"},
		"cors path":               {EnvCORSOrigins: "https://accounts.delino.io/app"},
		"cors only commas":        {EnvCORSOrigins: ",,"},
		"cors fragment":           {EnvCORSOrigins: "https://accounts.delino.io#"},
		"web origin path":         {EnvWebOrigin: "https://accounts.delino.io/billing"},
		"email from not an email": {EnvEmailFrom: "billing"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(lookupFrom(values)); err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
		})
	}
}

func TestLoadRejectsInvalidURLAndOriginHosts(t *testing.T) {
	for name, tc := range map[string]struct{ env, value string }{
		"issuer https port only":             {EnvLogtoIssuer, "https://:443/oidc"},
		"issuer http port only":              {EnvLogtoIssuer, "http://:80"},
		"management port only":               {EnvLogtoManagementEndpoint, "https://:443"},
		"issuer no-break space":              {EnvLogtoIssuer, "https://tenant\u00a0.example.test/oidc"},
		"issuer ideographic space":           {EnvLogtoIssuer, "https://tenant\u3000.example.test/oidc"},
		"issuer escaped space":               {EnvLogtoIssuer, "https://tenant%C2%A0.example.test/oidc"},
		"management no-break space":          {EnvLogtoManagementEndpoint, "https://tenant\u00a0.example.test"},
		"management ideographic space":       {EnvLogtoManagementEndpoint, "https://tenant\u3000.example.test"},
		"management escaped space":           {EnvLogtoManagementEndpoint, "https://tenant%C2%A0.example.test"},
		"management resource escaped space":  {EnvLogtoManagementResource, "https://tenant%C2%A0.example.test/api"},
		"issuer path no-break space":         {EnvLogtoIssuer, "https://tenant.example.test/oi\u00a0dc"},
		"issuer path ideographic space":      {EnvLogtoIssuer, "https://tenant.example.test/oi\u3000dc"},
		"management path no-break space":     {EnvLogtoManagementEndpoint, "https://tenant.example.test/ba\u00a0se"},
		"management path ideographic space":  {EnvLogtoManagementEndpoint, "https://tenant.example.test/ba\u3000se"},
		"resource path no-break space":       {EnvLogtoManagementResource, "https://tenant.example.test/ap\u00a0i"},
		"resource path ideographic space":    {EnvLogtoManagementResource, "https://tenant.example.test/ap\u3000i"},
		"cors port only":                     {EnvCORSOrigins, "https://:443"},
		"cors port only in a list":           {EnvCORSOrigins, "https://valid.example, https://:443"},
		"web origin port only":               {EnvWebOrigin, "https://:443"},
		"web origin http port only":          {EnvWebOrigin, "http://:80"},
		"cors empty bracketed address":       {EnvCORSOrigins, "http://[]:80"},
		"cors percent in host":               {EnvCORSOrigins, "https://exa%25mple.test"},
		"web origin percent in host":         {EnvWebOrigin, "https://exa%25mple.test"},
		"cors left angle bracket in host":    {EnvCORSOrigins, "https://ex<ample.test"},
		"cors right angle bracket in host":   {EnvCORSOrigins, "https://valid.example, https://ex>ample.test"},
		"web origin angle bracket in host":   {EnvWebOrigin, "https://ex>ample.test"},
		"web origin whitespace in host":      {EnvWebOrigin, "https://example.test\u00a0"},
		"cors whitespace after valid origin": {EnvCORSOrigins, "https://valid.example, https://exam\u3000ple.test"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{tc.env: tc.value}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tc.env) {
				t.Errorf("error %q does not name %s", err, tc.env)
			}
			if strings.Contains(err.Error(), ":443") || strings.Contains(err.Error(), ":80") {
				t.Errorf("error %q contains the value", err)
			}
			for _, value := range strings.Split(tc.value, ", ") {
				if strings.Contains(err.Error(), value) {
					t.Errorf("error %q contains the configured URL %q", err, value)
				}
			}
		})
	}
}

// TestLoadKeepsPathBasedLogtoURLs checks that the literal white space rule
// does not change a valid path-based URL: ASCII white space around the value
// and trailing slashes are removed, and a percent-encoded space in the path is
// kept as written.
func TestLoadKeepsPathBasedLogtoURLs(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvLogtoIssuer:             " \thttps://tenant.example.test/oidc/ \r",
		EnvLogtoManagementEndpoint: "https://tenant.example.test/base%C2%A0path//",
		EnvLogtoManagementResource: "https://tenant.example.test/api%C2%A0v1/",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := "https://tenant.example.test/oidc"; cfg.LogtoIssuer != want {
		t.Errorf("LogtoIssuer = %q, want %q", cfg.LogtoIssuer, want)
	}
	if want := "https://tenant.example.test/base%C2%A0path"; cfg.LogtoManagementEndpoint != want {
		t.Errorf("LogtoManagementEndpoint = %q, want %q", cfg.LogtoManagementEndpoint, want)
	}
	if want := "https://tenant.example.test/api%C2%A0v1/"; cfg.LogtoManagementResource != want {
		t.Errorf("LogtoManagementResource = %q, want %q", cfg.LogtoManagementResource, want)
	}
}

func TestLoadKeepsLoopbackAndIPv6Hosts(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvCORSOrigins: "http://127.0.0.1:13100,http://[::1]:80",
		EnvWebOrigin:   "http://[::1]:13100",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := []string{"http://127.0.0.1:13100", "http://[::1]"}; !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
	if cfg.WebOrigin != "http://[::1]:13100" {
		t.Errorf("WebOrigin = %q", cfg.WebOrigin)
	}
}

func TestLoadCanonicalizesOrigins(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvCORSOrigins: "HTTPS://Accounts.Delino.IO:443, http://Accounts.Delino.Localhost:80, https://accounts.delino.io:8443, http://localhost:443, https://[2001:DB8::1]:443, \tHTTPS://XN--BCHER-KVA.EXAMPLE:443 \r",
		EnvWebOrigin:   " \tHTTPS://XN--BCHER-KVA.EXAMPLE:443 \r",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []string{
		"https://accounts.delino.io",
		"http://accounts.delino.localhost",
		"https://accounts.delino.io:8443",
		"http://localhost:443",
		"https://[2001:db8::1]",
		"https://xn--bcher-kva.example",
	}
	if !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
	if want := "https://xn--bcher-kva.example"; cfg.WebOrigin != want {
		t.Errorf("WebOrigin = %q, want %q", cfg.WebOrigin, want)
	}
}

// TestLoadRejectsUnicodeHostOrigins checks that an origin with an
// internationalized host in its Unicode spelling stops the server at startup
// with Punycode guidance, for CORS_ORIGINS and WEB_ORIGIN alike, because a
// browser sends the Punycode form in the Origin header and the CORS middleware
// compares the header exactly. The Punycode spelling of the same host loads.
func TestLoadRejectsUnicodeHostOrigins(t *testing.T) {
	for _, origin := range []string{"https://b\u00fccher.example", "https://B\u00dcCHER.example:8443", "https://b%C3%BCcher.example"} {
		for _, name := range []string{EnvCORSOrigins, EnvWebOrigin} {
			env := map[string]string{EnvCORSOrigins: "https://accounts.delino.io", EnvWebOrigin: "https://accounts.delino.io"}
			env[name] = origin
			_, err := Load(lookupFrom(env))
			if err == nil {
				t.Errorf("%s=%q: Load() error = nil, want a Punycode error", name, origin)
				continue
			}
			if !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "Punycode") {
				t.Errorf("%s=%q: error %q does not name the setting and Punycode", name, origin, err)
			}
		}
	}
	// A Unicode entry among valid entries still stops the server.
	if _, err := Load(lookupFrom(map[string]string{EnvCORSOrigins: "https://accounts.delino.io,https://b\u00fccher.example"})); err == nil {
		t.Error("Load() error = nil for a Unicode origin in a list, want an error")
	}
	cfg, err := Load(lookupFrom(map[string]string{
		EnvCORSOrigins: "https://xn--bcher-kva.example",
		EnvWebOrigin:   "https://xn--bcher-kva.example",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v for the Punycode spelling", err)
	}
	if want := []string{"https://xn--bcher-kva.example"}; !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
}

// TestLoadCanonicalizesIPv4Origins checks that every IPv4 spelling that a
// browser normalizes is stored as the dotted decimal origin that the browser
// sends in the Origin header, for CORS_ORIGINS and WEB_ORIGIN alike.
func TestLoadCanonicalizesIPv4Origins(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvCORSOrigins: "http://127.1:3000, http://0x7f.1:3000, http://2130706433:3000, http://0177.0.0.1:3000, http://127.0.0.1.:3000, http://127.0.0.1:80, http://127.0.0.1:3001",
		EnvWebOrigin:   "http://127.1:3000",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []string{
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1:3000",
		"http://127.0.0.1",
		"http://127.0.0.1:3001",
	}
	if !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
	if cfg.WebOrigin != "http://127.0.0.1:3000" {
		t.Errorf("WebOrigin = %q, want http://127.0.0.1:3000", cfg.WebOrigin)
	}
}

// TestLoadRejectsHostsThatBrowsersRejectAsIPv4 checks that a host whose last
// label is a number but that is not an IPv4 address stops the server at startup,
// because a browser never sends such an origin.
func TestLoadRejectsHostsThatBrowsersRejectAsIPv4(t *testing.T) {
	for _, value := range []string{"http://1.2.3.4.5", "http://256.1.1.1", "http://example.1", "http://4294967296"} {
		_, err := Load(lookupFrom(map[string]string{EnvCORSOrigins: value}))
		if err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s", value, err, EnvCORSOrigins)
		}
		_, err = Load(lookupFrom(map[string]string{EnvWebOrigin: value}))
		if err == nil || !strings.Contains(err.Error(), EnvWebOrigin) {
			t.Errorf("WEB_ORIGIN=%q: err = %v, want an error that names %s", value, err, EnvWebOrigin)
		}
	}
}

// TestLoadCanonicalizesIPv6Origins checks that every spelling of an IPv6 host
// is stored in the compressed lower-case form that a browser sends in the
// Origin header, for CORS_ORIGINS and WEB_ORIGIN alike, and that an address with
// a zone, which a browser rejects, stops the server at startup.
func TestLoadCanonicalizesIPv6Origins(t *testing.T) {
	cfg, err := Load(lookupFrom(map[string]string{
		EnvCORSOrigins: "https://[0:0:0:0:0:0:0:1]:443, https://[::1]:8443, https://[::ffff:192.0.2.1]:8443, HTTP://[2001:DB8:0:0:1:0:0:1]:80",
		EnvWebOrigin:   "https://[0:0:0:0:0:0:0:1]:443",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []string{
		"https://[::1]",
		"https://[::1]:8443",
		"https://[::ffff:c000:201]:8443",
		"http://[2001:db8::1:0:0:1]",
	}
	if !slices.Equal(cfg.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %q, want %q", cfg.CORSOrigins, want)
	}
	if cfg.WebOrigin != "https://[::1]" {
		t.Errorf("WebOrigin = %q, want https://[::1]", cfg.WebOrigin)
	}
	for _, value := range []string{"https://[fe80::1%25eth0]", "https://[::1%25eth0]:443"} {
		if _, err := Load(lookupFrom(map[string]string{EnvCORSOrigins: value})); err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s", value, err, EnvCORSOrigins)
		}
		if _, err := Load(lookupFrom(map[string]string{EnvWebOrigin: value})); err == nil || !strings.Contains(err.Error(), EnvWebOrigin) {
			t.Errorf("WEB_ORIGIN=%q: err = %v, want an error that names %s", value, err, EnvWebOrigin)
		}
	}
}

func TestLoadRejectsInvalidOriginPorts(t *testing.T) {
	for _, value := range []string{"https://accounts.delino.io:99999", "https://accounts.delino.io:port"} {
		_, err := Load(lookupFrom(map[string]string{EnvCORSOrigins: value}))
		if err == nil || !strings.Contains(err.Error(), EnvCORSOrigins) {
			t.Errorf("CORS_ORIGINS=%q: err = %v, want an error that names %s", value, err, EnvCORSOrigins)
		}
	}
}

func TestLoadErrorsDoNotContainSecrets(t *testing.T) {
	_, err := Load(lookupFrom(map[string]string{EnvLogtoIssuer: "https://user:hunter2@tenant.logto.app/oidc"}))
	if err == nil {
		t.Fatal("Load() accepted an issuer with user info")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error %q contains the secret", err)
	}
}

func TestMetricsAddr(t *testing.T) {
	cfg, err := Load(lookupFrom(nil))
	if err != nil || cfg.MetricsAddr != "" {
		t.Fatalf("default METRICS_ADDR = %q, %v; want empty", cfg.MetricsAddr, err)
	}
	cfg, err = Load(lookupFrom(map[string]string{EnvMetricsAddr: " :9100 "}))
	if err != nil || cfg.MetricsAddr != ":9100" {
		t.Fatalf("METRICS_ADDR = %q, %v", cfg.MetricsAddr, err)
	}
	for _, value := range []string{"9100", "host:port", "http://127.0.0.1:9100"} {
		if _, err := Load(lookupFrom(map[string]string{EnvMetricsAddr: value})); err == nil || !strings.Contains(err.Error(), EnvMetricsAddr) {
			t.Errorf("METRICS_ADDR=%q: err = %v, want an error that names %s", value, err, EnvMetricsAddr)
		}
	}
}

func TestPaddleConfig(t *testing.T) {
	cfg, err := Load(lookupFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PaddleEnvironment != "sandbox" || cfg.PaddleAPIKey != "pdl_sdbx_apikey_test" || cfg.PaddleWebhookSecret != "pdl_ntfset_test" ||
		cfg.PaddleSubscriptionPriceID != "pri_01aaaaaaaaaaaaaaaaaaaaaaaa" || cfg.PaddleTopUpProductID != "pro_01bbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("Paddle configuration = %+v", cfg)
	}
	if cfg, err := Load(lookupFrom(map[string]string{EnvPaddleEnvironment: "production"})); err != nil || cfg.PaddleEnvironment != "production" {
		t.Fatalf("production: %v", err)
	}
	for name, value := range map[string]string{
		EnvPaddleEnvironment:    "live",
		EnvPaddlePriceID:        "pro_01aaaaaaaaaaaaaaaaaaaaaaaa",
		EnvPaddleTopUpProductID: "pri_01bbbbbbbbbbbbbbbbbbbbbbbb",
	} {
		_, err := Load(lookupFrom(map[string]string{name: value}))
		if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), value) {
			t.Errorf("%s=%q: err = %v, want an error that names the variable and not the value", name, value, err)
		}
	}
	// The secrets never appear in an error.
	_, err = Load(lookupFrom(map[string]string{EnvPaddleAPIKey: " "}))
	if err == nil || err.Error() != EnvPaddleAPIKey+" is required" {
		t.Fatalf("missing key: %v", err)
	}
}

func TestUsageServiceClients(t *testing.T) {
	cfg, err := Load(lookupFrom(nil))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.UsageServiceClients) != 0 {
		t.Errorf("UsageServiceClients = %v, want none by default", cfg.UsageServiceClients)
	}
	cfg, err = Load(lookupFrom(map[string]string{
		EnvUsageServiceClients: " app1=ownsand , app2 = ownsand,,app1=ownsand",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := fmt.Sprint(cfg.UsageServiceClients); got != "map[app1:[SERVICE_ID_OWNSAND] app2:[SERVICE_ID_OWNSAND]]" {
		t.Errorf("UsageServiceClients = %s", got)
	}
	for _, value := range []string{"app1", "=ownsand", "app1=", "app1=OWNSAND", "app1=unspecified", "app1=sandrun", "app 1=ownsand", "app1=ownsand=x", "app1=ownſand", "app1=ownſAND", "app1=ownsand\u00a0", "app1=ownsand,app2=ownſand"} {
		if _, err := Load(lookupFrom(map[string]string{EnvUsageServiceClients: value})); err == nil ||
			!strings.Contains(err.Error(), EnvUsageServiceClients) {
			t.Errorf("Load(%q) error = %v, want an error that names %s", value, err, EnvUsageServiceClients)
		}
	}
	// A value that holds only separators has no entry; it must not start the
	// server with every UsageService RPC denied.
	for _, value := range []string{",", ", ,", ",,,", " , \t, "} {
		_, err := Load(lookupFrom(map[string]string{EnvUsageServiceClients: value}))
		if err == nil || !strings.Contains(err.Error(), EnvUsageServiceClients) || strings.Contains(err.Error(), value) {
			t.Errorf("Load(%q) error = %v, want an error that names %s and not the value", value, err, EnvUsageServiceClients)
		}
	}
	// An unset, empty or ASCII-blank value is the documented default: no client.
	for _, value := range []string{"", " ", " \t\r\n\v\f "} {
		cfg, err := Load(lookupFrom(map[string]string{EnvUsageServiceClients: value}))
		if err != nil {
			t.Errorf("Load(%q) error = %v, want none", value, err)
		} else if len(cfg.UsageServiceClients) != 0 {
			t.Errorf("Load(%q) UsageServiceClients = %v, want none", value, cfg.UsageServiceClients)
		}
	}
	// U+017F (long s) is folded to "S" by strings.ToUpper and must not
	// resolve to the ownsand service.
	_, err = Load(lookupFrom(map[string]string{EnvUsageServiceClients: "app1=ownſand"}))
	if want := `USAGE_SERVICE_CLIENTS names an unknown service "ownſand"`; err == nil || err.Error() != want {
		t.Errorf("Load(long s) error = %v, want %q", err, want)
	}
}

func TestLoadLogtoAudience(t *testing.T) {
	const audience = "https://api.example.test"
	accepted := map[string]struct{ in, want string }{
		"unset":        {"", documentedLogtoAudience},
		"ASCII blank":  {" \t\r\n\v\f ", documentedLogtoAudience},
		"ASCII padded": {" \t" + audience + "\r\n ", audience},
		"exact":        {audience, audience},
	}
	for name, tc := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			cfg, err := Load(lookupFrom(map[string]string{EnvLogtoAudience: tc.in}))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.LogtoAudience != tc.want {
				t.Errorf("LogtoAudience = %q, want %q", cfg.LogtoAudience, tc.want)
			}
		})
	}
	rejected := map[string]string{
		"U+00A0 after URL":     audience + "\u00a0",
		"U+00A0 before URL":    "\u00a0" + audience,
		"U+3000 only":          "\u3000",
		"U+00A0 only":          "\u00a0",
		"U+2028 inside":        "https://api.example.test\u2028/x",
		"ASCII pad and U+00A0": " " + audience + "\u00a0 ",
	}
	for name, value := range unicodeWhiteSpace {
		rejected[name+" only"] = value
	}
	for name, value := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvLogtoAudience: value}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), EnvLogtoAudience) {
				t.Errorf("error = %q, want it to name %s", err, EnvLogtoAudience)
			}
			if strings.Contains(err.Error(), "example.test") {
				t.Errorf("error = %q, must not contain the value", err)
			}
			requireErrorOmitsValue(t, err, value)
		})
	}
}

func TestLoadLogtoM2MClientID(t *testing.T) {
	const clientID = "m2m-client-id"
	load := func(value string) (Config, error) {
		return Load(lookupFrom(map[string]string{EnvLogtoM2MClientID: value}))
	}
	accepted := map[string]string{
		"exact":        clientID,
		"ASCII padded": " \t" + clientID + "\r\n ",
	}
	for name, in := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			cfg, err := load(in)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.LogtoM2MClientID != clientID {
				t.Errorf("LogtoM2MClientID = %q, want %q", cfg.LogtoM2MClientID, clientID)
			}
		})
	}
	for name, in := range map[string]string{"empty": "", "ASCII blank": " \t\r\n\v\f "} {
		t.Run("requires "+name, func(t *testing.T) {
			_, err := load(in)
			want := EnvLogtoM2MClientID + " is required"
			if err == nil || err.Error() != want {
				t.Fatalf("Load() error = %v, want %q", err, want)
			}
		})
	}
	rejected := map[string]string{
		"U+00A0 after ID":      clientID + " ",
		"U+00A0 before ID":     " " + clientID,
		"U+2028 inside":        "m2m client",
		"ASCII pad and U+00A0": " " + clientID + "  ",
	}
	for name, value := range unicodeWhiteSpace {
		rejected[name+" only"] = value
	}
	for name, value := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := load(value)
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), EnvLogtoM2MClientID) {
				t.Errorf("error = %q, want it to name %s", err, EnvLogtoM2MClientID)
			}
			if strings.Contains(err.Error(), "m2m") {
				t.Errorf("error = %q, must not contain the value", err)
			}
			requireErrorOmitsValue(t, err, value)
		})
	}
}
