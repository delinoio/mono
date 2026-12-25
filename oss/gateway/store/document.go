// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Document is bulk data that replicas share outside the state row. A write of
// the state therefore never rewrites it. The payload uses the installation key,
// so that a database writer cannot change prices without detection.
type Document struct {
	// Version changes with every save. Source and Tag let the owner of the
	// document ask its origin for newer data.
	Version, Source, Tag string
	Payload              []byte
}

const documentTable = `CREATE TABLE IF NOT EXISTS delino_gateway_documents (
	installation text NOT NULL,
	kind text NOT NULL,
	schema_version integer NOT NULL,
	version text NOT NULL,
	source text NOT NULL,
	tag text NOT NULL,
	payload bytea NOT NULL,
	PRIMARY KEY (installation, kind)
)`

// The version is authenticated with the payload. Source and Tag are only hints
// for the next conditional request.
func (d *DB[T]) documentAAD(kind, version string) []byte {
	return []byte("delino-gateway/document/v1/" + d.name + "/" + kind + "/" + version)
}

// LoadDocument reads a document whose version differs from known. The second
// result is false when there is no such document.
func (d *DB[T]) LoadDocument(ctx context.Context, kind, known string) (Document, bool, error) {
	var doc Document
	err := d.pool.QueryRow(ctx, "SELECT version, source, tag, payload FROM delino_gateway_documents WHERE installation=$1 AND kind=$2 AND schema_version=1 AND version<>$3", d.name, kind, known).Scan(&doc.Version, &doc.Source, &doc.Tag, &doc.Payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, false, nil
	}
	if err != nil {
		return Document{}, false, err
	}
	doc.Payload, err = d.box.Open(nil, nil, doc.Payload, d.documentAAD(kind, doc.Version))
	if err != nil {
		return Document{}, false, errors.New("document integrity failure")
	}
	return doc, true, nil
}

func (d *DB[T]) SaveDocument(ctx context.Context, kind string, doc Document) error {
	if kind == "" || doc.Version == "" {
		return errors.New("document kind and version required")
	}
	payload := d.box.Seal(nil, nil, doc.Payload, d.documentAAD(kind, doc.Version))
	_, err := d.pool.Exec(ctx, `INSERT INTO delino_gateway_documents VALUES ($1,$2,1,$3,$4,$5,$6)
		ON CONFLICT (installation, kind) DO UPDATE SET schema_version=1, version=EXCLUDED.version, source=EXCLUDED.source, tag=EXCLUDED.tag, payload=EXCLUDED.payload`,
		d.name, kind, doc.Version, doc.Source, doc.Tag, payload)
	return err
}
