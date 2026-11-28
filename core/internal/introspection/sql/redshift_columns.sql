SELECT schema_name, table_name, column_name,
  CASE WHEN LOWER(data_type) IN ('decimal', 'numeric') AND numeric_precision IS NOT NULL
    THEN 'decimal(' || CAST(numeric_precision AS VARCHAR) || ',' || CAST(COALESCE(numeric_scale, 0) AS VARCHAR) || ')'
    ELSE data_type END AS data_type,
  COALESCE(UPPER(is_nullable) = 'NO', FALSE), FALSE, FALSE, FALSE, FALSE, '', '', ''
FROM svv_all_columns
WHERE database_name = CURRENT_DATABASE()
  AND schema_name NOT IN ('pg_catalog', 'information_schema')
ORDER BY schema_name, table_name, ordinal_position
