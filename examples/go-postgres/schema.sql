CREATE TABLE orders (id serial PRIMARY KEY);
CREATE TABLE items (id serial PRIMARY KEY, order_id int REFERENCES orders, sku text NOT NULL);
CREATE TABLE audit (id serial PRIMARY KEY, order_id int REFERENCES orders);

INSERT INTO orders SELECT FROM generate_series(1, 3);
INSERT INTO items (order_id, sku)
SELECT o, 'SKU-' || o || '-' || n FROM generate_series(1, 3) o, generate_series(1, 2) n;
