// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/internal/loglevel"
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

func TestProductAccessClients(t *testing.T) {
	t.Parallel()
	for _, mapping := range []string{"=ownsand", "client=unspecified", "client=unknown", "client=sandcrew,client=sandrun"} {
		if _, err := Load(lookupFrom(map[string]string{EnvProductAccessClients: mapping})); err == nil {
			t.Errorf("accepted invalid mapping %q", mapping)
		}
	}
	cfg, err := Load(lookupFrom(map[string]string{EnvProductAccessClients: "one=ownsand, two=gateway"}))
	if err != nil || len(cfg.ProductAccessClients) != 2 || cfg.ProductAccessClients["one"].String() != "PRODUCT_OWNSAND" || cfg.ProductAccessClients["two"].String() != "PRODUCT_GATEWAY" {
		t.Fatalf("unexpected mappings: %v, %v", cfg.ProductAccessClients, err)
	}
}

// ASCII white space around entries stays valid, but Unicode white space and
// product names that only match after Unicode or ASCII case mapping do not.
func TestProductAccessClientsRejectsInexactEntries(t *testing.T) {
	t.Parallel()
	values := map[string]string{
		"U+017F in ownsand":  "one=own\u017fand",
		"U+017F in sandrun":  "one=\u017fandrun",
		"U+017F in sandcrew": "one=\u017fandcrew",
		"U+017F in sandflow": "one=\u017fandflow",
		"uppercase product":  "one=OWNSAND",
		"mixed case product": "one=Ownsand",
		"mixed U+017F":       "one=own\u017fAND",
	}
	for name, space := range unicodeWhiteSpace {
		values[name+" after entry"] = "one=ownsand" + space
		values[name+" before entry"] = space + "one=ownsand"
		values[name+" before second client"] = "one=ownsand, " + space + "two=gateway"
		values[name+" only"] = space
	}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := Load(lookupFrom(map[string]string{EnvProductAccessClients: value}))
			if err == nil || !strings.Contains(err.Error(), EnvProductAccessClients) {
				t.Fatalf("Load(%q) error = %v, want an error that names %s", value, err, EnvProductAccessClients)
			}
			if len(cfg.ProductAccessClients) != 0 {
				t.Errorf("ProductAccessClients = %v, want none", cfg.ProductAccessClients)
			}
		})
	}
}

