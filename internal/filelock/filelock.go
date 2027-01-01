// SPDX-License-Identifier: Apache-2.0

// Package filelock takes non-blocking exclusive locks on open files.
//
// TryLock reports whether it acquired the lock. A failure because another
// open file description or handle holds the lock is not an error; other
// errors are returned as they are. On a platform without a supported file
// lock, such as aix or solaris, TryLock always reports the lock as taken.
package filelock
