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

// TestRunnerChecksumsDetectStaleTable shows that the check rejects the stale
// states that a version bump can leave behind.
func TestRunnerChecksumsDetectStaleTable(t *testing.T) {
	t.Parallel()
	fixtureText, err := os.ReadFile("testdata/runner_release_checksums.txt")
	if err != nil {
		t.Fatalf("read the release notes fixture: %v", err)
	}
	fixture := string(fixtureText)

	if problems := checkRunnerChecksums(RunnerVersion, runnerChecksumsVersion, runnerSHA256, fixture); len(problems) != 0 {
		t.Fatalf("the pinned data has problems: %v", problems)
	}

	const next = "9.9.9"
	for _, tc := range []struct {
		name             string
		version          string
		checksumsVersion string
		table            map[string]string
		fixture          string
		want             []string
	}{
		{
			// Both constants change; the old table and fixture stay.
			name:             "both constants bumped with the old table and fixture",
			version:          next,
			checksumsVersion: next,
			table:            runnerSHA256,
			fixture:          fixture,
			want: []string{
				"fixture is for v" + RunnerVersion + " but RunnerVersion is " + next,
				runnerArchiveName("linux-x64", next) + " (linux-x64): the release notes fixture has no entry",
				runnerArchiveName("win-arm64", next) + " (win-arm64): the release notes fixture has no entry",
			},
		},
		{
			// The release notes of the new version publish other digests.
			name:             "new fixture with the old table",
			version:          next,
			checksumsVersion: next,
			table:            runnerSHA256,
			fixture:          newReleaseFixture(fixture, next),
			want: []string{
				runnerArchiveName("osx-arm64", next) + " (osx-arm64): runnerSHA256 has " + runnerSHA256["osx-arm64"],
				runnerArchiveName("win-x64", next) + " (win-x64): runnerSHA256 has " + runnerSHA256["win-x64"],
			},
		},
		{
			name:             "checksum version left behind",
			version:          RunnerVersion,
			checksumsVersion: "1.0.0",
			table:            runnerSHA256,
			fixture:          fixture,
			want:             []string{"RunnerVersion " + RunnerVersion + " has no checksums"},
		},
		{
			name:             "fixture entry removed",
			version:          RunnerVersion,
			checksumsVersion: RunnerVersion,
			table:            runnerSHA256,
			fixture:          dropLinesContaining(fixture, runnerArchiveName("osx-x64", RunnerVersion)),
			want:             []string{runnerArchiveName("osx-x64", RunnerVersion) + " (osx-x64): the release notes fixture has no entry"},
		},
		{
			name:             "one digest changed",
			version:          RunnerVersion,
			checksumsVersion: RunnerVersion,
			table:            withSum(runnerSHA256, "linux-arm64", strings.Repeat("0", 64)),
			fixture:          fixture,
			want:             []string{runnerArchiveName("linux-arm64", RunnerVersion) + " (linux-arm64): runnerSHA256 has " + strings.Repeat("0", 64)},
		},
		{
			name:             "digest missing",
			version:          RunnerVersion,
			checksumsVersion: RunnerVersion,
			table:            withSum(runnerSHA256, "win-x64", ""),
			fixture:          fixture,
			want:             []string{runnerArchiveName("win-x64", RunnerVersion) + " (win-x64): invalid sha256"},
		},
		{
			name:             "release line missing",
			version:          RunnerVersion,
			checksumsVersion: RunnerVersion,
			table:            runnerSHA256,
			fixture:          dropLinesContaining(fixture, "Release: "),
			want:             []string{"has no `Release:"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			problems := strings.Join(checkRunnerChecksums(tc.version, tc.checksumsVersion, tc.table, tc.fixture), "\n")
			if problems == "" {
				t.Fatal("the check accepted a stale checksum state")
			}
			for _, want := range tc.want {
				if !strings.Contains(problems, want) {
					t.Errorf("problems lack %q:\n%s", want, problems)
				}
			}
		})
	}
}

func withSum(table map[string]string, platform, sum string) map[string]string {
	out := make(map[string]string, len(table))
	for k, v := range table {
		out[k] = v
	}
	out[platform] = sum
	return out
}

func dropLinesContaining(text, sub string) string {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, sub) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// newReleaseFixture returns the fixture of a release with another version and
// other digests than the pinned one.
func newReleaseFixture(fixture, version string) string {
	out := strings.ReplaceAll(fixture, RunnerVersion, version)
	for _, sum := range runnerSHA256 {
		out = strings.ReplaceAll(out, sum, strings.Repeat("f", 64))
	}
	return out
}
