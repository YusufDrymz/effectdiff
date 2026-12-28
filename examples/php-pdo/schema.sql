CREATE TABLE orders (id int AUTO_INCREMENT PRIMARY KEY, sku varchar(64) NOT NULL, quantity int NOT NULL, status varchar(16) NOT NULL);
-- No foreign key, the row about a deletion outlives its order.
CREATE TABLE audit (id int AUTO_INCREMENT PRIMARY KEY, order_id int NOT NULL, action varchar(16) NOT NULL);

INSERT INTO orders (sku, quantity, status) VALUES ('SKU-1', 1, 'paid'), ('SKU-2', 2, 'paid'), ('SKU-3', 3, 'paid');
