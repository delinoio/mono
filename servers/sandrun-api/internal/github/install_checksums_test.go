// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// runnerPlatforms lists the platforms that the install scripts select with
// runnerSHA256, in the order of the release notes.
var runnerPlatforms = []string{"linux-x64", "linux-arm64", "osx-x64", "osx-arm64", "win-x64", "win-arm64"}

// runnerChecksumLine matches a checksum line of the release notes of
// github.com/actions/runner: the archive name and the SHA-256 between two
// marker comments of the platform.
var runnerChecksumLine = regexp.MustCompile(`^- (\S+) <!-- BEGIN SHA (\S+) -->(\S+)<!-- END SHA (\S+) -->$`)

// runnerReleaseLine matches the line of the fixture that names the release.
var runnerReleaseLine = regexp.MustCompile(`^Release: https://github\.com/actions/runner/releases/tag/v(\S+)$`)

// runnerArchiveName returns the name of the release archive of platform.
func runnerArchiveName(platform, version string) string {
	if strings.HasPrefix(platform, "win-") {
		return "actions-runner-" + platform + "-" + version + ".zip"
	}
	return "actions-runner-" + platform + "-" + version + ".tar.gz"
}

// runnerFixture is the parsed release notes fixture.
type runnerFixture struct {
	version string
	// sums maps an archive name to its SHA-256.
	sums map[string]string
}

func parseRunnerFixture(text string) (runnerFixture, []string) {
	fixture := runnerFixture{sums: map[string]string{}}
	var problems []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := runnerReleaseLine.FindStringSubmatch(line); m != nil {
			fixture.version = m[1]
			continue
		}
		m := runnerChecksumLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if m[2] != m[4] {
			problems = append(problems, fmt.Sprintf("%s: the SHA markers name different platforms (%s, %s)", m[1], m[2], m[4]))
		}
		fixture.sums[m[1]] = m[3]
	}
	if fixture.version == "" {
		problems = append(problems, "the release notes fixture has no `Release: https://github.com/actions/runner/releases/tag/v<version>` line")
	}
	return fixture, problems
}

// checkRunnerChecksums compares the pinned runner version, the checksum
// version and the checksum table with the release notes fixture, and returns
// one message per problem. Each message names the archive it concerns.
func checkRunnerChecksums(version, checksumsVersion string, table map[string]string, fixtureText string) []string {
	var problems []string
	if version != checksumsVersion {
		problems = append(problems, fmt.Sprintf("RunnerVersion %s has no checksums (runnerSHA256 is for %s): copy the sha256 values of the six archives from the release notes of v%s", version, checksumsVersion, version))
	}
	fixture, fixtureProblems := parseRunnerFixture(fixtureText)
	problems = append(problems, fixtureProblems...)
	if fixture.version != "" && fixture.version != version {
		problems = append(problems, fmt.Sprintf("the release notes fixture is for v%s but RunnerVersion is %s: replace testdata/runner_release_checksums.txt with the checksum lines of the release notes of v%s", fixture.version, version, version))
	}
	for _, platform := range runnerPlatforms {
		archive := runnerArchiveName(platform, version)
		sum := table[platform]
		if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			problems = append(problems, fmt.Sprintf("%s (%s): invalid sha256 %q in runnerSHA256", archive, platform, sum))
			continue
		}
		want, ok := fixture.sums[archive]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s (%s): the release notes fixture has no entry for this archive", archive, platform))
			continue
		}
		if want != sum {
			problems = append(problems, fmt.Sprintf("%s (%s): runnerSHA256 has %s but the release notes of v%s publish %s", archive, platform, sum, version, want))
		}
	}
	return problems
}

// TestRunnerChecksums fails when Renovate (or a person) changes the pinned
// runner version without the checksums of the new release archives: the
// checksum table must equal the digests that the release notes of the pinned
// version publish, which the fixture records.
func TestRunnerChecksums(t *testing.T) {
	t.Parallel()
	fixtureText, err := os.ReadFile("testdata/runner_release_checksums.txt")
	if err != nil {
		t.Fatalf("read the release notes fixture: %v", err)
	}
	for _, problem := range checkRunnerChecksums(RunnerVersion, runnerChecksumsVersion, runnerSHA256, string(fixtureText)) {
		t.Error(problem)
	}
}
