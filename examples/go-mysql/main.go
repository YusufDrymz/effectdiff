// A small service with a MySQL database to try effectdiff with.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

type order struct {
	ID       int64     `json:"id"`
	Customer string    `json:"customer"`
	Created  time.Time `json:"created_at"`
	Items    []string  `json:"items"`
}

func main() {
	db, err := sql.Open("mysql", os.Getenv("DATABASE_DSN"))
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { answer(w, nil, db.PingContext(r.Context())) })
	http.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var in order
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id, err := create(r.Context(), db, in)
		answer(w, map[string]int64{"id": id}, err)
	})
	http.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		o, err := find(r.Context(), db, r.PathValue("id"))
		answer(w, o, err)
	})
	http.HandleFunc("DELETE /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, err := db.ExecContext(r.Context(), "DELETE FROM orders WHERE id = ?", r.PathValue("id"))
		answer(w, nil, err)
	})
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}

func create(ctx context.Context, db *sql.DB, in order) (id int64, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }() // does nothing after the commit
	res, err := tx.ExecContext(ctx, "INSERT INTO orders (customer) VALUES (?)", in.Customer)
	if err != nil {
		return 0, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, err
	}
	for _, sku := range in.Items {
		if _, err := tx.ExecContext(ctx, "INSERT INTO items (order_id, sku) VALUES (?, ?)", id, sku); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO audit (order_id) VALUES (?)", id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func find(ctx context.Context, db *sql.DB, id string) (o order, err error) {
	if err := db.QueryRowContext(ctx, "SELECT id, customer, created_at FROM orders WHERE id = ?", id).Scan(&o.ID, &o.Customer, &o.Created); err != nil {
		return o, err
	}
	rows, err := db.QueryContext(ctx, "SELECT sku FROM items WHERE order_id = ? ORDER BY id", id)
	if err != nil {
		return o, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sku string
		if err := rows.Scan(&sku); err != nil {
			return o, err
		}
		o.Items = append(o.Items, sku)
	}
	return o, rows.Err()
}

func answer(w http.ResponseWriter, body any, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "not found", http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	case body == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
}
