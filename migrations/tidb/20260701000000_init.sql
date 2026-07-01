-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS users (
    id         BIGINT       NOT NULL AUTO_INCREMENT,
    uid        VARCHAR(64)  NOT NULL DEFAULT '',
    username   VARCHAR(190) NOT NULL,
    email      VARCHAR(190) NOT NULL DEFAULT '',
    level      INT          NOT NULL DEFAULT 44,
    created_at DATETIME(6)  NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uq_users_username (username),
    KEY idx_users_uid (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS tokens (
    token      VARCHAR(80) NOT NULL,
    user_id    BIGINT      NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (token),
    KEY idx_tokens_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS api_keys (
    id          BIGINT       NOT NULL AUTO_INCREMENT,
    user_id     BIGINT       NOT NULL,
    public_key  VARCHAR(120) NOT NULL,
    label       VARCHAR(190) NOT NULL DEFAULT '',
    permissions VARCHAR(255) NOT NULL DEFAULT '',
    created_at  DATETIME(6)  NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uq_api_keys_pub (public_key),
    KEY idx_api_keys_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS wallets (
    id         BIGINT      NOT NULL AUTO_INCREMENT,
    user_id    BIGINT      NOT NULL,
    currency   VARCHAR(20) NOT NULL,
    balance    VARCHAR(64) NOT NULL DEFAULT '0',
    blocked    VARCHAR(64) NOT NULL DEFAULT '0',
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uq_wallets_user_ccy (user_id, currency)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS wallet_transactions (
    id          BIGINT       NOT NULL AUTO_INCREMENT,
    wallet_id   BIGINT       NOT NULL,
    user_id     BIGINT       NOT NULL,
    currency    VARCHAR(20)  NOT NULL,
    amount      VARCHAR(64)  NOT NULL,
    balance     VARCHAR(64)  NOT NULL,
    type        VARCHAR(40)  NOT NULL,
    description VARCHAR(255) NOT NULL DEFAULT '',
    created_at  DATETIME(6)  NOT NULL,
    PRIMARY KEY (id),
    KEY idx_wtx_user_ccy (user_id, currency)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS orders (
    id                BIGINT      NOT NULL AUTO_INCREMENT,
    user_id           BIGINT      NOT NULL,
    client_order_id   VARCHAR(64) NOT NULL DEFAULT '',
    type              VARCHAR(8)  NOT NULL,
    execution         VARCHAR(16) NOT NULL,
    src_currency      VARCHAR(20) NOT NULL,
    dst_currency      VARCHAR(20) NOT NULL,
    price             VARCHAR(64) NOT NULL DEFAULT '0',
    stop_price        VARCHAR(64) NOT NULL DEFAULT '0',
    amount            VARCHAR(64) NOT NULL,
    matched_amount    VARCHAR(64) NOT NULL DEFAULT '0',
    average_price     VARCHAR(64) NOT NULL DEFAULT '0',
    fee               VARCHAR(64) NOT NULL DEFAULT '0',
    total_price       VARCHAR(64) NOT NULL DEFAULT '0',
    total_order_price VARCHAR(64) NOT NULL DEFAULT '0',
    status            VARCHAR(12) NOT NULL,
    partial           TINYINT(1)  NOT NULL DEFAULT 0,
    created_at        DATETIME(6) NOT NULL,
    updated_at        DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    KEY idx_orders_user_status (user_id, status),
    KEY idx_orders_market_status (src_currency, dst_currency, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS trades (
    id           BIGINT      NOT NULL AUTO_INCREMENT,
    order_id     BIGINT      NOT NULL,
    user_id      BIGINT      NOT NULL,
    src_currency VARCHAR(20) NOT NULL,
    dst_currency VARCHAR(20) NOT NULL,
    type         VARCHAR(8)  NOT NULL,
    price        VARCHAR(64) NOT NULL,
    amount       VARCHAR(64) NOT NULL,
    total        VARCHAR(64) NOT NULL,
    fee          VARCHAR(64) NOT NULL DEFAULT '0',
    fee_currency VARCHAR(20) NOT NULL DEFAULT '',
    is_maker     TINYINT(1)  NOT NULL DEFAULT 0,
    created_at   DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    KEY idx_trades_user (user_id),
    KEY idx_trades_order (order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS trades;
DROP TABLE IF EXISTS orders;
DROP TABLE IF EXISTS wallet_transactions;
DROP TABLE IF EXISTS wallets;
DROP TABLE IF EXISTS api_keys;
DROP TABLE IF EXISTS tokens;
DROP TABLE IF EXISTS users;
-- +goose StatementEnd
