# Migrations

SQL files that change inventory-service's database schema, applied in version order by
[goose](https://github.com/pressly/goose). They are embedded in the binary, and
`inventory-service migrate` applies the ones the database doesn't have yet. In Kubernetes an
initContainer runs it before the API starts. Locally:

```sh
go run ./cmd/api migrate
```

## Adding one

Name the file `<version>_<what it does>.sql`, with the next free five-digit version, for example
`00002_add_stock_threshold.sql`. Each file has an up part and a down part:

```sql
-- +goose Up
CREATE TABLE stock_thresholds (
    tenant_id     UUID NOT NULL,
    location_id   UUID NOT NULL,
    ingredient_id UUID NOT NULL,
    minimum       INTEGER NOT NULL CHECK (minimum >= 0),
    PRIMARY KEY (tenant_id, location_id, ingredient_id)
);

-- +goose Down
DROP TABLE stock_thresholds;
```

Rules:

- **Never edit a migration that is on `main`.** dev and prod have already applied it and won't run
  it again. Add a new one instead.
- **Every table gets `tenant_id UUID NOT NULL`**, indexed (on its own or as the first column of a
  key), and no foreign key to data other services own: tenants live in tenant-service's database,
  ingredients and products in catalog-service's. See the platform
  [development guide](https://github.com/Sanki-funky/platform/blob/main/docs/development.md).
- **Keep changes backward-compatible.** During a rollout, old pods keep running against the new
  schema. To rename or drop a column: add the new one, deploy code that uses it, and drop the old
  one in a later migration.
- Each file runs in a transaction, so a failed migration leaves nothing half-applied.
