// A small order service: Express, node-postgres, node-redis and fetch.
import express from 'express';
import pg from 'pg';
import { createClient } from 'redis';

const db = new pg.Pool({ connectionString: process.env.DATABASE_URL });
const cache = await createClient({ url: process.env.REDIS_URL }).connect();

async function post(url, body) {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`${url}: ${res.status}`);
  return res.json();
}

const audit = (id, action) => db.query('INSERT INTO audit (order_id, action) VALUES ($1, $2)', [id, action]);
const charge = (id, amount) => post(`${process.env.PAYMENTS_URL}/charges`, { order: id, amount });

const app = express();
app.use(express.json());

app.get('/healthz', async (req, res) => {
  await db.query('SELECT 1');
  res.send('ok');
});

app.post('/orders', async (req, res) => {
  const { sku, quantity } = req.body;
  const { rows } = await db.query(
    'INSERT INTO orders (sku, quantity, status) VALUES ($1, $2, $3) RETURNING id',
    [sku, quantity, 'new'],
  );
  const { id } = rows[0];
  const { status } = await charge(id, quantity * 500);
  await db.query('UPDATE orders SET status = $1 WHERE id = $2', [status, id]);
  await post(`${process.env.EVENTS_URL}/events`, { order: id, event: 'created' });
  await audit(id, 'created');
  res.status(201).json({ id, sku, quantity, status });
});

app.get('/orders', async (req, res) => {
  const { rows } = await db.query('SELECT id, sku, quantity, status FROM orders ORDER BY id');
  res.json(rows);
});

app.get('/orders/:id', async (req, res) => {
  const key = `order:${req.params.id}`;
  const cached = await cache.get(key);
  if (cached) return res.type('json').send(cached);
  const { rows } = await db.query('SELECT id, sku, quantity, status FROM orders WHERE id = $1', [req.params.id]);
  if (rows.length === 0) return res.sendStatus(404);
  await cache.set(key, JSON.stringify(rows[0]), { EX: 60 });
  res.json(rows[0]);
});

app.delete('/orders/:id', async (req, res) => {
  const id = Number(req.params.id);
  await db.query('DELETE FROM orders WHERE id = $1', [id]);
  await audit(id, 'deleted');
  await cache.del(`order:${id}`);
  res.sendStatus(204);
});

app.listen(process.env.PORT);
