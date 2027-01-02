BEGIN;

CREATE TABLE workflow_model_usage (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  usage_day date NOT NULL,
  requests integer NOT NULL CHECK (requests > 0),
  PRIMARY KEY (org_id, usage_day)
);

ALTER TABLE workflow_model_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE workflow_model_usage FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON workflow_model_usage FOR ALL TO antifailure_app
  USING (org_id = current_org()) WITH CHECK (org_id = current_org());
GRANT SELECT, INSERT, UPDATE ON workflow_model_usage TO antifailure_app;

COMMIT;
