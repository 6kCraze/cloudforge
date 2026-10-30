-- +goose Up
CREATE TABLE cloudforge.processing_batches (
    id UUID PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE CHECK (char_length(idempotency_key) BETWEEN 1 AND 128),
    manifest_sha256 TEXT NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    operation TEXT NOT NULL CHECK (operation = 'image.thumbnail'),
    options JSONB NOT NULL CHECK (options = '{}'::jsonb),
    expected_items SMALLINT NOT NULL CHECK (expected_items BETWEEN 1 AND 25),
    submission_state TEXT NOT NULL DEFAULT 'open' CHECK (submission_state IN ('open','sealed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    sealed_at TIMESTAMPTZ,
    CHECK ((submission_state = 'sealed') = (sealed_at IS NOT NULL))
);

CREATE TABLE cloudforge.processing_batch_items (
    batch_id UUID NOT NULL REFERENCES cloudforge.processing_batches(id),
    item_id UUID NOT NULL,
    position SMALLINT NOT NULL CHECK (position BETWEEN 0 AND 24),
    original_name TEXT NOT NULL CHECK (char_length(original_name) BETWEEN 1 AND 200),
    input_id UUID NOT NULL UNIQUE,
    state TEXT NOT NULL DEFAULT 'missing' CHECK (state IN ('missing','rejected','accepted')),
    rejection_code TEXT CHECK (char_length(rejection_code) BETWEEN 1 AND 64),
    job_id UUID UNIQUE REFERENCES cloudforge.jobs(id),
    content_sha256 TEXT CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    format TEXT CHECK (format IN ('jpeg','png')),
    bytes BIGINT CHECK (bytes BETWEEN 1 AND 5242880),
    width INTEGER CHECK (width BETWEEN 1 AND 8192),
    height INTEGER CHECK (height BETWEEN 1 AND 8192),
    accepted_at TIMESTAMPTZ,
    PRIMARY KEY (batch_id,item_id),
    UNIQUE (batch_id,position),
    CHECK (width::bigint * height <= 8000000),
    CHECK ((state = 'rejected') = (rejection_code IS NOT NULL)),
    CHECK (
        (state = 'accepted' AND job_id IS NOT NULL AND content_sha256 IS NOT NULL
            AND format IS NOT NULL AND bytes IS NOT NULL AND width IS NOT NULL AND height IS NOT NULL AND accepted_at IS NOT NULL)
        OR (state <> 'accepted' AND job_id IS NULL AND content_sha256 IS NULL
            AND format IS NULL AND bytes IS NULL AND width IS NULL AND height IS NULL AND accepted_at IS NULL)
    )
);

-- Parent-first locking serializes acceptance, rejection and sealing, including
-- direct writes. File transfer and validation happen before these transactions.
-- +goose StatementBegin
CREATE FUNCTION cloudforge.guard_processing_batch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF ROW(NEW.id,NEW.idempotency_key,NEW.manifest_sha256,NEW.operation,NEW.options,NEW.expected_items,NEW.created_at)
        IS DISTINCT FROM ROW(OLD.id,OLD.idempotency_key,OLD.manifest_sha256,OLD.operation,OLD.options,OLD.expected_items,OLD.created_at)
        OR (OLD.submission_state = 'sealed' AND NEW IS DISTINCT FROM OLD) THEN
        RAISE EXCEPTION 'processing manifest is immutable' USING ERRCODE = '23514';
    END IF;
    IF NEW.submission_state = 'sealed' AND EXISTS (
        SELECT 1 FROM cloudforge.processing_batch_items WHERE batch_id=NEW.id AND state <> 'accepted'
    ) THEN
        RAISE EXCEPTION 'processing batch has missing content' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER processing_batch_immutable BEFORE UPDATE ON cloudforge.processing_batches
    FOR EACH ROW EXECUTE FUNCTION cloudforge.guard_processing_batch();

-- +goose StatementBegin
CREATE FUNCTION cloudforge.guard_processing_item() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE expected SMALLINT; submission TEXT;
BEGIN
    SELECT expected_items,submission_state INTO expected,submission FROM cloudforge.processing_batches WHERE id=NEW.batch_id FOR UPDATE;
    IF NEW.position >= expected OR submission = 'sealed' THEN
        RAISE EXCEPTION 'processing manifest is sealed or position is invalid' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF ROW(NEW.batch_id,NEW.item_id,NEW.position,NEW.original_name,NEW.input_id)
            IS DISTINCT FROM ROW(OLD.batch_id,OLD.item_id,OLD.position,OLD.original_name,OLD.input_id)
            OR (OLD.state='accepted' AND NEW IS DISTINCT FROM OLD)
            OR (OLD.state='rejected' AND NEW.state='missing') THEN
            RAISE EXCEPTION 'invalid processing item transition' USING ERRCODE = '23514';
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER processing_item_transition BEFORE INSERT OR UPDATE ON cloudforge.processing_batch_items
    FOR EACH ROW EXECUTE FUNCTION cloudforge.guard_processing_item();

-- Deferred checks permit manifest + items and item + job + outbox to be inserted
-- atomically while refusing incomplete durable associations at commit.
-- +goose StatementBegin
CREATE FUNCTION cloudforge.check_processing_manifest() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE target UUID; expected SMALLINT; actual BIGINT;
BEGIN
    IF TG_TABLE_NAME='processing_batches' THEN target := NEW.id;
    ELSIF TG_OP='DELETE' THEN target := OLD.batch_id;
    ELSE target := NEW.batch_id; END IF;
    SELECT expected_items INTO expected FROM cloudforge.processing_batches WHERE id=target;
    IF FOUND THEN
        IF TG_TABLE_NAME='processing_batch_items' AND TG_OP='DELETE' THEN
            RAISE EXCEPTION 'manifest entries cannot be removed or replaced' USING ERRCODE='23514';
        END IF;
        SELECT count(*) INTO actual FROM cloudforge.processing_batch_items WHERE batch_id=target;
        IF actual <> expected THEN RAISE EXCEPTION 'incomplete processing manifest' USING ERRCODE='23514'; END IF;
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER processing_manifest_complete AFTER INSERT ON cloudforge.processing_batches
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION cloudforge.check_processing_manifest();
CREATE CONSTRAINT TRIGGER processing_item_count AFTER INSERT OR DELETE ON cloudforge.processing_batch_items
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION cloudforge.check_processing_manifest();

-- +goose StatementBegin
CREATE FUNCTION cloudforge.check_processing_intent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state='accepted' AND NOT EXISTS (
        SELECT 1 FROM cloudforge.jobs j JOIN cloudforge.outbox_events e ON e.aggregate_id=j.id
        WHERE j.id=NEW.job_id AND j.type='image.thumbnail' AND j.payload->>'input_id'=NEW.input_id::text
            AND e.event_type='job.ready' AND e.delivery_generation=0 AND e.payload->>'job_id'=j.id::text
    ) THEN
        RAISE EXCEPTION 'accepted processing item requires matching job and outbox' USING ERRCODE='23514';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER processing_item_intent AFTER INSERT OR UPDATE ON cloudforge.processing_batch_items
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION cloudforge.check_processing_intent();

-- +goose Down
-- Deliberately refuse rollback while manifests remain; never discard user data.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM cloudforge.processing_batches) THEN
        RAISE EXCEPTION 'processing manifests must be explicitly preserved before rollback';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE cloudforge.processing_batch_items;
DROP TABLE cloudforge.processing_batches;
DROP FUNCTION cloudforge.guard_processing_batch();
DROP FUNCTION cloudforge.guard_processing_item();
DROP FUNCTION cloudforge.check_processing_manifest();
DROP FUNCTION cloudforge.check_processing_intent();
