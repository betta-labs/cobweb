-- +goose Down
ALTER TABLE model_prices
    DROP COLUMN IF EXISTS cache_creation_input_price,
    DROP COLUMN IF EXISTS cache_read_input_price;

ALTER TABLE projects
    DROP COLUMN IF EXISTS monthly_budget_usd;
