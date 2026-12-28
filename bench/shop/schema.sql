CREATE TABLE products (
	id serial PRIMARY KEY, name text NOT NULL, description text, price numeric(10, 2) NOT NULL,
	stock int NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE orders (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(), number serial, customer text NOT NULL, note text,
	total numeric(10, 2) NOT NULL, cancelled boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE order_items (
	id serial PRIMARY KEY, order_id uuid NOT NULL REFERENCES orders ON DELETE CASCADE,
	product_id int NOT NULL REFERENCES products, qty int NOT NULL
);
CREATE TABLE audit (id serial PRIMARY KEY, order_id uuid, action text NOT NULL, at timestamptz NOT NULL DEFAULT now());

INSERT INTO products (name, description, price, stock)
SELECT 'Product ' || n, 'About product ' || n, n * 2.5, 100 FROM generate_series(1, 6) n;
INSERT INTO orders (id, customer, total) SELECT ('00000000-0000-4000-8000-00000000000' || n)::uuid, 'seed', 5 FROM generate_series(1, 4) n;
INSERT INTO order_items (order_id, product_id, qty) SELECT id, 1 + number % 3, 1 FROM orders;

-- Written by the database, no statement of the service shows it.
CREATE TABLE stock_log (id serial PRIMARY KEY, product_id int NOT NULL, was int NOT NULL, now int NOT NULL);
CREATE FUNCTION log_stock() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	INSERT INTO stock_log (product_id, was, now) VALUES (NEW.id, OLD.stock, NEW.stock);
	RETURN NULL;
END $$;
CREATE TRIGGER stock_changed AFTER UPDATE ON products FOR EACH ROW EXECUTE FUNCTION log_stock();
