"""Read-only PostgreSQL report for a shared primary and log database."""

import argparse
import json
import os
import subprocess


def preview_sql(usage=90, audit=365, metrics=90):
    for days in (usage, audit, metrics):
        if type(days) is not int or not 1 <= days <= 36500:
            raise ValueError("Retention must be between 1 and 36500 days")
    # Log types are explicit constants in model/log.go. Never infer eligibility
    # from age alone. Even consumption rows feed historical totals directly.
    return f"""
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL search_path = pg_catalog, public;
SET LOCAL lock_timeout = '500ms';
SET LOCAL statement_timeout = '10s';
SET LOCAL max_parallel_workers_per_gather = 0;
WITH clock AS (SELECT floor(extract(epoch FROM now()))::bigint AS ts),
bounds AS (
  SELECT ts, ts - {usage}::bigint * 86400 AS usage_before,
         ts - {audit}::bigint * 86400 AS audit_before,
         ts - {metrics}::bigint * 86400 AS metrics_before FROM clock
), classified AS (
  SELECT CASE type WHEN 1 THEN 'topup' WHEN 6 THEN 'refund'
                   WHEN 2 THEN 'consumption' WHEN 5 THEN 'error'
                   ELSE 'other' END AS kind,
         created_at > 0 AND created_at < usage_before AS aged,
         quota, prompt_tokens, completion_tokens
  FROM public.logs CROSS JOIN bounds
), totals AS (
  SELECT kind, count(*) AS rows,
         count(*) FILTER (WHERE aged) AS older_than_usage_window,
         coalesce(sum(quota) FILTER (WHERE aged), 0) AS older_quota,
         coalesce(sum(prompt_tokens) FILTER (WHERE aged), 0) AS older_input,
         coalesce(sum(completion_tokens) FILTER (WHERE aged), 0) AS older_output
  FROM classified GROUP BY kind
)
SELECT json_build_object(
  'read_only', current_setting('transaction_read_only')::boolean,
  'bounds_unix', row_to_json(b),
  'protected_without_expiry', ARRAY['topup','refund','other'],
  'history_depends_on', 'consumption',
  'logs', (SELECT coalesce(jsonb_agg(t ORDER BY kind), '[]') FROM totals t),
  'audit', (SELECT json_build_object('rows',count(*),'older',count(*) FILTER
            (WHERE created_at > 0 AND created_at < b.audit_before)) FROM public.audit_logs),
  'metrics', (SELECT json_build_object('rows',count(*),'older',count(*) FILTER
              (WHERE bucket_ts > 0 AND bucket_ts < b.metrics_before)) FROM public.perf_metrics)
) FROM bounds b;
ROLLBACK;
"""


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name, default in (("usage", 90), ("audit", 365), ("metrics", 90)):
        parser.add_argument(f"--{name}-days", type=int,
                            default=os.getenv(name.upper() + "_DAYS", str(default)))
    parser.add_argument("--sql", action="store_true", help="Print query for remote psql")
    args = parser.parse_args()
    query = preview_sql(args.usage_days, args.audit_days, args.metrics_days)
    if args.sql:
        print(query)
    else:
        result = subprocess.run(["psql", "-XqAtw", "-v", "ON_ERROR_STOP=1"],
                                input=query, text=True, capture_output=True,
                                timeout=20, check=True)
        print(json.dumps(json.loads(result.stdout)))
