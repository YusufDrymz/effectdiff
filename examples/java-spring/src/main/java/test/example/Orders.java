package test.example;

import java.io.IOException;
import java.time.Duration;
import java.util.List;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.ResponseStatus;
import org.springframework.web.bind.annotation.RestController;
import tools.jackson.databind.ObjectMapper;

@RestController
class Orders {
    record Order(int id, String sku, int quantity, String status) {}

    record NewOrder(String sku, int quantity) {}

    private static final String COLUMNS = "SELECT id, sku, quantity, status FROM orders";

    private final JdbcTemplate db;
    private final StringRedisTemplate cache;
    private final ObjectMapper json;
    private final Outgoing outgoing;

    Orders(JdbcTemplate db, StringRedisTemplate cache, ObjectMapper json, Outgoing outgoing) {
        this.db = db;
        this.cache = cache;
        this.json = json;
        this.outgoing = outgoing;
    }

    @GetMapping("/healthz")
    void healthz() {
        db.execute("SELECT 1");
    }

    @PostMapping("/orders")
    @ResponseStatus(HttpStatus.CREATED)
    Order create(@RequestBody NewOrder in) throws IOException, InterruptedException {
        int id = db.queryForObject(
                "INSERT INTO orders (sku, quantity, status) VALUES (?, ?, ?) RETURNING id",
                Integer.class, in.sku(), in.quantity(), "new");
        String status = outgoing.charge(id, in.quantity() * 500);
        db.update("UPDATE orders SET status = ? WHERE id = ?", status, id);
        outgoing.created(id);
        audit(id, "created");
        return new Order(id, in.sku(), in.quantity(), status);
    }

    @GetMapping("/orders")
    List<Order> list() {
        return find(COLUMNS + " ORDER BY id");
    }

    @GetMapping("/orders/{id}")
    ResponseEntity<Order> get(@PathVariable int id) {
        String cached = cache.opsForValue().get("order:" + id);
        if (cached != null) {
            return ResponseEntity.ok(json.readValue(cached, Order.class));
        }
        List<Order> found = find(COLUMNS + " WHERE id = ?", id);
        if (found.isEmpty()) {
            return ResponseEntity.notFound().build();
        }
        cache.opsForValue().set("order:" + id, json.writeValueAsString(found.get(0)), Duration.ofMinutes(1));
        return ResponseEntity.ok(found.get(0));
    }

    @DeleteMapping("/orders/{id}")
    @ResponseStatus(HttpStatus.NO_CONTENT)
    void remove(@PathVariable int id) {
        db.update("DELETE FROM orders WHERE id = ?", id);
        audit(id, "deleted");
        cache.delete("order:" + id);
    }

    private void audit(int id, String action) {
        db.update("INSERT INTO audit (order_id, action) VALUES (?, ?)", id, action);
    }

    private List<Order> find(String sql, Object... args) {
        return db.query(sql, (row, n) -> new Order(row.getInt(1), row.getString(2), row.getInt(3), row.getString(4)), args);
    }
}
