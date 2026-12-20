// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// writePublication fences one ID before a rename can publish its target.
// Until is unset while the publication outcome is unknown. In that case a
// replacement helper starts a full retention window. The fence does not
// contain the write path or enough information to replay the receipt.
type writePublication struct {
	WriteID string     `json:"write_id"`
	Until   *time.Time `json:"until,omitempty"`
}

func (m *writeManager) publicationPath(id string) string {
	return filepath.Join(m.publicationDir, writeRecordName(id))
}

func (m *writeManager) savePublication(id string, until time.Time) error {
	rec := writePublication{WriteID: id}
	if !until.IsZero() {
		rec.Until = &until
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return saveWriteState(m.publicationPath(id), data, true)
}

func (m *writeManager) setPublicationDeadline(e *writeEntry, until time.Time) {
	e.publicationUntil = until
	if err := m.savePublication(e.id, until); err != nil {
		m.logger.Warn("save write publication deadline failed", "write_id", e.id, "error", sanitizedError(err))
	}
}

// loadPublications runs before write admission. A canonical fence takes
// precedence over a temporary update. A temporary first fence cannot have
// reached publication. An unreadable or invalid canonical fence blocks its
// ID because the rename may already have happened.
func (m *writeManager) loadPublications() error {
	if m.publicationDir == "" {
		return nil
	}
	dir := m.publicationDir
	if err := mkdirPrivateAll(dir); err != nil {
		return fmt.Errorf("guest: create write publication directory: %w", pathFree(err))
	}
	// The state directory holds the name of write-publications/. Flush it
	// before the first write is admitted, on every start, like writes/.
	if err := syncRecordDirectory(filepath.Dir(dir)); err != nil {
		return fmt.Errorf("guest: sync write publication parent directory: %w", pathFree(err))
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("guest: read write publication directory: %w", pathFree(err))
	}
	latest := m.now().Add(m.retention + ExpiredMemory)
	for _, item := range items {
		name := item.Name()
		path := filepath.Join(dir, name)
		if strings.HasSuffix(name, writeRecordTempSuffix) {
			m.removeTempRecord(path)
			continue
		}
		if !strings.HasSuffix(name, writeRecordSuffix) {
			continue
		}
		var publication writePublication
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &publication) != nil ||
			publication.WriteID == "" || writeRecordName(publication.WriteID) != name {
			m.unreadableRecords[name] = struct{}{}
			m.logger.Warn("invalid write publication fence, keeping the record")
			continue
		}
		e := m.entries[publication.WriteID]
		if e == nil {
			e = &writeEntry{id: publication.WriteID, stagingCleaned: true}
			m.entries[e.id] = e
		}
		e.gone, e.recovered, e.publication = true, true, true
		if publication.Until == nil {
			m.setPublicationDeadline(e, latest)
		} else if publication.Until.After(latest) {
			e.publicationUntil = latest
		} else {
			e.publicationUntil = *publication.Until
		}
		m.expire(e, m.now())
	}
	return nil
}
