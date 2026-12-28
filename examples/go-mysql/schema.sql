CREATE TABLE orders (id int AUTO_INCREMENT PRIMARY KEY, customer varchar(50) NOT NULL, created_at datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6));
CREATE TABLE items (id int AUTO_INCREMENT PRIMARY KEY, order_id int NOT NULL, sku varchar(20) NOT NULL, FOREIGN KEY (order_id) REFERENCES orders (id) ON DELETE CASCADE);
CREATE TABLE audit (id int AUTO_INCREMENT PRIMARY KEY, order_id int NOT NULL);

INSERT INTO orders (customer) VALUES ('Ada'), ('Alan'), ('Grace');
INSERT INTO items (order_id, sku) VALUES (1, 'A1'), (2, 'B2'), (3, 'C3');
