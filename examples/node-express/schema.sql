CREATE TABLE orders (id serial PRIMARY KEY, sku text NOT NULL, quantity int NOT NULL, status text NOT NULL);
-- No foreign key, the row about a deletion outlives its order.
CREATE TABLE audit (id serial PRIMARY KEY, order_id int NOT NULL, action text NOT NULL);

INSERT INTO orders (sku, quantity, status) SELECT 'SKU-' || n, n, 'paid' FROM generate_series(1, 3) n;
