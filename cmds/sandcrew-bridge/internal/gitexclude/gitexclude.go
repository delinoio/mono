// SPDX-License-Identifier: Apache-2.0

// Package gitexclude keeps the bridge state directory out of ordinary staging
// when the directory is inside a Git worktree. The state directory holds the
// credential file, the event log and the bridge log, and nothing else
// excludes them in that layout.
package gitexclude

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FileName is the Git ignore file of the state directory.
const FileName = ".gitignore"

// rule excludes every entry of the directory, also the ignore file itself.
// Git does not read the subdirectories of a directory whose entries are all
// excluded, so an ignore file of an installed package cannot include them
// again.
const rule = "*"

// Result tells what Ensure did with the ignore file.
type Result string

// Results of Ensure.
const (
	// ResultCreated: the ignore file did not exist.
	ResultCreated Result = "created"
	// ResultAppended: the rule was added after the existing content.
	ResultAppended Result = "appended"
	// ResultPresent: the ignore file already had the rule and was not changed.
	ResultPresent Result = "present"
)

// Ensure adds the rule to the ignore file of dir. It keeps the existing
// content and permissions of the file. A file that already has the rule stays
// as it is, so rules that a user added after it keep their effect. The
// directory does not need to be in a Git worktree.
func Ensure(dir string) (Result, error) {
	path := filepath.Join(dir, FileName)
	result := ResultCreated
	var content []byte
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", err
	// Git does not follow a symbolic link at this path, so writing through
	// one would protect nothing.
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file", path)
	default:
		if content, err = os.ReadFile(path); err != nil {
			return "", err
		}
		if hasRule(string(content)) {
			return ResultPresent, nil
		}
		result = ResultAppended
	}
	addition := rule + "\n"
	if len(content) > 0 && content[len(content)-1] != '\n' {
		addition = "\n" + addition
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return "", err
	}
	_, err = file.WriteString(addition)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	return result, nil
}

// hasRule reports whether a line is the rule. As Git does, it ignores a
// carriage return before the line feed and trailing spaces.
func hasRule(content string) bool {
	for line := range strings.SplitSeq(content, "\n") {
		if strings.TrimRight(strings.TrimSuffix(line, "\r"), " ") == rule {
			return true
		}
	}
	return false
}
