// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
)

// ConfigFromEnv reads the settings that every server of the relay has from
// environment variables. Its errors name a variable and never its value.
func ConfigFromEnv(get func(string) string) (Config, error) {
	c := Config{DatabaseURL: get("DATABASE_URL")}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	for text := range strings.SplitSeq(get("TRUSTED_PROXIES"), ",") {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(text)
		if err != nil {
			return Config{}, errors.New("TRUSTED_PROXIES must be networks in CIDR form")
		}
		c.TrustedProxies = append(c.TrustedProxies, prefix)
	}
	if err := loadPush(&c, get); err != nil {
		return Config{}, err
	}
	return c, nil
}

// secret reads a value from a variable or from the file that NAME_FILE names.
func secret(get func(string) string, name string) ([]byte, error) {
	value, path := get(name), get(name+"_FILE")
	if value != "" && path != "" {
		return nil, fmt.Errorf("set %s or %s_FILE, not both", name, name)
	}
	if path == "" {
		return []byte(value), nil
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("%s_FILE names no readable file", name)
	}
	return data, nil
}

func loadPush(c *Config, get func(string) string) error {
	key, err := secret(get, "APNS_KEY")
	if err != nil {
		return err
	}
	apns := &APNsConfig{
		Key: key, KeyID: get("APNS_KEY_ID"), TeamID: get("APNS_TEAM_ID"), Topic: get("APNS_TOPIC"),
		Environment: APNsEnvironment(get("APNS_ENVIRONMENT")),
	}
	switch set := [...]bool{len(key) > 0, apns.KeyID != "", apns.TeamID != "", apns.Topic != ""}; set {
	case [4]bool{true, true, true, true}:
		c.APNs = apns
	case [4]bool{}:
	default:
		return errors.New("set APNS_KEY, APNS_KEY_ID, APNS_TEAM_ID and APNS_TOPIC together")
	}
	account, err := secret(get, "FCM_SERVICE_ACCOUNT")
	if err != nil {
		return err
	}
	if len(account) > 0 {
		c.FCM = &FCMConfig{ServiceAccount: account}
	}
	return nil
}
