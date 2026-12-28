package main

import "github.com/YusufDrymz/effectdiff/internal/finding"

// change is an edit of shop/main.go, or of the file named.
type change struct {
	name     string
	old, new string // old has to occur exactly once
	// What has to be found, at which request. Empty for a harmless change.
	step int
	kind finding.Kind
	file string
}

const (
	insertItem = `			if _, err := tx.Exec(ctx, "INSERT INTO order_items (order_id, product_id, qty) VALUES ($1, $2, $3)", id, i.Product, i.Qty); err != nil {
				return err
			}
`
	updateStock = `			if _, err := tx.Exec(ctx, "UPDATE products SET stock = stock - $1 WHERE id = $2", i.Qty, i.Product); err != nil {
				return err
			}
`
	stockTrigger = "CREATE TRIGGER stock_changed AFTER UPDATE ON products FOR EACH ROW EXECUTE FUNCTION log_stock();"
	chargeOrder  = `	if !check(w, charge(r.Context(), id, total)) {
		return
	}
`
	itemsOfOrder = `(SELECT json_agg(json_build_object('product', i.product_id, 'qty', i.qty) ORDER BY i.id) FROM order_items i WHERE i.order_id = o.id)`
	collectList  = `	return pgx.CollectRows(rows, pgx.RowToStructByPos[order])
}

func (s *shop) order(`
)

