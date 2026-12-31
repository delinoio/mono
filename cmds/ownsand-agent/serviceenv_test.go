// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
)

func setAllAgentEnv(t *testing.T) []string {
	t.Helper()
	var want []string
	for _, name := range config.EnvNames {
		t.Setenv(name, "v-"+name)
		want = append(want, name+"=v-"+name)
	}
	return want
}

func TestServiceEnvCarriesEveryAgentVariable(t *testing.T) { //nolint:paralleltest // Not parallel: setAllAgentEnv changes the process environment.
	want := setAllAgentEnv(t)
	got := serviceEnv("")
	if len(got) != 11 || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("serviceEnv() = %v, want %v", got, want)
	}
}

func TestServiceEnvSkipsUnsetAndEmptyVariables(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv(config.EnvStateDir, "/var/lib/x")
	t.Setenv(config.EnvLinuxKernel, "")
	t.Setenv(config.EnvLinuxRootfs, "/rootfs")
	if _, present := os.LookupEnv(config.EnvFirecrackerBinary); present {
		t.Fatalf("%s must be unset", config.EnvFirecrackerBinary)
	}
	if value, present := os.LookupEnv(config.EnvLinuxKernel); !present || value != "" {
		t.Fatalf("%s must be set to an empty string", config.EnvLinuxKernel)
	}

	got := serviceEnv("")
	want := []string{config.EnvStateDir + "=/var/lib/x", config.EnvLinuxRootfs + "=/rootfs"}
	if !slices.Equal(got, want) {
		t.Fatalf("serviceEnv() = %v, want %v", got, want)
	}
}

func TestEnvironmentNamesDropTheValues(t *testing.T) {
	t.Parallel()
	got := environmentNames([]string{"A=1", "B=x=y", "C="})
	if strings.Join(got, ",") != "A,B,C" {
		t.Fatalf("environmentNames() = %v", got)
	}
}

func TestServiceEnvStateDirOverrideReplacesTheEnvironmentValue(t *testing.T) {
	for _, name := range config.EnvNames {
		t.Setenv(name, "")
	}
	t.Setenv(config.EnvStateDir, "/var/lib/from-env")
	t.Setenv(config.EnvLinuxRootfs, "/rootfs")
	got := serviceEnv("/var/lib/from-flag")
	want := []string{config.EnvStateDir + "=/var/lib/from-flag", config.EnvLinuxRootfs + "=/rootfs"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("serviceEnv(override) = %v, want %v", got, want)
	}
}

func TestServiceEnvStateDirOverrideIsAddedWhenTheEnvironmentHasNone(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv(config.EnvLinuxRootfs, "/rootfs")
	if _, present := os.LookupEnv(config.EnvStateDir); present {
		t.Fatalf("%s must be unset", config.EnvStateDir)
	}

	got := serviceEnv("/var/lib/from-flag")
	want := []string{config.EnvStateDir + "=/var/lib/from-flag", config.EnvLinuxRootfs + "=/rootfs"}
	if !slices.Equal(got, want) {
		t.Fatalf("serviceEnv(override) = %v, want %v", got, want)
	}
}
