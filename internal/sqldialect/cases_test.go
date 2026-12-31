package sqldialect_test

// cases: input, translated SQL (empty when an error is expected), result on
// the fixture as rows joined by ";" and columns by "|".
var cases = []struct{ in, sql, want string }{
	{
		`SELECT count(*) FROM conversations WHERE title ILIKE '%build%'`,
		`SELECT count(*) FROM conversations WHERE title LIKE '%build%'`,
		`1`,
	},
	{
		`SELECT count(*) FROM conversations WHERE title NOT ILIKE '%build%'`,
		`SELECT count(*) FROM conversations WHERE title NOT LIKE '%build%'`,
		`1`,
	},
	{
		`SELECT id FROM conversations WHERE title ILIKE '%über%'`,
		`SELECT id FROM conversations WHERE title REGEXP '(?is)^.*über.*$'`,
		`c2`,
	},
	{
		`SELECT id FROM conversations WHERE title NOT ILIKE '%ÜBER%' ORDER BY 1`,
		`SELECT id FROM conversations WHERE title NOT REGEXP '(?is)^.*ÜBER.*$' ORDER BY 1`,
		`c1`,
	},
	{
		`SELECT id FROM conversations WHERE title ILIKE 'fix!_%' ESCAPE '!'`,
		`SELECT id FROM conversations WHERE title LIKE 'fix!_%' ESCAPE '!'`,
		"",
	},
	{
		`SELECT id FROM conversations WHERE title ~ '^Fix'`,
		`SELECT id FROM conversations WHERE title REGEXP '^Fix'`,
		`c1`,
	},
	{
		`SELECT id FROM conversations WHERE title ~* 'build$'`,
		`SELECT id FROM conversations WHERE title REGEXP '(?i)build$'`,
		`c1`,
	},
	{
		`SELECT id FROM conversations WHERE title !~ 'Fix'`,
		`SELECT id FROM conversations WHERE title NOT REGEXP 'Fix'`,
		`c2`,
	},
	{
		`SELECT id FROM conversations WHERE title ~~ 'Fix%'`,
		`SELECT id FROM conversations WHERE title LIKE 'Fix%'`,
		`c1`,
	},
	{
		`SELECT message_count::varchar || ' msgs', (message_count / 2.0)::int, '3.5'::double * 2 FROM conversations WHERE id = 'c1'`,
		`SELECT CAST(message_count AS TEXT) || ' msgs' AS "message_count::varchar || ' msgs'", to_int((message_count / 2.0)) AS "(message_count / 2.0)::int", to_real('3.5') * 2 AS "'3.5'::double * 2" FROM conversations WHERE id = 'c1'`,
		`7 msgs|4|7.0`,
	},
	{
		`SELECT TRY_CAST('abc' AS INTEGER), '2.7'::bigint, CAST('5' AS INTEGER)`,
		`SELECT try_to_int('abc') AS "TRY_CAST('abc' AS INTEGER)", to_int('2.7') AS "'2.7'::bigint", CAST('5' AS INTEGER)`,
		`NULL|3|5`,
	},
	{
		`SELECT 1.005::decimal(10,2) > 0, 'true'::boolean, 0::bool, TRY_CAST('maybe' AS BOOLEAN)`,
		`SELECT round(to_real(1.005), 2) > 0 AS "1.005::decimal(10,2) > 0", to_bool('true') AS "'true'::boolean", to_bool(0) AS "0::bool", try_to_bool('maybe') AS "TRY_CAST('maybe' AS BOOLEAN)"`,
		`1|1|0|NULL`,
	},
	{
		`SELECT started_at::date, CAST(max(ended_at) AS DATE) FROM conversations WHERE id = 'c1' GROUP BY started_at`,
		`SELECT date(started_at) AS "started_at::date", date(max(ended_at)) AS "CAST(max(ended_at) AS DATE)" FROM conversations WHERE id = 'c1' GROUP BY started_at`,
		`2026-01-31|2026-01-31`,
	},
	{
		`SELECT CAST('2026-03-01T10:00:00+02:00' AS TIMESTAMP), '2026-03-01'::timestamptz`,
		`SELECT to_ts('2026-03-01T10:00:00+02:00') AS "CAST('2026-03-01T10:00:00+02:00' AS TIMESTAMP)", to_ts('2026-03-01') AS "'2026-03-01'::timestamptz"`,
		`2026-03-01 08:00:00.000000Z|2026-03-01 00:00:00.000000Z`,
	},
	{
		`SELECT payload::json->'input'->>'command' FROM content_blocks WHERE id = 'b2'`,
		`SELECT payload->'input'->>'command' AS "payload::json->'input'->>'command'" FROM content_blocks WHERE id = 'b2'`,
		`go test`,
	},
	{
		`SELECT payload->'input'->>'timeout'::int + 1 FROM content_blocks WHERE id = 'b2'`,
		`SELECT to_int(payload->'input'->>'timeout') + 1 AS "payload->'input'->>'timeout'::int + 1" FROM content_blocks WHERE id = 'b2'`,
		`91`,
	},
	{
		`SELECT DATE '2026-03-01', TIMESTAMP '2026-03-01 12:30'`,
		`SELECT '2026-03-01', '2026-03-01 12:30:00.000000Z'`,
		`2026-03-01|2026-03-01 12:30:00.000000Z`,
	},
	{
		`SELECT TIMESTAMP '2026-01-31' + INTERVAL 1 MONTH`,
		`SELECT ts_add('2026-01-31 00:00:00.000000Z', 1, 'month') AS "TIMESTAMP '2026-01-31' + INTERVAL 1 MONTH"`,
		`2026-02-28 00:00:00.000000Z`,
	},
	{
		`SELECT DATE '2026-03-01' - INTERVAL '1 day 2 hours'`,
		`SELECT ts_add(ts_add('2026-03-01', -1, 'day'), -2, 'hour') AS "DATE '2026-03-01' - INTERVAL '1 day 2 hours'"`,
		`2026-02-27 22:00:00.000000Z`,
	},
	{
		`SELECT TIMESTAMP '2026-03-01' + INTERVAL '7' DAY, TIMESTAMP '2026-03-01' - INTERVAL (1+1) WEEK`,
		`SELECT ts_add('2026-03-01 00:00:00.000000Z', 7, 'day') AS "TIMESTAMP '2026-03-01' + INTERVAL '7' DAY", ts_add('2026-03-01 00:00:00.000000Z', -(1+1), 'week') AS "TIMESTAMP '2026-03-01' - INTERVAL (1+1) WEEK"`,
		`2026-03-08 00:00:00.000000Z|2026-02-15 00:00:00.000000Z`,
	},
	{
		`SELECT INTERVAL '1 hour' + TIMESTAMP '2026-03-01', '2 days'::interval + DATE '2026-03-01'`,
		`SELECT ts_add('2026-03-01 00:00:00.000000Z', 1, 'hour'), ts_add('2026-03-01', 2, 'day')`,
		`2026-03-01 01:00:00.000000Z|2026-03-03 00:00:00.000000Z`,
	},
	{
		`SELECT count(*) FROM conversations WHERE started_at >= now() - INTERVAL 100 YEAR`,
		`SELECT count(*) FROM conversations WHERE started_at >= ts_add(strftime('%Y-%m-%d %H:%M:%f000Z', 'now'), -100, 'year')`,
		`2`,
	},
	{
		`SELECT DATE '2026-03-01' - 1, DATE '2026-03-01' - DATE '2026-01-31'`,
		`SELECT date('2026-03-01', '-1 days') AS "DATE '2026-03-01' - 1", date_diff('day', '2026-01-31', '2026-03-01')`,
		`2026-02-28|29`,
	},
	{
		`SELECT epoch(ended_at - started_at), extract(epoch FROM (ended_at - started_at)) FROM conversations WHERE id = 'c1'`,
		`SELECT (epoch(ended_at) - epoch(started_at)) AS "epoch(ended_at - started_at)", (epoch(ended_at) - epoch(started_at)) AS "extract(epoch FROM (ended_at - started_at))" FROM conversations WHERE id = 'c1'`,
		`5400.0|5400.0`,
	},
	{
		`SELECT left(title, 3), right(title, 5), left(title, -6) FROM conversations WHERE id = 'c1'`,
		`SELECT substr(title, 1, 3) AS "left(title, 3)", right(title, 5), left(title, -6) FROM conversations WHERE id = 'c1'`,
		`Fix|Build|Fix the`,
	},
	{
		`SELECT extract(year FROM started_at), date_part('dow', started_at) FROM conversations WHERE id = 'c1'`,
		`SELECT date_part('year', started_at) AS "extract(year FROM started_at)", date_part('dow', started_at) FROM conversations WHERE id = 'c1'`,
		`2026|6`,
	},
	{
		`SELECT date_trunc(month, started_at), date_trunc('week', started_at) FROM conversations WHERE id = 'c1'`,
		`SELECT date_trunc('month', started_at) AS "date_trunc(month, started_at)", date_trunc('week', started_at) FROM conversations WHERE id = 'c1'`,
		`2026-01-01 00:00:00.000000Z|2026-01-26 00:00:00.000000Z`,
	},
	{
		`SELECT date_diff(day, started_at, ended_at), datediff('hour', started_at, ended_at) FROM conversations WHERE id = 'c2'`,
		`SELECT date_diff('day', started_at, ended_at) AS "date_diff(day, started_at, ended_at)", date_diff('hour', started_at, ended_at) AS "datediff('hour', started_at, ended_at)" FROM conversations WHERE id = 'c2'`,
		`2|25`,
	},
	{
		`SELECT date_sub('day', started_at, ended_at), date_add(started_at, INTERVAL 1 DAY) FROM conversations WHERE id = 'c2'`,
		`SELECT date_sub('day', started_at, ended_at), ts_add(started_at, 1, 'day') AS "date_add(started_at, INTERVAL 1 DAY)" FROM conversations WHERE id = 'c2'`,
		`1|2026-02-16 23:59:59.500000Z`,
	},
	{
		`SELECT strftime(started_at, '%Y-%m'), strftime('%Y', started_at), strftime(started_at, '%b %-d %f') FROM conversations WHERE id = 'c1'`,
		`SELECT strftime('%Y-%m', started_at) AS "strftime(started_at, '%Y-%m')", strftime('%Y', started_at), strftime_duck(started_at, '%b %-d %f') AS "strftime(started_at, '%b %-d %f')" FROM conversations WHERE id = 'c1'`,
		`2026-01|2026|Jan 31 000000`,
	},
	{
		`SELECT source_id, count(*) FROM conversations GROUP BY ALL ORDER BY ALL`,
		`SELECT source_id, count(*) FROM conversations GROUP BY 1 ORDER BY 1 NULLS LAST, 2 NULLS LAST`,
		`cc|2;codex|1`,
	},
	{
		`SELECT source_id, count(*) + 1 AS n, max(message_count) FROM conversations GROUP BY ALL ORDER BY n DESC`,
		`SELECT source_id, count(*) + 1 AS n, max(message_count) FROM conversations GROUP BY 1 ORDER BY n DESC`,
		`cc|3|7;codex|2|2`,
	},
	{
		`SELECT count(*), count_if(role = 'user') FROM messages GROUP BY ALL`,
		`SELECT count(*), count(*) FILTER (WHERE role = 'user') AS "count_if(role = 'user')" FROM messages`,
		`3|2`,
	},
	{
		`SELECT bool_or(role = 'assistant'), bool_and(role = 'user'), any_value(role) FROM messages WHERE conversation_id = 'c1'`,
		`SELECT bool_or(role = 'assistant'), bool_and(role = 'user'), max(role) AS "any_value(role)" FROM messages WHERE conversation_id = 'c1'`,
		`1|0|user`,
	},
	{
		`SELECT greatest(1, NULL, 3), least(2, 1), len('abc'), chr(65), len(list(id)) FROM conversations`,
		`SELECT greatest(1, NULL, 3), least(2, 1), length('abc') AS "len('abc')", char(65) AS "chr(65)", json_array_length(json_group_array(id)) AS "len(list(id))" FROM conversations`,
		`3|1|3|A|3`,
	},
	{
		`SELECT string_agg(DISTINCT source_id, ', ' ORDER BY source_id) FROM conversations`,
		`SELECT string_agg_distinct(source_id, ', ' ORDER BY source_id) AS "string_agg(DISTINCT source_id, ', ' ORDER BY source_id)" FROM conversations`,
		`cc, codex`,
	},
	{
		`SELECT string_agg(id, '>' ORDER BY id DESC) FROM conversations`,
		`SELECT string_agg(id, '>' ORDER BY id DESC) FROM conversations`,
		`c3>c2>c1`,
	},
	{
		`SELECT list(id ORDER BY id), array_agg(DISTINCT source_id ORDER BY source_id) FROM conversations`,
		`SELECT json_group_array(id ORDER BY id) AS "list(id ORDER BY id)", json_group_array(DISTINCT source_id ORDER BY source_id) AS "array_agg(DISTINCT source_id ORDER BY source_id)" FROM conversations`,
		`["c1","c2","c3"]|["cc","codex"]`,
	},
	{
		`SELECT countif(message_count > 2) FROM conversations`,
		`SELECT count(*) FILTER (WHERE message_count > 2) AS "countif(message_count > 2)" FROM conversations`,
		`2`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE payload->>'is_error' = 'true'`,
		`SELECT count(*) FROM content_blocks WHERE payload->>'is_error' IN ('true', 1)`,
		`1`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE (payload->>'is_error') != 'true'`,
		`SELECT count(*) FROM content_blocks WHERE (payload->>'is_error') NOT IN ('true', 1)`,
		`1`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE payload->>'is_error' IN ('true', 'x')`,
		`SELECT count(*) FROM content_blocks WHERE payload->>'is_error' IN ('true', 1,  'x')`,
		`1`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE coalesce(payload->>'is_error', 'false') = 'false'`,
		`SELECT count(*) FROM content_blocks WHERE coalesce(payload->>'is_error', 'false') IN ('false', 0)`,
		`3`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE lower(payload->>'is_error') = 'true'`,
		`SELECT count(*) FROM content_blocks WHERE lower(payload->>'is_error') IN ('true', 1, '1')`,
		`1`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE payload->>'code' = '0'`,
		`SELECT count(*) FROM content_blocks WHERE payload->>'code' IN ('0', 0)`,
		`1`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE json_extract_string(payload, '$.is_error') = 'true'`,
		`SELECT count(*) FROM content_blocks WHERE json_extract_string(payload, '$.is_error') = 'true'`,
		`1`,
	},
	{
		`SELECT json_extract_string(payload, '$.is_error') FROM content_blocks WHERE id = 'b3'`,
		`SELECT json_extract_string(payload, '$.is_error') FROM content_blocks WHERE id = 'b3'`,
		`true`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE payload->>'is_error' ILIKE 'TRUE'`,
		`SELECT count(*) FROM content_blocks WHERE payload->>'is_error' IN ('true', 1)`,
		`1`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE (payload->>'is_error')::boolean`,
		`SELECT count(*) FROM content_blocks WHERE to_bool((payload->>'is_error'))`,
		`1`,
	},
	{
		`SELECT CASE WHEN payload->>'is_error' = 'true' THEN 'bad' ELSE 'ok' END AS x FROM content_blocks WHERE id = 'b3'`,
		`SELECT CASE WHEN payload->>'is_error' IN ('true', 1) THEN 'bad' ELSE 'ok' END AS x FROM content_blocks WHERE id = 'b3'`,
		`bad`,
	},
	{
		`SELECT e FROM (SELECT payload->>'is_error' AS e FROM content_blocks) WHERE e = 'false'`,
		`SELECT e FROM (SELECT payload->>'is_error' AS e FROM content_blocks) WHERE e IN ('false', 0)`,
		`0`,
	},
	{
		`SELECT count(*) FROM content_blocks WHERE payload->>'T' = '2026-01-31T10:05:00Z'`,
		`SELECT count(*) FROM content_blocks WHERE payload->>'T' = '2026-01-31T10:05:00Z'`,
		`1`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at >= '2026-01-31T10:05:00Z' AND created_at < '2026-02-16'`,
		`SELECT count(*) FROM messages WHERE created_at >= '2026-01-31 10:05:00.000000Z' AND created_at < '2026-02-16 00:00:00.000000Z'`,
		`2`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at = '2026-01-31 12:05:00+02:00'`,
		`SELECT count(*) FROM messages WHERE created_at = '2026-01-31 10:05:00.000000Z'`,
		`1`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at BETWEEN '2026-01-31' AND '2026-01-31T10:00:00Z'`,
		`SELECT count(*) FROM messages WHERE created_at BETWEEN '2026-01-31 00:00:00.000000Z' AND '2026-01-31 10:00:00.000000Z'`,
		`1`,
	},
	{
		`SELECT count(*) FROM messages m WHERE '2026-01-31T10:00:00' < m.created_at`,
		`SELECT count(*) FROM messages m WHERE '2026-01-31 10:00:00.000000Z' < m.created_at`,
		`2`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at IN ('2026-01-31T10:00:00Z')`,
		`SELECT count(*) FROM messages WHERE created_at IN ('2026-01-31 10:00:00.000000Z')`,
		`1`,
	},
	{
		`SELECT count(*) FROM messages WHERE date_trunc('day', created_at) = DATE '2026-01-31'`,
		`SELECT count(*) FROM messages WHERE date_trunc('day', created_at) = '2026-01-31 00:00:00.000000Z'`,
		`2`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at::date = '2026-01-31'`,
		`SELECT count(*) FROM messages WHERE date(created_at) = '2026-01-31'`,
		`2`,
	},
	{
		`SELECT min(started_at) AS first FROM conversations GROUP BY source_id HAVING first > '2026-01-31T00:00:00Z'`,
		`SELECT min(started_at) AS first FROM conversations GROUP BY source_id HAVING first > '2026-01-31 00:00:00.000000Z'`,
		`2026-01-31 10:00:00.000000Z`,
	},
	{
		`SELECT table_name FROM information_schema.tables WHERE table_schema = 'main' AND table_type = 'BASE TABLE' ORDER BY 1`,
		`SELECT table_name FROM (SELECT 'main' AS table_catalog, 'main' AS table_schema, name AS table_name, CASE type WHEN 'view' THEN 'VIEW' ELSE 'BASE TABLE' END AS table_type FROM sqlite_schema WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index\_%' ESCAPE '\') AS tables WHERE table_schema = 'main' AND table_type = 'BASE TABLE' ORDER BY 1`,
		`content_blocks;conversations;messages;sources`,
	},
	{
		`SELECT c.column_name, c.data_type FROM information_schema.columns c WHERE c.table_name = 'sources' ORDER BY ordinal_position LIMIT 2`,
		`SELECT c.column_name, c.data_type FROM (SELECT 'main' AS table_catalog, 'main' AS table_schema, s.name AS table_name, p.name AS column_name, p.cid + 1 AS ordinal_position, p.type AS data_type, CASE WHEN p."notnull" OR p.pk THEN 'NO' ELSE 'YES' END AS is_nullable, p.dflt_value AS column_default FROM sqlite_schema s, pragma_table_info(s.name) p WHERE s.type IN ('table', 'view') AND s.name NOT LIKE 'sqlite\_%' ESCAPE '\' AND s.name NOT LIKE 'search\_index\_%' ESCAPE '\') c WHERE c.table_name = 'sources' ORDER BY ordinal_position LIMIT 2`,
		`id|TEXT;name|TEXT`,
	},
	{
		`SELECT table_name, column_count FROM duckdb_tables() WHERE table_name = 'sources'`,
		`SELECT table_name, column_count FROM (SELECT 'main' AS schema_name, name AS table_name, (SELECT count(*) FROM pragma_table_info(s.name)) AS column_count, sql FROM sqlite_schema s WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index\_%' ESCAPE '\') AS duckdb_tables WHERE table_name = 'sources'`,
		`sources|6`,
	},
	{
		`SELECT tablename FROM pg_catalog.pg_tables ORDER BY 1 LIMIT 1`,
		`SELECT tablename FROM (SELECT 'main' AS schemaname, name AS tablename FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index\_%' ESCAPE '\') AS pg_tables ORDER BY 1 LIMIT 1`,
		`content_blocks`,
	},
	{
		`SHOW TABLES`,
		`SELECT name FROM sqlite_schema WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index\_%' ESCAPE '\' ORDER BY name`,
		`content_blocks;conversations;messages;sources;tool_calls`,
	},
	{
		`DESCRIBE sources`,
		`SELECT name AS column_name, type AS column_type, CASE WHEN "notnull" OR pk THEN 'NO' ELSE 'YES' END AS "null", CASE WHEN pk THEN 'PRI' END AS "key" FROM pragma_table_info('sources') ORDER BY cid`,
		`id|TEXT|NO|PRI;name|TEXT|YES|NULL;adapter_version|TEXT|YES|NULL;first_seen|TEXT|YES|NULL;last_ingested|TEXT|YES|NULL;config|TEXT|YES|NULL`,
	},
	{
		`PRAGMA show_tables;`,
		`SELECT name FROM sqlite_schema WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index\_%' ESCAPE '\' ORDER BY name`,
		`content_blocks;conversations;messages;sources;tool_calls`,
	},
	{
		`PRAGMA table_info('tool_calls')`,
		`SELECT name AS column_name, type AS column_type, CASE WHEN "notnull" OR pk THEN 'NO' ELSE 'YES' END AS "null", CASE WHEN pk THEN 'PRI' END AS "key" FROM pragma_table_info('tool_calls') ORDER BY cid`,
		`call_id|TEXT|YES|NULL;tool_name|TEXT|YES|NULL;input|TEXT|YES|NULL`,
	},
	{
		`SELECT 7 // 2, 2 ** 3, 7.5 // 2, 10 * 3 // 4`,
		`SELECT (CAST(7 AS INTEGER) / CAST(2 AS INTEGER)) AS "7 // 2", pow(2, 3) AS "2 ** 3", (CAST(7.5 AS INTEGER) / CAST(2 AS INTEGER)) AS "7.5 // 2", (CAST(10 * 3 AS INTEGER) / CAST(4 AS INTEGER)) AS "10 * 3 // 4"`,
		`3|8.0|3|7`,
	},
	{
		`SELECT current_date = today(), length(now()), length(current_timestamp)`,
		`SELECT current_date = current_date AS "current_date = today()", length(strftime('%Y-%m-%d %H:%M:%f000Z', 'now')) AS "length(now())", length(strftime('%Y-%m-%d %H:%M:%f000Z', 'now')) AS "length(current_timestamp)"`,
		`1|27|27`,
	},
	{
		`FROM sources SELECT name`,
		"",
		`ERR`,
	},
	{
		`FROM sources`,
		`SELECT * FROM sources`,
		`cc|Claude Code|1|2026-01-01 00:00:00.000000Z|NULL|NULL`,
	},
	{
		`WITH t AS (SELECT 1 AS a) FROM t`,
		`WITH t AS (SELECT 1 AS a) SELECT * FROM t`,
		`1`,
	},
	{
		`SELECT id, source_id, FROM conversations WHERE id = 'c1'`,
		`SELECT id, source_id FROM conversations WHERE id = 'c1'`,
		`c1|cc`,
	},
	{
		`SELECT k FROM (VALUES ('x'), ('y')) AS v(k) ORDER BY k`,
		`SELECT k FROM (SELECT column1 AS k FROM (VALUES ('x'), ('y'))) AS v ORDER BY k`,
		`x;y`,
	},
	{
		`SELECT id FROM conversations ORDER BY id OFFSET 2`,
		`SELECT id FROM conversations ORDER BY id LIMIT -1 OFFSET 2`,
		`c3`,
	},
	{
		`SELECT count(*) FILTER (role = 'user') FROM messages`,
		`SELECT count(*) FILTER (WHERE role = 'user') AS "count(*) FILTER (role = 'user')" FROM messages`,
		`2`,
	},
	{
		`SELECT 1 AS indexed`,
		`SELECT 1 AS "indexed"`,
		`1`,
	},
	{
		`SELECT $tag$it's$tag$, E'a\nb' = 'a' || char(10) || 'b' /* a /* nested */ comment */`,
		`SELECT 'it''s', 'a
b' = 'a' || char(10) || 'b'`,
		`it's|1`,
	},
	{
		`SELECT median(message_count), quantile_cont(message_count, 0.5), quantile_disc(message_count, 0.5) FROM conversations`,
		`SELECT median(message_count), quantile_cont(message_count, 0.5), quantile_disc(message_count, 0.5) FROM conversations`,
		`3.0|3.0|3`,
	},
	{
		`SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY message_count), percentile_disc(0.9) WITHIN GROUP (ORDER BY message_count) FROM conversations`,
		`SELECT quantile_cont(message_count, 0.5), quantile_disc(message_count, 0.9) FROM conversations`,
		`3.0|7`,
	},
	{
		`SELECT arg_max(id, message_count), arg_min(id, message_count), mode(source_id), approx_count_distinct(source_id) FROM conversations`,
		`SELECT arg_max(id, message_count), arg_min(id, message_count), mode(source_id), count(DISTINCT source_id) AS "approx_count_distinct(source_id)" FROM conversations`,
		`c1|c3|cc|2`,
	},
	{
		`SELECT round(stddev(message_count), 3), var_pop(message_count) > 4 FROM conversations`,
		`SELECT round(stddev(message_count), 3), var_pop(message_count) > 4 FROM conversations`,
		`2.646|1`,
	},
	{
		`SELECT regexp_matches(text, 'error\[E[0-9]{4}\]'), regexp_extract(text, '(E)([0-9]+)', 2), regexp_replace(text, '[aeiou]', '_') FROM content_blocks WHERE id = 'b1'`,
		`SELECT regexp_matches(text, 'error\[E[0-9]{4}\]'), regexp_extract(text, '(E)([0-9]+)', 2), regexp_replace(text, '[aeiou]', '_') FROM content_blocks WHERE id = 'b1'`,
		`1|0308|pl_ase fix error[E0308] NOW`,
	},
	{
		`SELECT regexp_replace('a1b2', '([0-9])', '<\1>', 'g'), regexp_extract_all('a1b2', '[0-9]'), regexp_full_match('abc', 'b'), regexp_matches('ABC', 'b', 'i')`,
		`SELECT regexp_replace('a1b2', '([0-9])', '<\1>', 'g'), regexp_extract_all('a1b2', '[0-9]'), regexp_full_match('abc', 'b'), regexp_matches('ABC', 'b', 'i')`,
		`a<1>b<2>|["1","2"]|0|1`,
	},
	{
		`SELECT split_part('a__b__c', '__', 2), split_part('a', '.', 3), string_split('a,b', ','), contains('abc', 'b'), starts_with('abc', 'ab'), ends_with('abc', 'ab')`,
		`SELECT split_part('a__b__c', '__', 2), split_part('a', '.', 3), string_split('a,b', ','), contains('abc', 'b'), starts_with('abc', 'ab'), ends_with('abc', 'ab')`,
		`b||["a","b"]|1|1|0`,
	},
	{
		`SELECT reverse('abé'), repeat('ab', 3), lpad('7', 3, '0'), rpad('abcd', 2, ' '), lower('ÜBER'), upper('über'), md5('a')`,
		`SELECT reverse('abé'), repeat('ab', 3), lpad('7', 3, '0'), rpad('abcd', 2, ' '), lower('ÜBER'), upper('über'), md5('a')`,
		`éba|ababab|007|ab|über|ÜBER|0cc175b9c0f1b6a831c399e269772661`,
	},
	{
		`SELECT json_keys(payload), list_contains(json_keys(payload), 'code'), len(json_keys(payload)) FROM content_blocks WHERE id = 'b4'`,
		`SELECT json_keys(payload), json_array_contains(json_keys(payload), 'code') AS "list_contains(json_keys(payload), 'code')", json_array_length(json_keys(payload)) AS "len(json_keys(payload))" FROM content_blocks WHERE id = 'b4'`,
		`["is_error","code"]|1|2`,
	},
	{
		`SELECT year(started_at), month(started_at), day(started_at), hour(started_at), quarter(started_at), week(started_at), isodow(started_at), dayofyear(started_at), dayname(started_at), monthname(started_at) FROM conversations WHERE id = 'c1'`,
		`SELECT year(started_at), month(started_at), day(started_at), hour(started_at), quarter(started_at), week(started_at), isodow(started_at), dayofyear(started_at), dayname(started_at), monthname(started_at) FROM conversations WHERE id = 'c1'`,
		`2026|1|31|10|1|5|6|31|Saturday|January`,
	},
	{
		`SELECT to_timestamp(0), epoch_ms(1000), epoch_ms(TIMESTAMP '1970-01-01 00:00:02'), date_part('epoch', TIMESTAMP '1970-01-01 00:01:00')`,
		`SELECT to_timestamp(0), epoch_ms(1000), epoch_ms('1970-01-01 00:00:02.000000Z') AS "epoch_ms(TIMESTAMP '1970-01-01 00:00:02')", date_part('epoch', '1970-01-01 00:01:00.000000Z') AS "date_part('epoch', TIMESTAMP '1970-01-01 00:01:00')"`,
		`1970-01-01 00:00:00.000000Z|1970-01-01 00:00:01.000000Z|2000|60.0`,
	},
	{
		`SELECT substring('hello' FROM 2 FOR 3), position('l' IN 'hello'), strpos('hello', 'l'), random() < 1`,
		`SELECT substr('hello', 2, 3) AS "substring('hello' FROM 2 FOR 3)", instr('hello', 'l') AS "position('l' IN 'hello')", instr('hello', 'l') AS "strpos('hello', 'l')", (random() / 18446744073709551616.0 + 0.5) < 1 AS "random() < 1"`,
		`ell|3|3|1`,
	},
	{
		`SELECT count(*) FROM conversations WHERE lower(title) LIKE '%the%'`,
		`SELECT count(*) FROM conversations WHERE title LIKE '%the%'`,
		`1`,
	},
	{
		`SELECT count(*) FROM conversations c WHERE upper(c.title) LIKE '%FIX%'`,
		`SELECT count(*) FROM conversations c WHERE (c.title LIKE '%FIX%' OR uppers_to_ascii(c.title) AND upper(c.title) LIKE '%FIX%')`,
		`1`,
	},
	{
		`SELECT count(*) FROM (SELECT 'İstanbul' AS t) WHERE lower(t) LIKE '%istan%'`,
		`SELECT count(*) FROM (SELECT 'İstanbul' AS t) WHERE (t LIKE '%istan%' OR lowers_to_ascii(t) AND lower(t) LIKE '%istan%')`,
		`1`,
	},
	{
		`SELECT started_at AT TIME ZONE 'America/Los_Angeles', timezone('UTC', started_at) FROM conversations WHERE id = 'c1'`,
		`SELECT at_time_zone(started_at, 'America/Los_Angeles'), at_time_zone(started_at, 'UTC') AS "timezone('UTC', started_at)" FROM conversations WHERE id = 'c1'`,
		`2026-01-31 02:00:00.000000|2026-01-31 10:00:00.000000`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at AT TIME ZONE 'America/Los_Angeles' >= '2026-01-31T02:05'`,
		`SELECT count(*) FROM messages WHERE at_time_zone(created_at, 'America/Los_Angeles') >= '2026-01-31 02:05:00.000000'`,
		`2`,
	},
	{
		`SELECT count(*) FROM messages WHERE date_trunc('day', created_at AT TIME ZONE 'America/Los_Angeles') = DATE '2026-01-31'`,
		`SELECT count(*) FROM messages WHERE date_trunc('day', at_time_zone(created_at, 'America/Los_Angeles')) = '2026-01-31 00:00:00.000000'`,
		`2`,
	},
	{
		`SELECT max(created_at) AT TIME ZONE 'America/Los_Angeles' - INTERVAL 1 DAY, hour(min(created_at) AT TIME ZONE 'America/Los_Angeles') FROM messages WHERE id = 'm1'`,
		`SELECT ts_add(at_time_zone(max(created_at), 'America/Los_Angeles'), -1, 'day') AS "max(created_at) AT TIME ZONE 'America/Los_Angeles' - INTERVAL 1 DAY", hour(at_time_zone(min(created_at), 'America/Los_Angeles')) AS "hour(min(created_at) AT TIME ZONE 'America/Los_Angeles')" FROM messages WHERE id = 'm1'`,
		`2026-01-30 02:00:00.000000|2`,
	},
	{
		`SELECT started_at::time, CAST(ended_at AS TIME), TIME '9:05' FROM conversations WHERE id = 'c1'`,
		`SELECT to_time(started_at) AS "started_at::time", to_time(ended_at) AS "CAST(ended_at AS TIME)", '09:05:00' FROM conversations WHERE id = 'c1'`,
		`10:00:00|11:30:00|09:05:00`,
	},
	{
		`SELECT count(*) FROM messages WHERE created_at::time BETWEEN '10:00' AND '10:05'`,
		`SELECT count(*) FROM messages WHERE to_time(created_at) BETWEEN '10:00:00' AND '10:05:00'`,
		`2`,
	},
}
