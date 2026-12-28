// The service the benchmark changes. cases.go replaces parts of this file.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type product struct {
	ID          int       `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	Price       float64   `json:"price"`
	Stock       int       `json:"stock"`
	CreatedAt   time.Time `json:"created_at"`
}

type item struct {
	Product int `json:"product"`
	Qty     int `json:"qty"`
}

type order struct {
	ID        string    `json:"id"`
	Number    int       `json:"number"`
	Customer  string    `json:"customer"`
	Note      *string   `json:"note"`
	Total     float64   `json:"total"`
	CreatedAt time.Time `json:"created_at"`
	Items     []item    `json:"items"`
}

type session struct {
	customer string
	expires  time.Time
}

type shop struct {
	db       *pgxpool.Pool
	sessions sync.Map
}

var errEmpty = errors.New("an order needs items")

func main() {
	config, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		log.Fatal(err)
	}
	s := &shop{db: db}
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { check(w, db.Ping(r.Context())) })
	http.HandleFunc("GET /products", s.products)
	http.HandleFunc("GET /products/{id}", s.product)
	http.HandleFunc("GET /recommendation", s.recommendation)
	http.HandleFunc("POST /login", s.login)
	http.HandleFunc("GET /me", s.auth(s.me))
	http.HandleFunc("GET /orders", s.auth(s.orders))
	http.HandleFunc("POST /orders", s.auth(s.create))
	http.HandleFunc("GET /orders/{id}", s.auth(s.order))
	http.HandleFunc("PATCH /orders/{id}", s.auth(s.update))
	http.HandleFunc("DELETE /orders/{id}", s.auth(s.remove))
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// check answers with an error and reports whether there was none.
func check(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, pgx.ErrNoRows):
		reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
	case errors.Is(err, errEmpty):
		reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		log.Print(err)
		reply(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
	}
	return false
}

const selectProduct = "SELECT id, name, description, price::float8, stock, created_at FROM products"

func (s *shop) products(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), selectProduct+" ORDER BY id")
	if !check(w, err) {
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[product])
	if check(w, err) {
		w.Header().Set("Cache-Control", "max-age=60")
		reply(w, http.StatusOK, list)
	}
}

func (s *shop) product(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	rows, err := s.db.Query(r.Context(), selectProduct+" WHERE id = $1", id)
	if !check(w, err) {
		return
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[product])
	if check(w, err) {
		reply(w, http.StatusOK, p)
	}
}

func (s *shop) recommendation(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), selectProduct+" ORDER BY random() LIMIT 2")
	if !check(w, err) {
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[product])
	if check(w, err) {
		reply(w, http.StatusOK, list)
	}
}

func (s *shop) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Customer string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	token := rand.Text()
	s.sessions.Store(token, session{in.Customer, time.Now().Add(time.Hour)})
	http.SetCookie(w, &http.Cookie{Name: "session", Value: token, Path: "/", HttpOnly: true, Secure: true})
	reply(w, http.StatusOK, map[string]string{"token": token})
}

func (s *shop) auth(next func(http.ResponseWriter, *http.Request, session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("session")
		if err == nil {
			if v, ok := s.sessions.Load(c.Value); ok {
				next(w, r, v.(session))
				return
			}
		}
		reply(w, http.StatusUnauthorized, map[string]string{"error": "log in first"})
	}
}

func (s *shop) me(w http.ResponseWriter, _ *http.Request, who session) {
	reply(w, http.StatusOK, map[string]any{"customer": who.customer, "expires": who.expires.Unix()})
}

const selectOrder = `SELECT o.id::text, o.number, o.customer, o.note, o.total::float8, o.created_at,
	(SELECT json_agg(json_build_object('product', i.product_id, 'qty', i.qty) ORDER BY i.id) FROM order_items i WHERE i.order_id = o.id)
	FROM orders o`

func (s *shop) orders(w http.ResponseWriter, r *http.Request, _ session) {
	list, err := s.list(r.Context())
	if check(w, err) {
		reply(w, http.StatusOK, list)
	}
}

func (s *shop) list(ctx context.Context) ([]order, error) {
	rows, err := s.db.Query(ctx, selectOrder+" WHERE NOT o.cancelled ORDER BY o.number")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[order])
}

func (s *shop) order(w http.ResponseWriter, r *http.Request, _ session) {
	rows, err := s.db.Query(r.Context(), selectOrder+" WHERE o.id = $1", r.PathValue("id"))
	if !check(w, err) {
		return
	}
	o, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[order])
	if check(w, err) {
		reply(w, http.StatusOK, o)
	}
}

func (s *shop) create(w http.ResponseWriter, r *http.Request, who session) {
	var in struct{ Items []item }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, total, err := s.place(r.Context(), who.customer, in.Items)
	if !check(w, err) {
		return
	}
	if !check(w, charge(r.Context(), id, total)) {
		return
	}
	w.Header().Set("Location", "/orders/"+id)
	reply(w, http.StatusCreated, map[string]any{"id": id, "total": total})
	go s.log(id, "created")
}

// charge asks another service for the money.
func charge(ctx context.Context, id string, total float64) error {
	body, err := json.Marshal(map[string]any{"order_id": id, "amount": total, "currency": "EUR"})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, os.Getenv("PAYMENTS_URL")+"/charges", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", id)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("payment: %s", res.Status)
	}
	return nil
}

func (s *shop) log(id, action string) {
	time.Sleep(10 * time.Millisecond)
	if _, err := s.db.Exec(context.Background(), "INSERT INTO audit (order_id, action) VALUES ($1, $2)", id, action); err != nil {
		log.Print(err)
	}
}

func (s *shop) place(ctx context.Context, customer string, items []item) (id string, total float64, err error) {
	if len(items) == 0 {
		return "", 0, errEmpty
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		for _, i := range items {
			var price float64
			if err := tx.QueryRow(ctx, "SELECT price::float8 FROM products WHERE id = $1", i.Product).Scan(&price); err != nil {
				return err
			}
			total += price * float64(i.Qty)
		}
		if err := tx.QueryRow(ctx, "INSERT INTO orders (customer, total) VALUES ($1, $2) RETURNING id::text", customer, total).Scan(&id); err != nil {
			return err
		}
		for _, i := range items {
			if _, err := tx.Exec(ctx, "INSERT INTO order_items (order_id, product_id, qty) VALUES ($1, $2, $3)", id, i.Product, i.Qty); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE products SET stock = stock - $1 WHERE id = $2", i.Qty, i.Product); err != nil {
				return err
			}
		}
		return nil
	})
	return id, total, err
}

func (s *shop) update(w http.ResponseWriter, r *http.Request, _ session) {
	var in struct{ Note string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, err := s.db.Exec(r.Context(), "UPDATE orders SET note = $1 WHERE id = $2", in.Note, r.PathValue("id"))
	if check(w, err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *shop) remove(w http.ResponseWriter, r *http.Request, _ session) {
	_, err := s.db.Exec(r.Context(), "DELETE FROM orders WHERE id = $1", r.PathValue("id"))
	if check(w, err) {
		w.WriteHeader(http.StatusNoContent)
	}
}
