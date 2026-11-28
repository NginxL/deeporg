WITH key_columns AS (
  SELECT *, COUNT(*) OVER (PARTITION BY constraint_catalog, constraint_schema, constraint_name) AS column_count
  FROM information_schema.key_column_usage
), primary_columns AS (
  SELECT k.table_catalog, k.table_schema, k.table_name, k.column_name
  FROM key_columns k
  JOIN information_schema.table_constraints t
    USING (constraint_catalog, constraint_schema, constraint_name)
  WHERE t.constraint_type = 'PRIMARY KEY' AND k.column_count = 1
), foreign_columns AS (
  SELECT k.table_catalog, k.table_schema, k.table_name, k.column_name,
    p.table_schema AS foreign_schema, p.table_name AS foreign_table, p.column_name AS foreign_column
  FROM key_columns k
  JOIN information_schema.referential_constraints r
    USING (constraint_catalog, constraint_schema, constraint_name)
  JOIN key_columns p ON p.constraint_catalog = r.unique_constraint_catalog
    AND p.constraint_schema = r.unique_constraint_schema
    AND p.constraint_name = r.unique_constraint_name
    AND p.ordinal_position = k.position_in_unique_constraint
  WHERE k.column_count = 1 AND p.column_count = 1
)
SELECT c.table_schema, c.table_name, c.column_name, c.full_data_type,
  c.is_nullable = 'NO', p.column_name IS NOT NULL, p.column_name IS NOT NULL,
  c.data_type = 'ARRAY', false,
  COALESCE(f.foreign_schema, ''), COALESCE(f.foreign_table, ''), COALESCE(f.foreign_column, '')
FROM information_schema.columns c
LEFT JOIN primary_columns p USING (table_catalog, table_schema, table_name, column_name)
LEFT JOIN foreign_columns f USING (table_catalog, table_schema, table_name, column_name)
WHERE c.table_schema <> 'information_schema' AND c.table_catalog = current_catalog()
ORDER BY c.table_schema, c.table_name, c.ordinal_position