var regressions = []change{
	{"optional field is always null", "description, price::float8", "NULL::text, price::float8", 1, finding.FieldNull, ""},
	{"field renamed", `json:"stock"`, `json:"in_stock"`, 1, finding.FieldMissing, ""},
	{"number became a string", `json:"price"`, `json:"price,string"`, 1, finding.FieldType, ""},
	{"quantity ignored in the total", "price * float64(i.Qty)", "price", 7, finding.Value, ""},
	{"created answers 200", "http.StatusCreated", "http.StatusOK", 7, finding.Status, ""},
	{"bad input is a server error", "errors.Is(err, errEmpty)", "false", 8, finding.Status, ""},
	{"login is not needed any more", `reply(w, http.StatusUnauthorized, map[string]string{"error": "log in first"})`, `next(w, r, session{customer: "?"})`, 4, finding.Succeeds, ""},
	{"handler crashes", "reply(w, http.StatusOK, o)", "_ = o\n\t\tpanic(http.ErrAbortHandler)", 11, finding.NoAnswer, ""},
	{"list is cut off", "ORDER BY o.number", "ORDER BY o.number LIMIT 3", 9, finding.ListLength, ""},
	{"one query per order", collectList, `	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[order])
	for i := range list {
		if err := s.db.QueryRow(ctx, "SELECT customer FROM orders WHERE id = $1", list[i].ID).Scan(&list[i].Customer); err != nil {
			return nil, err
		}
	}
	return list, err
}

func (s *shop) order(`, 9, finding.Repeated, ""},
	{"audit log is gone", `	go s.log(id, "created")
`, "", 7, finding.WriteLost, ""},
	{"audit log names another order", `go s.log(id, "created")`, `go s.log("00000000-0000-4000-8000-000000000001", "created")`, 7, finding.Identity, ""},
	{"audit log is written twice", `go s.log(id, "created")`, `go s.log(id, "created"); go s.log(id, "created")`, 7, finding.WriteRows, ""},
	{"audit log has another action", `go s.log(id, "created")`, `go s.log(id, "create")`, 7, finding.WriteValue, ""},
	{"audit log fails", "INSERT INTO audit (order_id, action)", "INSERT INTO audit (order, action)", 7, finding.QueryError, ""},
	{"stock is not reduced", updateStock, "", 7, finding.WriteLost, ""},
	{"stock is reduced by one", `WHERE id = $2", i.Qty, i.Product)`, `WHERE id = $2", 1, i.Product)`, 7, finding.WriteValue, ""},
	{"update without a condition", `"UPDATE orders SET note = $1 WHERE id = $2"`, `"UPDATE orders SET note = $1 WHERE id = $2 OR true"`, 10, finding.WriteRows, ""},
	{"order is rolled back", updateStock + `		}
		return nil
`, updateStock + `		}
		_, err := tx.Exec(ctx, "ROLLBACK")
		return err
`, 7, finding.WriteLost, ""},
	{"delete only hides", "DELETE FROM orders WHERE id = $1", "UPDATE orders SET cancelled = true WHERE id = $1", 12, finding.WriteChanged, ""},
	{"session expires early", "time.Now().Add(time.Hour)", "time.Now().Add(time.Minute)", 6, finding.Value, ""},
	{"location header is gone", `	w.Header().Set("Location", "/orders/"+id)
`, "", 7, finding.HeaderMissing, ""},
	{"cookie is readable by scripts", "HttpOnly: true, ", "", 5, finding.Header, ""},
	{"response may not be cached", "max-age=60", "no-store", 1, finding.Header, ""},
	{"trigger is gone", stockTrigger, "", 7, finding.WriteLost, "schema.sql"},
	{"trigger writes another value", "OLD.stock, NEW.stock", "NEW.stock, OLD.stock", 7, finding.WriteValue, "schema.sql"},
	{"items are left behind", "REFERENCES orders ON DELETE CASCADE", "", 12, finding.WriteLost, "schema.sql"},
	{"customer is charged twice", chargeOrder, chargeOrder + chargeOrder, 7, finding.CallCount, ""},
	{"customer is not charged", chargeOrder, "", 7, finding.CallLost, ""},
	{"amount is in cents", `"amount": total`, `"amount": total * 100`, 7, finding.CallValue, ""},
	{"another order is charged", `"order_id": id, "amount"`, `"order_id": "00000000-0000-4000-8000-000000000001", "amount"`, 7, finding.Identity, ""},
	{"charge can be repeated", `	req.Header.Set("Idempotency-Key", id)
`, "", 7, finding.CallValue, ""},
	{"price is rounded", "price::float8, stock", "round(price)::float8, stock", 1, finding.Value, ""},
	{"error has another text", `"error": "not found"`, `"error": "no such order"`, 13, finding.Value, ""},
	{"note is cut", "SET note = $1 WHERE", "SET note = left($1, 5) WHERE", 10, finding.WriteValue, ""},
	{"other customer's orders are gone", "WHERE NOT o.cancelled ORDER", "WHERE NOT o.cancelled AND o.customer <> 'seed' ORDER", 9, finding.ListLength, ""},
	{"currency is wrong", `"currency": "EUR"`, `"currency": "USD"`, 7, finding.CallValue, ""},
	{"payment goes to another path", `"/charges"`, `"/charge"`, 7, finding.CallLost, ""},
	{"json is sent as text", `req.Header.Set("Content-Type", "application/json")`, `req.Header.Set("Content-Type", "text/plain")`, 7, finding.CallValue, ""},
	{"answer is no json type any more", `w.Header().Set("Content-Type", "application/json")`, `w.Header().Set("Content-Type", "text/plain")`, 1, finding.Header, ""},
	{"items have the wrong quantity", `VALUES ($1, $2, $3)", id, i.Product, i.Qty)`, `VALUES ($1, $2, $3)", id, i.Product, 1)`, 7, finding.WriteValue, ""},
	{"broken random pick", "ORDER BY random() LIMIT 2", "ORDER BY random() LIMIT 0", 3, finding.ListLength, ""},
}

