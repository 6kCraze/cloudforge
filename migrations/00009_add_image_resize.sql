-- +goose Up
-- Canonical options are persisted, so defaults never change accepted work.
-- +goose StatementBegin
CREATE FUNCTION cloudforge.valid_image_options(kind TEXT,o JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
    IF kind='image.thumbnail' THEN RETURN o='{}'::jsonb; END IF;
    IF kind<>'image.resize' OR jsonb_typeof(o) IS DISTINCT FROM 'object' THEN RETURN false; END IF;
    IF NOT (o ?& ARRAY['width','height','output_format','allow_upscale'])
        OR o - ARRAY['width','height','output_format','allow_upscale','quality','background'] <> '{}'::jsonb THEN RETURN false; END IF;
    IF jsonb_typeof(o->'width') IS DISTINCT FROM 'number' OR jsonb_typeof(o->'height') IS DISTINCT FROM 'number'
        OR jsonb_typeof(o->'allow_upscale') IS DISTINCT FROM 'boolean' THEN RETURN false; END IF;
    IF (o->>'width')::numeric NOT BETWEEN 1 AND 1024 OR (o->>'height')::numeric NOT BETWEEN 1 AND 1024
        OR trunc((o->>'width')::numeric)<>(o->>'width')::numeric OR trunc((o->>'height')::numeric)<>(o->>'height')::numeric THEN RETURN false; END IF;
    IF o->>'output_format'='png' THEN RETURN NOT (o ?| ARRAY['quality','background']); END IF;
    IF o->>'output_format' IS DISTINCT FROM 'jpeg' OR jsonb_typeof(o->'quality') IS DISTINCT FROM 'number'
        OR jsonb_typeof(o->'background') IS DISTINCT FROM 'string' THEN RETURN false; END IF;
    RETURN (o->>'quality')::numeric BETWEEN 1 AND 100 AND trunc((o->>'quality')::numeric)=(o->>'quality')::numeric
        AND o->>'background' ~ '^#[0-9a-f]{6}$';
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION cloudforge.valid_image_payload(kind TEXT,p JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
    IF kind<>'image.resize' OR jsonb_typeof(p) IS DISTINCT FROM 'object'
        OR p - ARRAY['input_id','input_width','input_height','options'] <> '{}'::jsonb
        OR NOT (p ?& ARRAY['input_id','input_width','input_height','options']) THEN RETURN false; END IF;
    IF jsonb_typeof(p->'input_width') IS DISTINCT FROM 'number' OR jsonb_typeof(p->'input_height') IS DISTINCT FROM 'number'
        OR NOT coalesce(p->>'input_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$',false) THEN RETURN false; END IF;
    RETURN (p->>'input_width')::numeric BETWEEN 1 AND 8192 AND (p->>'input_height')::numeric BETWEEN 1 AND 8192
        AND trunc((p->>'input_width')::numeric)=(p->>'input_width')::numeric
        AND trunc((p->>'input_height')::numeric)=(p->>'input_height')::numeric
        AND (p->>'input_width')::numeric*(p->>'input_height')::numeric<=8000000
        AND coalesce(cloudforge.valid_image_options(kind,p->'options'),false);
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION cloudforge.valid_image_result(kind TEXT,p JSONB,r JSONB,job UUID,attempt UUID) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE iw INT; ih INT; bw INT; bh INT; w INT; h INT; format TEXT;
BEGIN
    IF NOT coalesce(cloudforge.valid_image_payload(kind,p),false) OR jsonb_typeof(r) IS DISTINCT FROM 'object' OR attempt IS NULL THEN RETURN false; END IF;
    IF NOT (r ?& ARRAY['output_id','attempt_id','operation','output_ref','mime_type','format','width','height','bytes'])
        OR r - ARRAY['output_id','attempt_id','operation','output_ref','mime_type','format','width','height','bytes'] <> '{}'::jsonb THEN RETURN false; END IF;
    IF jsonb_typeof(r->'width') IS DISTINCT FROM 'number' OR jsonb_typeof(r->'height') IS DISTINCT FROM 'number'
        OR jsonb_typeof(r->'bytes') IS DISTINCT FROM 'number' THEN RETURN false; END IF;
    iw:=(p->>'input_width')::int; ih:=(p->>'input_height')::int;
    bw:=(p->'options'->>'width')::int; bh:=(p->'options'->>'height')::int;
    IF NOT (p->'options'->>'allow_upscale')::boolean AND iw<=bw AND ih<=bh THEN w:=iw;h:=ih;
    ELSIF bw::bigint*ih<=bh::bigint*iw THEN w:=bw;h:=greatest(1,ih*bw/iw);
    ELSE h:=bh;w:=greatest(1,iw*bh/ih); END IF;
    format:=p->'options'->>'output_format';
    RETURN coalesce(r->>'output_id'=job::text AND r->>'attempt_id'=attempt::text AND r->>'operation'=kind
        AND r->>'format'=format AND r->>'output_ref'=CASE format WHEN 'png' THEN 'result.png' ELSE 'result.jpg' END
        AND r->>'mime_type'=CASE format WHEN 'png' THEN 'image/png' ELSE 'image/jpeg' END
        AND (r->>'width')::numeric=w AND (r->>'height')::numeric=h
        AND (r->>'bytes')::numeric BETWEEN 1 AND 2097152 AND trunc((r->>'bytes')::numeric)=(r->>'bytes')::numeric,false);
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

ALTER TABLE cloudforge.jobs DROP CONSTRAINT jobs_type_check;
ALTER TABLE cloudforge.jobs ADD CONSTRAINT jobs_type_check CHECK (type IN ('synthetic.sha256','image.thumbnail','image.resize'));
ALTER TABLE cloudforge.jobs ADD CONSTRAINT image_payload_check CHECK (type NOT IN ('image.resize','image.convert') OR cloudforge.valid_image_payload(type,payload));
ALTER TABLE cloudforge.jobs ADD CONSTRAINT image_result_check CHECK (status<>'succeeded' OR type NOT IN ('image.resize','image.convert') OR cloudforge.valid_image_result(type,payload,result,id,attempt_id));
ALTER TABLE cloudforge.processing_batches DROP CONSTRAINT processing_batches_operation_check;
ALTER TABLE cloudforge.processing_batches DROP CONSTRAINT processing_batches_options_check;
ALTER TABLE cloudforge.processing_batches ADD CONSTRAINT processing_batches_operation_check CHECK (operation IN ('image.thumbnail','image.resize'));
ALTER TABLE cloudforge.processing_batches ADD CONSTRAINT processing_batches_options_check CHECK (cloudforge.valid_image_options(operation,options));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION cloudforge.check_processing_intent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state='accepted' AND NOT EXISTS (
        SELECT 1 FROM cloudforge.processing_batches b JOIN cloudforge.jobs j ON j.id=NEW.job_id
        JOIN cloudforge.outbox_events e ON e.aggregate_id=j.id
        WHERE b.id=NEW.batch_id AND j.type=b.operation AND j.payload->>'input_id'=NEW.input_id::text
        AND (b.operation='image.thumbnail' OR (j.payload->'options'=b.options
            AND (j.payload->>'input_width')::int=NEW.width AND (j.payload->>'input_height')::int=NEW.height))
        AND e.event_type='job.ready' AND e.delivery_generation=0 AND e.payload->>'job_id'=j.id::text
    ) THEN RAISE EXCEPTION 'accepted item requires matching operation, options, job and outbox' USING ERRCODE='23514'; END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

-- Check new-operation ownership at the deferred pre-commit boundary too. The
-- existing expired-attempt exhaustion path is explicitly distinguished from a
-- worker attempting a late terminal write.
-- +goose StatementBegin
CREATE FUNCTION cloudforge.guard_image_terminal_ownership() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE j cloudforge.jobs%ROWTYPE; a cloudforge.job_attempts%ROWTYPE;
BEGIN
    SELECT * INTO j FROM cloudforge.jobs WHERE id=NEW.id;
    SELECT * INTO a FROM cloudforge.job_attempts WHERE attempt_id=j.attempt_id AND job_id=j.id;
    IF j.status='failed' AND j.error_code='lease_expired' AND j.attempt_count>=3
        AND a.outcome='expired' AND a.retry_decision='exhausted' AND a.worker_id=j.claimed_by THEN RETURN NULL; END IF;
    IF j.status IS DISTINCT FROM NEW.status OR j.attempt_id IS DISTINCT FROM OLD.attempt_id
        OR j.claimed_by IS DISTINCT FROM OLD.claimed_by OR j.lease_expires_at IS NULL OR j.lease_expires_at<=clock_timestamp()
        OR a.outcome IS DISTINCT FROM j.status OR a.worker_id IS DISTINCT FROM j.claimed_by THEN
        RAISE EXCEPTION 'image attempt lost ownership before commit' USING ERRCODE='23514',CONSTRAINT='image_terminal_ownership';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER image_terminal_ownership AFTER UPDATE ON cloudforge.jobs
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
    WHEN (OLD.status='running' AND NEW.status IN ('succeeded','failed') AND NEW.type IN ('image.resize','image.convert'))
    EXECUTE FUNCTION cloudforge.guard_image_terminal_ownership();

-- +goose Down
-- A rollback that would invalidate retained manifests/jobs is refused.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM cloudforge.jobs WHERE type='image.resize')
        OR EXISTS(SELECT 1 FROM cloudforge.processing_batches WHERE operation='image.resize') THEN
        RAISE EXCEPTION 'preserve resize data before rollback';
    END IF;
END $$;
-- +goose StatementEnd
DROP TRIGGER image_terminal_ownership ON cloudforge.jobs;
DROP FUNCTION cloudforge.guard_image_terminal_ownership();
ALTER TABLE cloudforge.jobs DROP CONSTRAINT image_result_check;
ALTER TABLE cloudforge.jobs DROP CONSTRAINT image_payload_check;
ALTER TABLE cloudforge.jobs DROP CONSTRAINT jobs_type_check;
ALTER TABLE cloudforge.jobs ADD CONSTRAINT jobs_type_check CHECK(type IN ('synthetic.sha256','image.thumbnail'));
ALTER TABLE cloudforge.processing_batches DROP CONSTRAINT processing_batches_operation_check;
ALTER TABLE cloudforge.processing_batches DROP CONSTRAINT processing_batches_options_check;
ALTER TABLE cloudforge.processing_batches ADD CONSTRAINT processing_batches_operation_check CHECK(operation='image.thumbnail');
ALTER TABLE cloudforge.processing_batches ADD CONSTRAINT processing_batches_options_check CHECK(options='{}'::jsonb);
DROP FUNCTION cloudforge.valid_image_result(TEXT,JSONB,JSONB,UUID,UUID);
DROP FUNCTION cloudforge.valid_image_payload(TEXT,JSONB);
DROP FUNCTION cloudforge.valid_image_options(TEXT,JSONB);
