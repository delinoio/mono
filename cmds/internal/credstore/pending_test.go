// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUpdateHonorsPassedDeadlineBeforeWrite(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("old")); err != nil {
		t.Fatal(err)
	}
	called := false
	err := s.Update(deadlineOnlyContext{Context: context.Background(), deadline: time.Now().Add(-time.Second)}, time.Now().Add(time.Hour), func([]byte, bool) ([]byte, bool, error) {
		called = true
		return []byte("new"), true, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || called {
		t.Fatalf("Update called %t, error %v, want the caller deadline before the callback", called, err)
	}
	got, err := s.Load(context.Background(), time.Time{})
	if err != nil || string(got) != "old" {
		t.Fatalf("stored content = %q, error %v, want old", got, err)
	}
}
