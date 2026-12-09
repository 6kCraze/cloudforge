-- +goose Up
-- Conversion is enabled only after resize validation; no existing payloads are rewritten.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION cloudforge.valid_image_options(kind TEXT,o JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
    IF kind='image.thumbnail' THEN RETURN o='{}'::jsonb; END IF;
    IF kind NOT IN ('image.resize','image.convert') OR jsonb_typeof(o) IS DISTINCT FROM 'object' THEN RETURN false; END IF;
    IF kind='image.resize' THEN
    IF NOT (o ?& ARRAY['width','height','output_format','allow_upscale'])
        OR o - ARRAY['width','height','output_format','allow_upscale','quality','background'] <> '{}'::jsonb THEN RETURN false; END IF;
    IF jsonb_typeof(o->'width') IS DISTINCT FROM 'number' OR jsonb_typeof(o->'height') IS DISTINCT FROM 'number'
        OR jsonb_typeof(o->'allow_upscale') IS DISTINCT FROM 'boolean' THEN RETURN false; END IF;
    IF (o->>'width')::numeric NOT BETWEEN 1 AND 1024 OR (o->>'height')::numeric NOT BETWEEN 1 AND 1024
        OR trunc((o->>'width')::numeric)<>(o->>'width')::numeric OR trunc((o->>'height')::numeric)<>(o->>'height')::numeric THEN RETURN false; END IF;
    ELSE
        IF NOT (o ? 'output_format') OR o - ARRAY['output_format','quality','background'] <> '{}'::jsonb THEN RETURN false; END IF;
    END IF;
    IF o->>'output_format'='png' THEN RETURN NOT (o ?| ARRAY['quality','background']); END IF;
    IF o->>'output_format' IS DISTINCT FROM 'jpeg' OR jsonb_typeof(o->'quality') IS DISTINCT FROM 'number'
        OR jsonb_typeof(o->'background') IS DISTINCT FROM 'string' THEN RETURN false; END IF;
    RETURN (o->>'quality')::numeric BETWEEN 1 AND 100 AND trunc((o->>'quality')::numeric)=(o->>'quality')::numeric
        AND o->>'background' ~ '^#[0-9a-f]{6}$';
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION cloudforge.valid_image_payload(kind TEXT,p JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
    IF kind NOT IN ('image.resize','image.convert') OR jsonb_typeof(p) IS DISTINCT FROM 'object'
        OR p - ARRAY['input_id','input_width','input_height','options'] <> '{}'::jsonb
        OR NOT (p ?& ARRAY['input_id','input_width','input_height','options']) THEN RETURN false; END IF;
    IF jsonb_typeof(p->'input_width') IS DISTINCT FROM 'number' OR jsonb_typeof(p->'input_height') IS DISTINCT FROM 'number'
        OR NOT coalesce(p->>'input_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$',false) THEN RETURN false; END IF;
    RETURN (p->>'input_width')::numeric BETWEEN 1 AND 8192 AND (p->>'input_height')::numeric BETWEEN 1 AND 8192
        AND trunc((p->>'input_width')::numeric)=(p->>'input_width')::numeric
        AND trunc((p->>'input_height')::numeric)=(p->>'input_height')::numeric
        AND (p->>'input_width')::numeric*(p->>'input_height')::numeric<=8000000
        AND coalesce(cloudforge.valid_image_options(kind,p->'options'),false)
        AND (kind<>'image.convert' OR ((p->>'input_width')::numeric<=2048 AND (p->>'input_height')::numeric<=2048
            AND (p->>'input_width')::numeric*(p->>'input_height')::numeric<=2000000));
EXCEPTION WHEN OTHERS THEN RETURN false;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION cloudforge.valid_image_result(kind TEXT,p JSONB,r JSONB,job UUID,attempt UUID) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE iw INT; ih INT; bw INT; bh INT; w INT; h INT; format TEXT;
BEGIN
    IF NOT coalesce(cloudforge.valid_image_payload(kind,p),false) OR jsonb_typeof(r) IS DISTINCT FROM 'object' OR attempt IS NULL THEN RETURN false; END IF;
    IF NOT (r ?& ARRAY['output_id','attempt_id','operation','output_ref','mime_type','format','width','height','bytes'])
        OR r - ARRAY['output_id','attempt_id','operation','output_ref','mime_type','format','width','height','bytes'] <> '{}'::jsonb THEN RETURN false; END IF;
    IF jsonb_typeof(r->'width') IS DISTINCT FROM 'number' OR jsonb_typeof(r->'height') IS DISTINCT FROM 'number'
        OR jsonb_typeof(r->'bytes') IS DISTINCT FROM 'number' THEN RETURN false; END IF;
    iw:=(p->>'input_width')::int; ih:=(p->>'input_height')::int;
    IF kind='image.convert' THEN w:=iw;h:=ih; ELSE
    bw:=(p->'options'->>'width')::int; bh:=(p->'options'->>'height')::int;
    IF NOT (p->'options'->>'allow_upscale')::boolean AND iw<=bw AND ih<=bh THEN w:=iw;h:=ih;
    ELSIF bw::bigint*ih<=bh::bigint*iw THEN w:=bw;h:=greatest(1,ih*bw/iw);
    ELSE h:=bh;w:=greatest(1,iw*bh/ih); END IF;
    END IF;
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
ALTER TABLE cloudforge.jobs ADD CONSTRAINT jobs_type_check CHECK(type IN ('synthetic.sha256','image.thumbnail','image.resize','image.convert'));
ALTER TABLE cloudforge.processing_batches DROP CONSTRAINT processing_batches_operation_check;
ALTER TABLE cloudforge.processing_batches ADD CONSTRAINT processing_batches_operation_check CHECK(operation IN ('image.thumbnail','image.resize','image.convert'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS(SELECT 1 FROM cloudforge.jobs WHERE type='image.convert')
        OR EXISTS(SELECT 1 FROM cloudforge.processing_batches WHERE operation='image.convert') THEN
        RAISE EXCEPTION 'preserve conversion data before rollback';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE cloudforge.jobs DROP CONSTRAINT jobs_type_check;
ALTER TABLE cloudforge.jobs ADD CONSTRAINT jobs_type_check CHECK(type IN ('synthetic.sha256','image.thumbnail','image.resize'));
ALTER TABLE cloudforge.processing_batches DROP CONSTRAINT processing_batches_operation_check;
ALTER TABLE cloudforge.processing_batches ADD CONSTRAINT processing_batches_operation_check CHECK(operation IN ('image.thumbnail','image.resize'));
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION cloudforge.valid_image_options(kind TEXT,o JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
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
CREATE OR REPLACE FUNCTION cloudforge.valid_image_payload(kind TEXT,p JSONB) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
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
CREATE OR REPLACE FUNCTION cloudforge.valid_image_result(kind TEXT,p JSONB,r JSONB,job UUID,attempt UUID) RETURNS BOOLEAN LANGUAGE plpgsql IMMUTABLE AS $$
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
