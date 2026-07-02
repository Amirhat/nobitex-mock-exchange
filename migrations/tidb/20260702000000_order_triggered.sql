-- +goose Up
-- +goose StatementBegin
ALTER TABLE orders ADD COLUMN triggered TINYINT(1) NOT NULL DEFAULT 0;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE orders DROP COLUMN triggered;
-- +goose StatementEnd
