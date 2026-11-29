// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"sync"
	"time"
)

const watchQueueWarningInterval = 10 * time.Second

type watchQueueWarning struct {
	last     time.Time
	rejected int
}

type watchQueueUser struct {
	open int
	watchQueueWarning
}

type watchQueueSlots struct {
	mu    sync.Mutex
	users map[string]watchQueueUser

	// Keep the warning interval for users who close all their streams and
	// immediately open new ones. Only active users have stream counters.
	recentWarnings map[string]watchQueueWarning
	nextSweep      time.Time
}

// acquire returns whether the stream can open and, on rejection, how many
// rejections to report in a warning. Zero means the warning is suppressed.
func (s *watchQueueSlots) acquire(userID string, limit int, clock func() time.Time) (bool, int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := clock()
	if !now.Before(s.nextSweep) {
		for id, warning := range s.recentWarnings {
			if now.Sub(warning.last) >= watchQueueWarningInterval {
				delete(s.recentWarnings, id)
			}
		}
		s.nextSweep = now.Add(watchQueueWarningInterval)
	}

	user, active := s.users[userID]
	if !active {
		user.watchQueueWarning = s.recentWarnings[userID]
		delete(s.recentWarnings, userID)
	}
	if user.open < limit {
		if s.users == nil {
			s.users = make(map[string]watchQueueUser)
		}
		user.open++
		s.users[userID] = user
		return true, 0
	}

	user.rejected++
	rejected := 0
	if user.last.IsZero() || now.Sub(user.last) >= watchQueueWarningInterval {
		rejected = user.rejected
		user.watchQueueWarning = watchQueueWarning{last: now}
	}
	s.users[userID] = user
	return false, rejected
}

func (s *watchQueueSlots) release(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	user := s.users[userID]
	user.open--
	if user.open > 0 {
		s.users[userID] = user
		return
	}
	delete(s.users, userID)
	if !user.last.IsZero() {
		if s.recentWarnings == nil {
			s.recentWarnings = make(map[string]watchQueueWarning)
		}
		s.recentWarnings[userID] = user.watchQueueWarning
	}
}
