-- +goose Up
-- An output channel: the fields and languages that one output needs.
CREATE TABLE pim_channels (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    version integer NOT NULL DEFAULT 1,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    class_id bigint NOT NULL REFERENCES object_classes(id) ON DELETE CASCADE,
    fields text[] NOT NULL CHECK (cardinality(fields) > 0),
    required text[] NOT NULL DEFAULT '{}',
    languages text[] NOT NULL DEFAULT '{}',
    updated_by bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (required <@ fields)
);
CREATE UNIQUE INDEX pim_channels_name ON pim_channels (lower(name));
CREATE INDEX pim_channels_class ON pim_channels (class_id);