var refactorings = []change{
	{name: "sql is formatted", old: "SELECT id, name, description, price::float8, stock, created_at FROM products", new: "select id, name, description,  price::float8, stock, created_at /* all */ from products"},
	{name: "subquery became a join", old: itemsOfOrder + `
	FROM orders o`, new: `i.items FROM orders o LEFT JOIN LATERAL (SELECT json_agg(json_build_object('product', product_id, 'qty', qty) ORDER BY id) AS items FROM order_items WHERE order_id = o.id) i ON true`},
	{name: "stock is updated first", old: insertItem + updateStock, new: updateStock + insertItem},
	{name: "items are inserted in one go", old: insertItem + updateStock + `		}
`, new: updateStock + `		}
		var products, counts []int
		for _, i := range items {
			products, counts = append(products, i.Product), append(counts, i.Qty)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO order_items (order_id, product_id, qty) SELECT $1, * FROM unnest($2::int[], $3::int[])", id, products, counts); err != nil {
			return err
		}
`},
	{name: "stock is updated by another statement", old: "UPDATE products SET stock = stock - $1 WHERE id = $2", new: "UPDATE products AS p SET stock = p.stock + d.delta FROM (SELECT -$1::int AS delta) d WHERE p.id = $2"},
	{name: "charge is sent as a struct", old: `map[string]any{"order_id": id, "amount": total, "currency": "EUR"}`, new: "struct {\n\t\tCurrency string `json:\"currency\"`\n\t\tOrder string `json:\"order_id\"`\n\t\tAmount float64 `json:\"amount\"`\n\t}{\"EUR\", id, total}"},
	{name: "id is made by the service", old: `"INSERT INTO orders (customer, total) VALUES ($1, $2) RETURNING id::text", customer, total)`, new: `"INSERT INTO orders (id, customer, total) VALUES (md5(random()::text)::uuid, $1, $2) RETURNING id::text", customer, total)`},
	{name: "simple query protocol", old: `	db, err := pgxpool.NewWithConfig(`, new: `	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	db, err := pgxpool.NewWithConfig(`},
	{name: "one connection", old: `	db, err := pgxpool.NewWithConfig(`, new: `	config.MaxConns = 1
	db, err := pgxpool.NewWithConfig(`},
	{name: "prices are read at once", old: `		for _, i := range items {
			var price float64
			if err := tx.QueryRow(ctx, "SELECT price::float8 FROM products WHERE id = $1", i.Product).Scan(&price); err != nil {
				return err
			}
			total += price * float64(i.Qty)
		}
`, new: `		for _, i := range items {
			total += 0 * float64(i.Qty)
		}
		var products, counts []int
		for _, i := range items {
			products, counts = append(products, i.Product), append(counts, i.Qty)
		}
		if err := tx.QueryRow(ctx, "SELECT sum(p.price * i.qty)::float8 FROM unnest($1::int[], $2::int[]) AS i (id, qty) JOIN products p USING (id)", products, counts).Scan(&total); err != nil {
			return err
		}
`},
	{name: "response from a map", old: "reply(w, http.StatusOK, p)", new: `reply(w, http.StatusOK, map[string]any{"stock": p.Stock, "price": p.Price, "name": p.Name, "id": p.ID, "description": p.Description, "created_at": p.CreatedAt})`},
	{name: "audit log is slower", old: "time.Sleep(10 * time.Millisecond)", new: "time.Sleep(70 * time.Millisecond)"},
	{name: "checks that the order exists first", old: `	_, err := s.db.Exec(r.Context(), "UPDATE orders`, new: `	var n int
	if err := s.db.QueryRow(r.Context(), "SELECT count(*) FROM orders WHERE id = $1", r.PathValue("id")).Scan(&n); !check(w, err) {
		return
	}
	_, err := s.db.Exec(r.Context(), "UPDATE orders`},
	{name: "orders are deleted by a function", old: `"DELETE FROM orders WHERE id = $1"`, new: `"WITH gone AS (DELETE FROM orders WHERE id = $1 RETURNING id) SELECT count(*) FROM gone"`},
	{name: "note is written with a returning clause", old: "UPDATE orders SET note = $1 WHERE id = $2", new: "UPDATE orders SET note = $1 WHERE id = $2 RETURNING id"},
	{name: "list is built with an index", old: "	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[product])\n	if check(w, err) {\n		w.Header().Set(\"Cache-Control\"", new: "	list := []product{}\n	for rows.Next() {\n		var p product\n		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Price, &p.Stock, &p.CreatedAt); !check(w, err) {\n			return\n		}\n		list = append(list, p)\n	}\n	if check(w, rows.Err()) {\n		w.Header().Set(\"Cache-Control\""},
	{name: "charge has its own client", old: "http.DefaultClient.Do(req)", new: "(&http.Client{Timeout: 5 * time.Second}).Do(req)"},
	{name: "token is longer", old: "token := rand.Text()", new: "token := rand.Text() + rand.Text()"},
	{name: "audit log names its columns another way", old: "INSERT INTO audit (order_id, action) VALUES ($1, $2)", new: "INSERT INTO audit (action, order_id) SELECT $2::text, $1::uuid"},
	{name: "stock index", old: "INSERT INTO products (name", new: "CREATE INDEX ON products (stock);\nINSERT INTO products (name", file: "schema.sql"},
}
