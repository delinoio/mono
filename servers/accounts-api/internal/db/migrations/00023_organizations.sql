-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up

CREATE TABLE organizations (
    organization_id uuid PRIMARY KEY,
    slug text NOT NULL UNIQUE,
    name text NOT NULL,
    personal_user_id text UNIQUE,
    create_time timestamptz NOT NULL,
    delete_time timestamptz
);

CREATE TABLE organization_members (
    membership_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations,
    user_id text NOT NULL,
    role smallint NOT NULL CHECK (role IN (1, 2, 3)),
    UNIQUE (organization_id, user_id)
);
CREATE UNIQUE INDEX organization_single_owner ON organization_members (organization_id) WHERE role = 1;
CREATE INDEX organization_members_by_user ON organization_members (user_id, organization_id);

CREATE TABLE organization_grants (
    membership_id uuid NOT NULL REFERENCES organization_members ON DELETE CASCADE,
    product integer NOT NULL CHECK (product > 0),
    role smallint NOT NULL CHECK (role IN (1, 2)),
    PRIMARY KEY (membership_id, product)
);

CREATE TABLE organization_products (
    organization_id uuid NOT NULL REFERENCES organizations,
    product integer NOT NULL CHECK (product > 0),
    activated_by uuid NOT NULL,
    activate_time timestamptz NOT NULL,
    PRIMARY KEY (organization_id, product)
);

CREATE TABLE organization_invitations (
    invitation_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations,
    inviter_id uuid NOT NULL REFERENCES organization_members ON DELETE CASCADE,
    email_key text NOT NULL,
    expire_time timestamptz NOT NULL,
    UNIQUE (organization_id, email_key)
);
CREATE INDEX organization_invitations_by_inviter ON organization_invitations (inviter_id);
