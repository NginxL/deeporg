CREATE TABLE accounts (id BIGINT PRIMARY KEY, name STRING);
CREATE TABLE orders (
  id BIGINT PRIMARY KEY,
  account_id BIGINT REFERENCES accounts(id),
  amount DECIMAL(12,2),
  note STRING
);
CREATE TABLE ledger_entries (id BIGINT PRIMARY KEY, amount DECIMAL(18,2));

INSERT INTO accounts VALUES (1, 'Ada Labs'), (2, 'Grace Corp'), (3, 'No Orders');
INSERT INTO orders VALUES
  (1, 1, 12.50, NULL),
  (2, 1, 30.00, 'priority'),
  (3, 2, 20.00, 'priority'),
  (4, 2, 5.00, 'standard');
INSERT INTO ledger_entries VALUES (1, 9007199254740992.00), (2, 9007199254740992.01);
