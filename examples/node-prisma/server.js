// A small order service: Express, Prisma and node:http.
import http from 'node:http';
import https from 'node:https';
import { PrismaPg } from '@prisma/adapter-pg';
import { PrismaClient } from '@prisma/client';
import express from 'express';

const db = new PrismaClient({ adapter: new PrismaPg({ connectionString: process.env.DATABASE_URL }) });

function post(url, body) {
  const data = JSON.stringify(body);
  const client = url.startsWith('https:') ? https : http;
  return new Promise((resolve, reject) => {
    const headers = { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(data) };
    const req = client.request(url, { method: 'POST', headers }, (res) => {
      let text = '';
      res.on('data', (chunk) => (text += chunk));
      res.on('end', () => (res.statusCode < 300 ? resolve(JSON.parse(text)) : reject(new Error(`${url}: ${res.statusCode}`))));
    });
    req.on('error', reject);
    req.end(data);
  });
}

const audit = (id, action) => db.audit.create({ data: { orderId: id, action } });
const charge = (id, amount) => post(`${process.env.PAYMENTS_URL}/charges`, { order: id, amount });

const app = express();
app.use(express.json());

app.get('/healthz', async (req, res) => {
  await db.$queryRaw`SELECT 1`;
  res.send('ok');
});

app.post('/orders', async (req, res) => {
  const { sku, quantity } = req.body;
  const { id } = await db.order.create({ data: { sku, quantity, status: 'new' } });
  const { status } = await charge(id, quantity * 500);
  await db.order.update({ where: { id }, data: { status } });
  await post(`${process.env.EVENTS_URL}/events`, { order: id, event: 'created' });
  await audit(id, 'created');
  res.status(201).json({ id, sku, quantity, status });
});

app.get('/orders', async (req, res) => {
  res.json(await db.order.findMany({ orderBy: { id: 'asc' } }));
});

app.get('/orders/:id', async (req, res) => {
  const order = await db.order.findUnique({ where: { id: Number(req.params.id) } });
  if (!order) return res.sendStatus(404);
  res.json(order);
});

app.delete('/orders/:id', async (req, res) => {
  const id = Number(req.params.id);
  await db.order.delete({ where: { id } });
  await audit(id, 'deleted');
  res.sendStatus(204);
});

app.listen(process.env.PORT);
