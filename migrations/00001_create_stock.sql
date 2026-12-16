-- +goose Up

-- Every change to the stock, never updated or deleted: the stock's history.
-- The current stock of an ingredient is the sum of its quantity_delta.
-- No foreign keys: tenants, locations and ingredients live in other
-- services' databases.
CREATE TABLE stock_movements (
    -- uuidv7() needs PostgreSQL 18 or newer. Time-ordered, so new rows land
    -- at the end of the primary key index.
    id              UUID PRIMARY KEY DEFAULT uuidv7(),
    tenant_id       UUID NOT NULL,
    location_id     UUID NOT NULL,
    ingredient_id   UUID NOT NULL,
    kind            TEXT NOT NULL CHECK (kind IN ('count', 'sale')),
    -- In the ingredient's unit (g, ml or pcs), negative for a sale. A count
    -- that matches the expected stock has a delta of 0.
    quantity_delta  BIGINT NOT NULL CHECK (quantity_delta <> 0 OR kind = 'count'),
    -- The event that caused the movement, such as a sales.completed event.
    -- NULL for a count.
    source_event_id UUID,
    -- When it happened in the bar, and when inventory recorded it. They
    -- differ when inventory catches up on events after an outage.
    occurred_at     TIMESTAMPTZ NOT NULL,
    recorded_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One ingredient's history at one location, in order. tenant_id first, so
-- it also serves "WHERE tenant_id = ..." queries.
CREATE INDEX stock_movements_tenant_location_ingredient_idx
    ON stock_movements (tenant_id, location_id, ingredient_id, occurred_at);

-- The current stock: one row per ingredient and location, kept equal to the
-- sum of its movements. Every movement updates its row in the same
-- transaction, so reading the stock doesn't need to add up the history. The
-- row is also the lock that makes a count and a sale for the same
-- ingredient take turns.
CREATE TABLE stock_levels (
    tenant_id     UUID NOT NULL,
    location_id   UUID NOT NULL,
    ingredient_id UUID NOT NULL,
    -- Can go below zero: the till keeps selling even when a count was off.
    quantity      BIGINT NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, location_id, ingredient_id)
);

-- Events inventory has already applied, such as sales.completed. Saved in
-- the same transaction as the movements they cause, so an event delivered
-- twice changes the stock only once. Looked up by event_id only, so
-- tenant_id needs no index.
CREATE TABLE processed_events (
    event_id     UUID PRIMARY KEY,
    tenant_id    UUID NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE processed_events;
DROP TABLE stock_levels;
DROP TABLE stock_movements;
