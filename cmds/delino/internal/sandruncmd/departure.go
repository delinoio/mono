// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/delinoio/mono/internal/atomicfile"
)

// departureFile records, next to config.json, the latest 'org delete' or
// 'member leave' of each organization that this configuration directory saw
// succeed. 'org use' reads the record before its lookup and again before it
// saves. A change between the two means that the lookup is older than the
// departure. The records hold no secret.
const departureFile = "departures.json"

// errDeparted stops 'org use' from saving an organization that a concurrent
// command deleted or left after the lookup started.
var errDeparted = errors.New("this organization was deleted or left while 'delino sandrun org use' was checking it, so it was not saved")

type departures struct {
	// Organizations maps a lowercase organization ID to a random token that
	// every departure replaces.
	Organizations map[string]string `json:"organizations,omitempty"`
}

// loadDepartures reads the departure records. A file that is not valid JSON
// counts as empty, and the next departure replaces it. The random tokens keep
// that departure visible to an 'org use' that read the old records. The caller
// holds the store lock.
func loadDepartures(dir string) (departures, error) {
	b, err := os.ReadFile(filepath.Join(dir, departureFile))
	if errors.Is(err, os.ErrNotExist) {
		return departures{}, nil
	}
	if err != nil {
		return departures{}, err
	}
	var d departures
	if err := json.Unmarshal(b, &d); err != nil {
		return departures{}, nil
	}
	return d, nil
}

// recordDeparture stores a new token for org. The caller holds the store lock.
func recordDeparture(dir, org string) error {
	d, err := loadDepartures(dir)
	if err != nil {
		return err
	}
	if d.Organizations == nil {
		d.Organizations = map[string]string{}
	}
	d.Organizations[strings.ToLower(org)] = rand.Text()
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(dir, departureFile), b, atomicfile.Options{
		Perm:                0o600,
		Sync:                true,
		ReplaceRetryTimeout: settingsReplaceRetryTimeout,
	})
}

// departureOf returns the token of the latest recorded departure from org, or
// "" when there is none.
func (a *app) departureOf(org string) (string, error) {
	st, err := a.store()
	if err != nil {
		return "", err
	}
	var token string
	err = st.WithLock(func() error {
		d, err := loadDepartures(st.Dir)
		token = d.Organizations[strings.ToLower(org)]
		return err
	})
	return token, err
}