func TestProductAccessClientsTrimsASCIIPadding(t *testing.T) {
	t.Parallel()
	cfg, err := Load(lookupFrom(map[string]string{
		EnvProductAccessClients: " \t\r\n\v\fone=ownsand \t,\r\n\v\f two=sandrun,three=sandcrew, four=sandflow,five=gateway ",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := fmt.Sprint(cfg.ProductAccessClients); got != "map[five:PRODUCT_GATEWAY four:PRODUCT_SANDFLOW one:PRODUCT_OWNSAND three:PRODUCT_SANDCREW two:PRODUCT_SANDRUN]" {
		t.Errorf("ProductAccessClients = %s", got)
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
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

func TestLoadRejectsInvalidValues(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestLoadTrimsASCIIPadding(t *testing.T) {
	t.Parallel()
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
	if cfg.LogLevel != loglevel.Debug {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, loglevel.Debug)
	}
}

func TestLoadRejectsNonASCIILogLevelThatFoldsToLevelName(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for value, want := range map[string]loglevel.Name{
		"DEBUG": loglevel.Debug,
		"WARN":  loglevel.Warn,
		"Error": loglevel.Error,
		"INFO":  loglevel.Info,
		"iNfO":  loglevel.Info,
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
	t.Parallel()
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
	if !slices.Equal(cfg.CORSOrigins, []string{documentedWebOrigin, "https://console.delino.io"}) {
		t.Errorf("CORSOrigins = %q, want Accounts and Console", cfg.CORSOrigins)
	}
	if cfg.WebOrigin != documentedWebOrigin {
		t.Errorf("WebOrigin = %q, want %q", cfg.WebOrigin, documentedWebOrigin)
	}
	if cfg.DatabaseURL != requiredValues[EnvDatabaseURL] || cfg.LogtoM2MClientSecret != "m2m-secret" || cfg.ResendAPIKey != "re_test" {
		t.Errorf("required values were not loaded: %+v", cfg)
	}
}

func TestLoadDirectDatabaseURL(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// opaqueRequiredNames lists the required settings that have no format check
// of their own. Load must reject a Unicode-only white space value for them
// with an error that names the setting and omits the value.
var opaqueRequiredNames = []string{
	EnvDatabaseURL,
	EnvLogtoM2MClientSecret,
	EnvResendAPIKey,
	EnvPaddleAPIKey,
	EnvPaddleWebhookSecret,
}

func TestLoadRejectsUnicodeWhiteSpaceOnlyOpaqueValues(t *testing.T) {
	t.Parallel()
	padded := map[string]string{
		"ASCII padded U+00A0": " \u00a0 ",
		"U+3000 then ASCII":   "\u3000\t",
	}
	for name, value := range unicodeWhiteSpace {
		padded[name+" only"] = value
	}
	for _, name := range opaqueRequiredNames {
		for caseName, value := range padded {
			t.Run(name+"/"+caseName, func(t *testing.T) {
				values := map[string]string{}
				for n, v := range requiredValues {
					values[n] = v
				}
				values[name] = value
				_, err := Load(rawLookup(values))
				if err == nil {
					t.Fatal("Load() accepted a value of only Unicode white space")
				}
				if want := name + " must not consist only of white space"; err.Error() != want {
					t.Errorf("Load() error = %q, want %q", err, want)
				}
				requireErrorOmitsValue(t, err, value)
			})
		}
	}
}

// TestLoadKeepsOpaqueValuesWithWhiteSpace checks that the rule above does not
// change a valid opaque value: ASCII padding is removed, and Unicode white
// space inside a longer value is kept.
func TestLoadKeepsOpaqueValuesWithWhiteSpace(t *testing.T) {
	t.Parallel()
	cfg, err := Load(lookupFrom(map[string]string{
		EnvLogtoM2MClientSecret: " \tsecret\u00a0value\r\n",
		EnvPaddleWebhookSecret:  "\u3000hook\u3000",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := "secret\u00a0value"; cfg.LogtoM2MClientSecret != want {
		t.Errorf("LogtoM2MClientSecret = %q, want %q", cfg.LogtoM2MClientSecret, want)
	}
	if want := "\u3000hook\u3000"; cfg.PaddleWebhookSecret != want {
		t.Errorf("PaddleWebhookSecret = %q, want %q", cfg.PaddleWebhookSecret, want)
	}
}

func TestLoadRejectsInvalidBillingValues(t *testing.T) {
	t.Parallel()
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

func TestLoadRejectsUnicodeWhiteSpaceEmailFrom(t *testing.T) {
	t.Parallel()
	values := map[string]string{
		"U+00A0 after address":           "billing@delino.io\u00a0",
		"U+3000 after address":           "billing@delino.io\u3000",
		"U+00A0 before address":          "\u00a0billing@delino.io",
		"U+00A0 inside display name":     "Delino\u00a0Team <billing@delino.io>",
		"U+00A0 before bracketed":        "Delino\u00a0<billing@delino.io>",
		"U+3000 after bracketed address": "Delino <billing@delino.io>\u3000",
	}
	for name, char := range unicodeWhiteSpace {
		values[name+" after address"] = "billing@delino.io" + char
		values[name+" only"] = char
	}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			_, err := Load(lookupFrom(map[string]string{EnvEmailFrom: value}))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), EnvEmailFrom) {
				t.Errorf("error = %q, want it to name %s", err, EnvEmailFrom)
			}
			requireErrorOmitsValue(t, err, value)
		})
	}
}

func TestLoadTrimsASCIIPaddingAroundEmailFrom(t *testing.T) {
	t.Parallel()
	cfg, err := Load(lookupFrom(map[string]string{EnvEmailFrom: " \t Delino Team <billing@delino.io>\r\n "}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := "Delino Team <billing@delino.io>"; cfg.EmailFrom != want {
		t.Errorf("EmailFrom = %q, want %q", cfg.EmailFrom, want)
	}
}

func TestLoadRejectsInvalidURLAndOriginHosts(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestLoadCanonicalizesOrigins(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestLoadErrorsDoNotContainSecrets(t *testing.T) {
	t.Parallel()
	_, err := Load(lookupFrom(map[string]string{EnvLogtoIssuer: "https://user:hunter2@tenant.logto.app/oidc"}))
	if err == nil {
		t.Fatal("Load() accepted an issuer with user info")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error %q contains the secret", err)
	}
}

func TestMetricsAddr(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	for _, value := range []string{"app1", "=ownsand", "app1=", "app1=OWNSAND", "app1=unspecified", "app1=unknown", "app 1=ownsand", "app1=ownsand=x", "app1=ownſand", "app1=ownſAND", "app1=ownsand\u00a0", "app1=ownsand,app2=ownſand"} {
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
	t.Parallel()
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
	t.Parallel()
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
