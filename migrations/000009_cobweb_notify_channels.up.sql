-- +goose Up
-- BettaGate -> Cobweb rename: move the LISTEN/NOTIFY channels to the cobweb_*
-- namespace and rename the trigger functions accordingly.
--
-- Rolling-upgrade safety: each trigger notifies BOTH the new cobweb_* channel
-- and the legacy bettagate_* channel. Replicas still running the pre-rename
-- build keep listening on the legacy channel and are unaffected; renamed
-- replicas listen on the cobweb_* channel and receive exactly one event per
-- change (no duplicate reloads). The legacy emission is removed in a later
-- migration once every replica has been upgraded.

-- 1. routing_rules -----------------------------------------------------------

CREATE OR REPLACE FUNCTION cobweb_notify_routing() RETURNS trigger AS $$
DECLARE
    payload json;
BEGIN
    payload := json_build_object(
        'rule_id',     COALESCE(NEW.id::text, OLD.id::text),
        'org_id',      COALESCE(NEW.organization_id::text, OLD.organization_id::text),
        'match_model', COALESCE(NEW.match_model, OLD.match_model)
    );
    PERFORM pg_notify('cobweb_routing_changed', payload::text);
    PERFORM pg_notify('bettagate_routing_changed', payload::text);
    RETURN COALESCE(NEW, OLD);
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS routing_rules_notify ON routing_rules;
CREATE TRIGGER routing_rules_notify
AFTER INSERT OR UPDATE OR DELETE ON routing_rules
FOR EACH ROW EXECUTE FUNCTION cobweb_notify_routing();

DROP FUNCTION IF EXISTS bettagate_notify_routing();

-- 2. guardrail_rules ---------------------------------------------------------

CREATE OR REPLACE FUNCTION cobweb_notify_guardrail() RETURNS trigger AS $$
DECLARE
    payload json;
BEGIN
    payload := json_build_object(
        'rule_id', COALESCE(NEW.id::text, OLD.id::text),
        'org_id',  COALESCE(NEW.organization_id::text, OLD.organization_id::text)
    );
    PERFORM pg_notify('cobweb_guardrail_changed', payload::text);
    PERFORM pg_notify('bettagate_guardrail_changed', payload::text);
    RETURN COALESCE(NEW, OLD);
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS guardrail_rules_notify ON guardrail_rules;
CREATE TRIGGER guardrail_rules_notify
AFTER INSERT OR UPDATE OR DELETE ON guardrail_rules
FOR EACH ROW EXECUTE FUNCTION cobweb_notify_guardrail();

DROP FUNCTION IF EXISTS bettagate_notify_guardrail();

-- 3. providers / provider_credentials ----------------------------------------

CREATE OR REPLACE FUNCTION cobweb_notify_provider() RETURNS trigger AS $$
DECLARE
    prov_id text;
BEGIN
    IF TG_TABLE_NAME = 'provider_credentials' THEN
        prov_id := COALESCE(NEW.provider_id::text, OLD.provider_id::text);
    ELSE
        prov_id := COALESCE(NEW.id::text, OLD.id::text);
    END IF;
    PERFORM pg_notify('cobweb_provider_changed', json_build_object('provider_id', prov_id)::text);
    PERFORM pg_notify('bettagate_provider_changed', json_build_object('provider_id', prov_id)::text);
    RETURN COALESCE(NEW, OLD);
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS providers_notify ON providers;
CREATE TRIGGER providers_notify
AFTER INSERT OR UPDATE OR DELETE ON providers
FOR EACH ROW EXECUTE FUNCTION cobweb_notify_provider();

DROP TRIGGER IF EXISTS provider_credentials_notify ON provider_credentials;
CREATE TRIGGER provider_credentials_notify
AFTER INSERT OR UPDATE OR DELETE ON provider_credentials
FOR EACH ROW EXECUTE FUNCTION cobweb_notify_provider();

DROP FUNCTION IF EXISTS bettagate_notify_provider();
