-- +goose Up
-- CSV intake uses the same job/outbox/lease engine with its own bounded source contract.
ALTER TABLE cloudforge.jobs DROP CONSTRAINT jobs_type_check;
ALTER TABLE cloudforge.jobs ADD CONSTRAINT jobs_type_check CHECK(type IN ('synthetic.sha256','image.thumbnail','image.resize','image.convert','csv.validate'));

CREATE TABLE cloudforge.csv_inputs (
    input_id UUID PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE CHECK (char_length(idempotency_key) BETWEEN 1 AND 128),
    content_sha256 TEXT NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    bytes INTEGER NOT NULL CHECK (bytes BETWEEN 1 AND 1048576),
    required_columns TEXT[] NOT NULL CHECK (coalesce(array_length(required_columns,1),0)<=8),
    job_id UUID NOT NULL UNIQUE REFERENCES cloudforge.jobs(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose StatementBegin
CREATE FUNCTION cloudforge.valid_csv_payload(p JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE n TEXT;
BEGIN
    IF jsonb_typeof(p) IS DISTINCT FROM 'object' OR NOT (p ?& ARRAY['input_id','sha256','required_columns'])
        OR p - ARRAY['input_id','sha256','required_columns'] <> '{}'::jsonb
        OR NOT coalesce(p->>'input_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$',false)
        OR NOT coalesce(p->>'sha256' ~ '^[0-9a-f]{64}$',false)
        OR jsonb_typeof(p->'required_columns') IS DISTINCT FROM 'array'
        OR jsonb_array_length(p->'required_columns')>8 THEN RETURN false; END IF;
    FOR n IN SELECT jsonb_array_elements_text(p->'required_columns') LOOP
        IF char_length(n) NOT BETWEEN 1 AND 64 OR n ~ '[[:cntrl:]]' THEN RETURN false; END IF;
    END LOOP;
    RETURN true;
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION cloudforge.valid_csv_result(r JSONB,job UUID,attempt UUID) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
    IF jsonb_typeof(r) IS DISTINCT FROM 'object' OR attempt IS NULL
        OR NOT (r ?& ARRAY['output_id','attempt_id','rows_total','rows_valid','rows_invalid','normalized_bytes','errors_bytes','normalized_sha256','errors_sha256'])
        OR r - ARRAY['output_id','attempt_id','rows_total','rows_valid','rows_invalid','normalized_bytes','errors_bytes','normalized_sha256','errors_sha256'] <> '{}'::jsonb
        OR r->>'output_id' IS DISTINCT FROM job::text OR r->>'attempt_id' IS DISTINCT FROM attempt::text
        OR NOT coalesce(r->>'normalized_sha256' ~ '^[0-9a-f]{64}$',false)
        OR NOT coalesce(r->>'errors_sha256' ~ '^[0-9a-f]{64}$',false) THEN RETURN false; END IF;
    RETURN (r->>'rows_total')::numeric BETWEEN 0 AND 10000
        AND (r->>'rows_valid')::numeric BETWEEN 0 AND 10000
        AND (r->>'rows_invalid')::numeric BETWEEN 0 AND 10000
        AND (r->>'rows_total')::numeric=(r->>'rows_valid')::numeric+(r->>'rows_invalid')::numeric
        AND (r->>'normalized_bytes')::numeric BETWEEN 1 AND 2097152
        AND (r->>'errors_bytes')::numeric BETWEEN 1 AND 2097152
        AND trunc((r->>'rows_total')::numeric)=(r->>'rows_total')::numeric
        AND trunc((r->>'rows_valid')::numeric)=(r->>'rows_valid')::numeric
        AND trunc((r->>'rows_invalid')::numeric)=(r->>'rows_invalid')::numeric
        AND trunc((r->>'normalized_bytes')::numeric)=(r->>'normalized_bytes')::numeric
        AND trunc((r->>'errors_bytes')::numeric)=(r->>'errors_bytes')::numeric;
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

ALTER TABLE cloudforge.jobs ADD CONSTRAINT csv_payload_check CHECK(type<>'csv.validate' OR cloudforge.valid_csv_payload(payload));
ALTER TABLE cloudforge.jobs ADD CONSTRAINT csv_result_check CHECK(type<>'csv.validate' OR status<>'succeeded' OR cloudforge.valid_csv_result(result,id,attempt_id));

-- +goose StatementBegin
CREATE FUNCTION cloudforge.check_csv_intent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS(
        SELECT 1 FROM cloudforge.jobs j JOIN cloudforge.outbox_events e ON e.aggregate_id=j.id
        WHERE j.id=NEW.job_id AND j.type='csv.validate'
          AND j.payload->>'input_id'=NEW.input_id::text
          AND j.payload->>'sha256'=NEW.content_sha256
          AND j.payload->'required_columns'=to_jsonb(NEW.required_columns)
          AND e.event_type='job.ready' AND e.delivery_generation=0
          AND e.payload->>'job_id'=j.id::text
    ) THEN RAISE EXCEPTION 'CSV input requires matching job and outbox' USING ERRCODE='23514'; END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER csv_input_intent AFTER INSERT OR UPDATE ON cloudforge.csv_inputs
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION cloudforge.check_csv_intent();

-- +goose StatementBegin
CREATE FUNCTION cloudforge.guard_csv_terminal_ownership() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE j cloudforge.jobs%ROWTYPE; a cloudforge.job_attempts%ROWTYPE;
BEGIN
    SELECT * INTO j FROM cloudforge.jobs WHERE id=NEW.id;
    SELECT * INTO a FROM cloudforge.job_attempts WHERE attempt_id=j.attempt_id AND job_id=j.id;
    IF j.status='failed' AND j.error_code='lease_expired' AND j.attempt_count>=3
        AND a.outcome='expired' AND a.retry_decision='exhausted' AND a.worker_id=j.claimed_by THEN RETURN NULL; END IF;
    IF j.status IS DISTINCT FROM NEW.status OR j.attempt_id IS DISTINCT FROM OLD.attempt_id
        OR j.claimed_by IS DISTINCT FROM OLD.claimed_by OR j.lease_expires_at IS NULL OR j.lease_expires_at<=clock_timestamp()
        OR a.outcome IS DISTINCT FROM j.status OR a.worker_id IS DISTINCT FROM j.claimed_by THEN
        RAISE EXCEPTION 'CSV attempt lost ownership before commit' USING ERRCODE='23514',CONSTRAINT='csv_terminal_ownership';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER csv_terminal_ownership AFTER UPDATE ON cloudforge.jobs
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
    WHEN (OLD.status='running' AND NEW.status IN ('succeeded','failed') AND NEW.type='csv.validate')
    EXECUTE FUNCTION cloudforge.guard_csv_terminal_ownership();

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM cloudforge.jobs WHERE type='csv.validate') OR EXISTS(SELECT 1 FROM cloudforge.csv_inputs) THEN
        RAISE EXCEPTION 'preserve CSV jobs and inputs before rollback';
    END IF;
END $$;
-- +goose StatementEnd
DROP TRIGGER csv_terminal_ownership ON cloudforge.jobs;
DROP FUNCTION cloudforge.guard_csv_terminal_ownership();
DROP TRIGGER csv_input_intent ON cloudforge.csv_inputs;
DROP FUNCTION cloudforge.check_csv_intent();
DROP TABLE cloudforge.csv_inputs;
ALTER TABLE cloudforge.jobs DROP CONSTRAINT csv_result_check;
ALTER TABLE cloudforge.jobs DROP CONSTRAINT csv_payload_check;
DROP FUNCTION cloudforge.valid_csv_result(JSONB,UUID,UUID);
DROP FUNCTION cloudforge.valid_csv_payload(JSONB);
ALTER TABLE cloudforge.jobs DROP CONSTRAINT jobs_type_check;
ALTER TABLE cloudforge.jobs ADD CONSTRAINT jobs_type_check CHECK(type IN ('synthetic.sha256','image.thumbnail','image.resize','image.convert'));
