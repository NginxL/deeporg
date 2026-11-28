---
title: "Database Config"
description: "Configure database connections, pools, TLS, supported database types, and table mapping."
nav_group: "configure"
doc_kind: "reference"
weight: 20
---

## Single database

```yaml
sources:
  - name: app
    kind: database
    type: postgres
    default: true
    connection_string: ${DATABASE_URL}
    schema: public
    max_open_conns: 25
    max_idle_conns: 5
    ping_timeout: 2s
```

## Supported database types

See the [database support matrix](/reference/database-support/) for the available sources and the features each one supports.

For a step-by-step setup of one database, from connection string to an AI client, see the [guides by database](/guides/).

CodeSQL is not a `kind: database` source. Declare source-code indexes with `kind: code` so source capabilities, read-only behavior, and managed SQLite setup are applied correctly.

## Connection pools and TLS

Use pool options to bound database concurrency and TLS options for secure connections. Prefer environment variables for secrets and connection strings.

```yaml
sources:
  - name: warehouse
    kind: database
    type: snowflake
    connection_string: ${SNOWFLAKE_DSN}
    private_key_path: ${SNOWFLAKE_KEY_PATH}
    key_passphrase: ${SNOWFLAKE_KEY_PASSPHRASE}

  - name: sqlserver
    kind: database
    type: mssql
    connection_string: ${MSSQL_DSN}
    encrypt: true
    trust_server_certificate: false
```

## Amazon Redshift

Use the hostname of your Redshift cluster or workgroup and the name of the database you want to read.

```yaml
sources:
  - name: redshift_analytics
    kind: database
    type: redshift
    connection_string: redshift://warehouse.example.com:5439/analytics
    user: ${REDSHIFT_USER}
    password: ${REDSHIFT_PASSWORD}
    read_only: true
```

The connection defaults to port `5439` and verifies the server's TLS certificate and hostname. Use [table mapping](#table-mapping) and [explicit relationships](#explicit-relationships) to declare keys and joins for the tables you expose.

## Databricks SQL

Use your workspace hostname, SQL warehouse ID, and Unity Catalog catalog and schema.

```yaml
sources:
  - name: databricks_analytics
    kind: database
    type: databricks
    connection_string: databricks://workspace.cloud.databricks.com/WAREHOUSE_ID?catalog=main&schema=analytics
    password: ${DATABRICKS_TOKEN}
    read_only: true
```

The token's principal needs permission to use the SQL warehouse and read the tables. DeepORG discovers accessible tables in the selected catalog and uses the schema in the URL for unqualified names.

## Table mapping

```yaml
tables:
  - name: users
    table: app_users
    source: app
    schema: public
    columns:
      - name: id
        type: integer
        primary: true
      - name: account_id
        type: uuid
        blocked: true
```

Table config is where you declare aliases, schema overrides, blocklists, column metadata, named order presets, and explicit relationships when discovery is not enough.

## Explicit relationships

Use relationship config when introspection cannot infer a foreign key or when a relation crosses database/source boundaries:

```yaml
relationships:
  - from: app.orders.customer_id
    to: crm.customers.id
    as: customer
```

For multi-database mode, root fields can be merged from several databases in one response, while nested database joins extract parent keys and replace the child placeholder query with a source-specific child query.

{{< verified by="TestMultiDBConfigInConfig" file="core/multidb_test.go" line="113" >}}
{{< verified by="TestParseDBConfig_SnowflakeConnectionString" file="serv/mcp_test.go" line="1847" >}}
