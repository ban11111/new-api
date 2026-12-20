-- Run in the FDE database as the table owner after checkout --migrate.
-- Provision fde_reporter separately, without membership in the app or owner roles.
BEGIN;
CREATE SCHEMA IF NOT EXISTS fde_reporting;
REVOKE ALL ON SCHEMA fde_reporting FROM PUBLIC;

CREATE INDEX IF NOT EXISTS idx_catalog_orders_creation ON public.catalog_orders (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_catalog_orders_payment ON public.catalog_orders (currency, paid_at) INCLUDE (amount_minor) WHERE status='paid';

CREATE OR REPLACE VIEW fde_reporting.orders AS
SELECT id, status, currency, amount_minor, created_at, COALESCE(paid_at,0) AS paid_at, items,
       CASE WHEN contact_email LIKE '%@%' THEN '***@' || split_part(contact_email,'@',2) ELSE '' END AS contact_email
FROM public.catalog_orders;

CREATE OR REPLACE VIEW fde_reporting.details AS
SELECT id, status, currency, amount_minor, created_at, COALESCE(paid_at,0) AS paid_at, items,
       COALESCE(contact_email,'') AS contact_email, COALESCE(session_id,'') AS session_id,
       COALESCE(payment_intent,'') AS payment_intent, fee_minor, net_minor,
       COALESCE(settlement_currency,'') AS settlement_currency
FROM public.catalog_orders;

CREATE OR REPLACE VIEW fde_reporting.events AS
SELECT o.id AS order_id, e.event_id, e.type, e.created, e.payment_status
FROM public.catalog_orders o JOIN public.stripe_events e ON e.session_id=o.session_id
WHERE e.environment='live' AND e.account='arcbridge-live';

REVOKE ALL ON fde_reporting.orders, fde_reporting.details, fde_reporting.events FROM PUBLIC;
GRANT USAGE ON SCHEMA fde_reporting TO fde_reporter;
GRANT SELECT ON fde_reporting.orders, fde_reporting.details, fde_reporting.events TO fde_reporter;
COMMIT;
