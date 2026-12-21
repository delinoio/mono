// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

func (c candidate) name(arch string) string {
	return "delino-gateway-" + c.Version + "-linux-" + arch + ".tar.gz"
}
func (c candidate) tag(arch string) string { return "delino-gateway:" + c.Version + "-" + arch }
func (c candidate) sums() string {
	var sums strings.Builder
	for _, arch := range platforms {
		fmt.Fprintf(&sums, "%s  %s\n", c.Archives[c.name(arch)], c.name(arch))
	}
	return sums.String()
}

func inspect(out, rev string) (candidate, error) {
	var c candidate
	data, err := os.ReadFile(filepath.Join(out, "candidate.json"))
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	if c.Revision != rev || !versionPattern.MatchString(c.Version) || len(c.Archives) != len(platforms) {
		return c, errors.New("wrong candidate revision, version or archive count")
	}
	for _, arch := range platforms {
		name := c.name(arch)
		actual, err := checksum(filepath.Join(out, name))
		if err != nil {
			return c, err
		}
		if actual != c.Archives[name] {
			return c, fmt.Errorf("archive checksum mismatch for %s", name)
		}
	}
	sums, err := os.ReadFile(filepath.Join(out, "SHA256SUMS"))
	if err != nil || string(sums) != c.sums() {
		return c, errors.New("invalid checksum manifest")
	}
	return c, nil
}

func images(c candidate, out string) error {
	context, err := os.MkdirTemp("", "delino-gateway-image-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(context)
	for _, arch := range platforms {
		archive := filepath.Join(context, "delino-gateway.tar.gz")
		b, err := os.ReadFile(filepath.Join(out, c.name(arch)))
		if err != nil {
			return err
		}
		if err = os.WriteFile(archive, b, 0644); err != nil {
			return err
		}
		if _, err = command("", "", "docker", "build", "--platform", "linux/"+arch, "-f", "oss/gateway/packaging/Dockerfile", "--build-arg", "VERSION="+c.Version, "--build-arg", "REVISION="+c.Revision, "-t", c.tag(arch), context); err != nil {
			return err
		}
		reply, err := command("", "", "docker", "run", "--pull=never", "--rm", "--network=none", "--platform", "linux/"+arch, c.tag(arch), "version", "--json")
		if err != nil {
			return err
		}
		var result struct{ Version string }
		if err = json.Unmarshal(reply, &result); err != nil || result.Version != c.Version {
			return fmt.Errorf("image version mismatch for %s", arch)
		}
		slog.Info("image version smoke passed", "image", c.tag(arch))
	}
	return nil
}
